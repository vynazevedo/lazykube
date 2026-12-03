package guard

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

func recovered(call func()) (got any) {
	defer func() { got = recover() }()
	call()
	return nil
}

func within(t *testing.T, what string, call func()) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		defer close(done)
		call()
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatalf("%s never finished: the dispatch lock stayed held after a recovered panic", what)
	}
}

func panicInsideDispatch(e *Executor, clock *activeClock) {
	var once sync.Once
	clock.mu.Lock()
	defer clock.mu.Unlock()
	clock.hook = func() {
		if e.dispatchMu.TryLock() {
			e.dispatchMu.Unlock()
			return
		}
		once.Do(func() { panic("clock") })
	}
}

func TestRecoveredPanicReleasesTheDispatchLock(t *testing.T) {
	for _, tc := range []struct {
		name string
		arm  func(*activeFake, string)
		run  func(*Executor, string)
		req  func() Request
	}{
		{"send", func(f *activeFake, _ string) {
			f.sendHook = func() { panic("send") }
		}, func(e *Executor, id string) { _, _ = e.Execute(context.Background(), id, approved) }, guardRequest},
		{"open", func(f *activeFake, _ string) {
			f.openHook = func(context.Context, context.Context) error { panic("open") }
		}, func(e *Executor, id string) { _, _, _ = e.StartActive(context.Background(), id, approved) }, execRequest},
		{"clock", nil, func(e *Executor, id string) { _, _ = e.Execute(context.Background(), id, approved) }, guardRequest},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, f, clock := activeExecutor(t)
			first, err := startOne(t, e, forwardRequest())
			if err != nil {
				t.Fatal(err)
			}
			p := prepareActive(t, e, tc.req())
			if tc.arm == nil {
				panicInsideDispatch(e, clock)
			} else {
				f.mu.Lock()
				tc.arm(f, p.ID)
				f.mu.Unlock()
			}
			if got := recovered(func() { tc.run(e, p.ID) }); got != tc.name {
				t.Fatalf("expected the %s panic to reach the caller, got %v", tc.name, got)
			}
			f.mu.Lock()
			f.sendHook, f.openHook, f.onRecord = nil, nil, nil
			f.mu.Unlock()
			clock.mu.Lock()
			clock.hook = nil
			clock.mu.Unlock()
			within(t, "the end of a stream", func() {
				f.stream(0).end <- ActiveEnd{Closed: true}
				<-first.Done()
			})
			if r, _ := first.Result(); !r.Recorded {
				t.Fatalf("%+v", r)
			}
			next := prepareActive(t, e, guardRequest())
			within(t, "another operation", func() {
				if _, err := e.Execute(context.Background(), next.ID, approved); err != nil {
					t.Error(err)
				}
			})
			if got := f.phases(next.ID); len(got) == 0 || got[len(got)-1] != "result:succeeded" {
				t.Fatal(got)
			}
			if e.AuditBlocked() {
				t.Fatal("a panic outside the auditor does not block the audit")
			}
		})
	}
}

func TestPanicInOpenSettlesTheAdmittedHandle(t *testing.T) {
	for _, tc := range []struct {
		name string
		arm  func(*activeFake)
	}{
		{"open", func(f *activeFake) {
			f.openHook = func(context.Context, context.Context) error { panic("open") }
		}},
		{"open then its unknown audit", func(f *activeFake) {
			f.openHook = func(context.Context, context.Context) error { panic("open then its unknown audit") }
			f.onRecord = func(ev AuditEvent) {
				if ev.Phase == "unknown" {
					panic("second panic")
				}
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, f, _ := activeExecutor(t)
			p := prepareActive(t, e, execRequest())
			f.mu.Lock()
			tc.arm(f)
			f.mu.Unlock()
			if got := recovered(func() { _, _, _ = e.StartActive(context.Background(), p.ID, approved) }); got != tc.name {
				t.Fatalf("the original panic reaches the caller unchanged, got %v", got)
			}
			f.mu.Lock()
			f.openHook, f.onRecord = nil, nil
			f.mu.Unlock()
			if n := e.ActiveCount(); n != 0 {
				t.Fatalf("the interrupted handle still holds a slot: %d", n)
			}
			d := e.Dispatch(p.ID)
			if !d.Sent || d.Outcome != Unknown {
				t.Fatalf("the open may have reached the cluster: %+v", d)
			}
			phases := f.phases(p.ID)
			recorded := len(phases) > 0 && phases[len(phases)-1] == "unknown:"+string(Unknown)
			if strings.Contains(tc.name, "unknown audit") {
				if recorded || d.Recorded || !e.AuditBlocked() {
					t.Fatalf("a final record that panicked blocks the audit: %v %+v", phases, d)
				}
				return
			}
			if !recorded || !d.Recorded {
				t.Fatalf("final record: %v %+v", phases, d)
			}
			handles := make([]*ActiveHandle, 0, MaxActive)
			for range MaxActive {
				h, err := startOne(t, e, forwardRequest())
				if err != nil {
					t.Fatalf("slot %d: %v", len(handles), err)
				}
				handles = append(handles, h)
			}
			began := time.Now()
			e.Close()
			if took := time.Since(began); took > closeWait/2 {
				t.Fatalf("Close waited %v for a handle that will never finish", took)
			}
			for _, h := range handles {
				waitDone(t, h)
			}
		})
	}
}

func onPhase(id, phase string, do func()) func(AuditEvent) {
	return func(ev AuditEvent) {
		if ev.OperationID == id && ev.Phase == phase {
			do()
		}
	}
}

func TestAuditorPanicBlocksTheAudit(t *testing.T) {
	for _, tc := range []struct {
		name string
		req  func() Request
		arm  func(*activeFake, string)
	}{
		{"intent", guardRequest, func(f *activeFake, id string) {
			f.onRecord = onPhase(id, "intent", func() { panic("intent") })
		}},
		{"intent after the write", guardRequest, func(f *activeFake, id string) {
			f.afterSave = onPhase(id, "intent", func() { panic("intent after the write") })
		}},
		{"result", guardRequest, func(f *activeFake, id string) {
			f.onRecord = onPhase(id, "result", func() { panic("result") })
		}},
		{"started", execRequest, func(f *activeFake, id string) {
			f.onRecord = onPhase(id, "started", func() { panic("started") })
		}},
		{"failed", execRequest, func(f *activeFake, id string) {
			f.openErr = Denied
			f.onRecord = onPhase(id, "failed", func() { panic("failed") })
		}},
		{"check", execRequest, func(f *activeFake, _ string) {
			f.onCheck = func() { panic("check") }
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, f, _ := activeExecutor(t)
			first, err := startOne(t, e, forwardRequest())
			if err != nil {
				t.Fatal(err)
			}
			p := prepareActive(t, e, tc.req())
			short := prepareActive(t, e, guardRequest())
			active := prepareActive(t, e, execRequest())
			f.mu.Lock()
			tc.arm(f, p.ID)
			f.mu.Unlock()
			got := recovered(func() {
				if Active(tc.req().Action) {
					_, _, _ = e.StartActive(context.Background(), p.ID, approved)
					return
				}
				_, _ = e.Execute(context.Background(), p.ID, approved)
			})
			if got != tc.name {
				t.Fatalf("the auditor panic reaches the caller unchanged, got %v", got)
			}
			f.mu.Lock()
			f.onRecord, f.afterSave, f.onCheck, f.openErr = nil, nil, nil, nil
			sends, opens := f.realSends, len(f.opens)
			f.mu.Unlock()
			if !e.AuditBlocked() {
				t.Fatal("a panic inside the auditor leaves the persistence unknown and must block the audit")
			}
			within(t, "a mutation after the panic", func() {
				if _, err := e.Execute(context.Background(), short.ID, approved); err == nil {
					t.Error("a mutation ran with the audit blocked")
				}
			})
			within(t, "an open after the panic", func() {
				if h, _, err := e.StartActive(context.Background(), active.ID, approved); err == nil || h != nil {
					t.Error("an open ran with the audit blocked")
				}
			})
			f.mu.Lock()
			if f.realSends != sends || len(f.opens) != opens {
				t.Errorf("nothing is sent after the panic: sends %d -> %d, opens %d -> %d", sends, f.realSends, opens, len(f.opens))
			}
			streams := slices.Clone(f.streams)
			f.mu.Unlock()
			within(t, "the end of the open streams", func() {
				for _, st := range streams {
					st.end <- ActiveEnd{Closed: true}
				}
				<-first.Done()
			})
			if r, _ := first.Result(); r.Recorded {
				t.Fatalf("an end recorded after the audit was blocked: %+v", r)
			}
		})
	}
}

func TestInterruptedStreamHoldsItsSlotUntilItEnds(t *testing.T) {
	for _, tc := range []struct {
		name    string
		blocked bool
	}{
		{"auditor", true},
		{"clock", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, f, clock := activeExecutor(t)
			p := prepareActive(t, e, execRequest())
			var opened sync.Once
			armed := make(chan struct{})
			f.mu.Lock()
			f.ignore = true
			f.openHook = func(context.Context, context.Context) error {
				opened.Do(func() { close(armed) })
				return nil
			}
			if tc.blocked {
				f.onRecord = onPhase(p.ID, "started", func() { panic("auditor") })
			}
			f.mu.Unlock()
			if !tc.blocked {
				var once sync.Once
				clock.mu.Lock()
				clock.hook = func() {
					select {
					case <-armed:
						once.Do(func() { panic("clock") })
					default:
					}
				}
				clock.mu.Unlock()
			}
			if got := recovered(func() { _, _, _ = e.StartActive(context.Background(), p.ID, approved) }); got != tc.name {
				t.Fatalf("got %v", got)
			}
			clock.mu.Lock()
			clock.hook = nil
			clock.mu.Unlock()
			f.mu.Lock()
			f.ignore, f.openHook, f.onRecord = false, nil, nil
			f.mu.Unlock()
			stream := f.stream(0)
			if stream.life.Err() == nil {
				t.Fatal("the interrupted stream is canceled")
			}
			if n := e.ActiveCount(); n != 1 {
				t.Fatalf("a stream that ignores the cancel still holds its slot: %d", n)
			}
			if e.AuditBlocked() != tc.blocked {
				t.Fatal(e.AuditBlocked())
			}
			if !tc.blocked {
				for range MaxActive - 1 {
					if _, err := startOne(t, e, forwardRequest()); err != nil {
						t.Fatal(err)
					}
				}
				if _, err := startOne(t, e, forwardRequest()); !errors.Is(err, Unavailable) {
					t.Fatalf("the slot of the live stream is still counted: %v", err)
				}
			}
			began := time.Now()
			e.Close()
			if took := time.Since(began); took < closeWait/2 {
				t.Fatalf("Close returned after %v without waiting for the live stream", took)
			}
			if !slices.Contains(e.Unfinished(), p.ID) || e.ActiveCount() == 0 {
				t.Fatalf("Close reports the stream that did not end: %v %d", e.Unfinished(), e.ActiveCount())
			}
			stream.end <- ActiveEnd{ExitKnown: true}
			deadline := time.Now().Add(5 * time.Second)
			for e.ActiveCount() != 0 {
				if time.Now().After(deadline) {
					t.Fatal("the slot is released only when the transport ends")
				}
				time.Sleep(time.Millisecond)
			}
			phases := f.phases(p.ID)
			ended := len(phases) > 0 && phases[len(phases)-1] == "finished:succeeded"
			if ended == tc.blocked {
				t.Fatalf("the end is audited when it happens, unless the audit is blocked: %v", phases)
			}
		})
	}
}
