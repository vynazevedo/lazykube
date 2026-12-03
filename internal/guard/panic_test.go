package guard

import (
	"context"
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
		{"auditor", func(f *activeFake, id string) {
			f.onRecord = func(ev AuditEvent) {
				if ev.OperationID == id && ev.Phase == "intent" {
					panic("auditor")
				}
			}
		}, func(e *Executor, id string) { _, _ = e.Execute(context.Background(), id, approved) }, guardRequest},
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
		{"started audit", func(f *activeFake) {
			f.onRecord = func(ev AuditEvent) {
				if ev.Phase == "started" {
					panic("started audit")
				}
			}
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
			f.mu.Lock()
			streams := slices.Clone(f.streams)
			f.mu.Unlock()
			for _, st := range streams {
				if st.life.Err() == nil {
					t.Fatal("the stream opened before the panic is still alive")
				}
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
