package guard

import (
	"context"
	"errors"
	"sync"
	"testing"
)

func endFirstStreamInTheWindow(e *Executor, f *activeFake, first *ActiveHandle) {
	var once sync.Once
	e.afterDispatch = func() {
		once.Do(func() {
			f.stream(0).end <- ActiveEnd{Closed: true}
			<-first.Done()
		})
	}
}

func TestShortResultIsRecordedBeforeAnotherAuditCanRun(t *testing.T) {
	e, f, _ := activeExecutor(t)
	first, err := startOne(t, e, forwardRequest())
	if err != nil {
		t.Fatal(err)
	}
	short := prepareActive(t, e, guardRequest())
	f.failPhase = "finished"
	endFirstStreamInTheWindow(e, f, first)
	if _, err := e.Execute(context.Background(), short.ID, approved); err != nil {
		t.Fatalf("a sent mutation keeps its own result even if the next audit fails: %v", err)
	}
	if got := f.phases(short.ID); len(got) == 0 || got[len(got)-1] != "result:succeeded" {
		t.Fatal(got)
	}
	if d := e.Dispatch(short.ID); !d.Sent || !d.Recorded || d.Outcome != Succeeded {
		t.Fatalf("%+v", d)
	}
	if r := waitDone(t, first); r.Recorded || !e.AuditBlocked() {
		t.Fatal(r)
	}
}

func TestCloseDuringASendWaitsOnlyForThatSend(t *testing.T) {
	e, f, _ := activeExecutor(t)
	short := prepareActive(t, e, guardRequest())
	entered, release := make(chan struct{}), make(chan struct{})
	f.sendHook = func() {
		close(entered)
		<-release
	}
	done := make(chan error, 1)
	go func() {
		_, err := e.Execute(context.Background(), short.ID, approved)
		done <- err
	}()
	<-entered
	closed := make(chan struct{})
	go func() {
		e.Close()
		close(closed)
	}()
	<-e.ctx.Done()
	close(release)
	<-closed
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if got := f.phases(short.ID); got[len(got)-1] != "result:succeeded" {
		t.Fatal(got)
	}
}

func TestNotSentIsVisibleWhileItsResultIsAudited(t *testing.T) {
	e, f, _ := activeExecutor(t)
	short := prepareActive(t, e, guardRequest())
	f.sendHook = func() {}
	var during Dispatch
	f.onRecord = func(ev AuditEvent) {
		if ev.OperationID == short.ID && ev.Phase == "result" {
			during = e.Dispatch(short.ID)
		}
	}
	e.backend = notSentBackend{f}
	if _, err := e.Execute(context.Background(), short.ID, approved); !errors.Is(err, Unavailable) {
		t.Fatal(err)
	}
	if during.Sent {
		t.Fatalf("a send that did not happen is never shown as possibly sent: %+v", during)
	}
	if d := e.Dispatch(short.ID); d.Sent {
		t.Fatalf("%+v", d)
	}
}

type notSentBackend struct{ *activeFake }

func (b notSentBackend) Send(ctx context.Context, r Request, dry bool) error {
	if dry {
		return nil
	}
	return NotSent{Reason: Unavailable}
}
