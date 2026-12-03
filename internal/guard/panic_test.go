package guard

import (
	"context"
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
		{"auditor", func(f *activeFake, id string) {
			f.onRecord = func(ev AuditEvent) {
				if ev.OperationID == id && ev.Phase == "intent" {
					panic("auditor")
				}
			}
		}, func(e *Executor, id string) { _, _ = e.Execute(context.Background(), id, approved) }, guardRequest},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, f, _ := activeExecutor(t)
			first, err := startOne(t, e, forwardRequest())
			if err != nil {
				t.Fatal(err)
			}
			p := prepareActive(t, e, tc.req())
			f.mu.Lock()
			tc.arm(f, p.ID)
			f.mu.Unlock()
			if got := recovered(func() { tc.run(e, p.ID) }); got != tc.name {
				t.Fatalf("expected the %s panic to reach the caller, got %v", tc.name, got)
			}
			f.mu.Lock()
			f.sendHook, f.openHook, f.onRecord = nil, nil, nil
			f.mu.Unlock()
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
