package guard

import (
	"context"
	"errors"
	"sync"
)

const RemoteFailed Reason = "remote_failed"

const MaxActive = 5

type ActiveEnd struct {
	ExitCode  int
	ExitKnown bool
	Closed    bool
	Err       error
}

type ActiveStream interface {
	Wait() ActiveEnd
}

type ActiveBackend interface {
	Open(life, start context.Context, r Request) (ActiveStream, error)
}

type ActiveResult struct {
	OperationID string
	Outcome     Reason
	Started     bool
	ExitCode    int
	ExitKnown   bool
	Recorded    bool
}

type ActiveHandle struct {
	id       string
	action   Action
	cancel   context.CancelFunc
	done     chan struct{}
	result   ActiveResult
	finished bool
}

func (h *ActiveHandle) ID() string            { return h.id }
func (h *ActiveHandle) Action() Action        { return h.action }
func (h *ActiveHandle) Cancel()               { h.cancel() }
func (h *ActiveHandle) Done() <-chan struct{} { return h.done }

func (h *ActiveHandle) Result() (ActiveResult, bool) {
	select {
	case <-h.done:
		return h.result, true
	default:
		return ActiveResult{OperationID: h.id, Started: true}, false
	}
}

func Active(a Action) bool {
	return a == Exec || a == PortForward
}

type activeSet struct {
	mu      sync.Mutex
	closed  bool
	handles map[string]*ActiveHandle
}

func (s *activeSet) admit(h *ActiveHandle) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return false
	}
	if s.handles == nil {
		s.handles = make(map[string]*ActiveHandle)
	}
	s.handles[h.id] = h
	return true
}

func (s *activeSet) close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closed = true
}

func (s *activeSet) remove(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.handles, id)
}

func (s *activeSet) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.handles)
}

func (s *activeSet) all() []*ActiveHandle {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]*ActiveHandle, 0, len(s.handles))
	for _, h := range s.handles {
		out = append(out, h)
	}
	return out
}

func (e *Executor) ActiveCount() int { return e.active.count() }

func (e *Executor) StartActive(parent context.Context, id string, c Confirmation) (*ActiveHandle, ActiveResult, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	result := ActiveResult{OperationID: id}
	p, ok := e.plans[id]
	if !ok {
		if e.ctx.Err() != nil {
			result.Outcome = Canceled
			return nil, result, Canceled
		}
		return nil, result, Invalid
	}
	delete(e.plans, id)
	start, cancelStart := e.operationContext(parent)
	defer cancelStart()
	start, cancelDeadline := context.WithTimeout(start, max(0, p.preview.ExpiresAt.Sub(e.clock.Now())))
	defer cancelDeadline()
	refuse := func(d Decision, reason Reason) (*ActiveHandle, ActiveResult, error) {
		result.Outcome = reason
		auditErr := e.rejection(id, p.request, d, reason)
		result.Recorded = auditErr == nil
		if auditErr != nil {
			return nil, result, auditErr
		}
		return nil, result, reason
	}
	d, err := e.policy.Evaluate(e.session, p.request)
	if err != nil {
		return refuse(d, safeReason(err, Invalid))
	}
	opener, ok := e.backend.(ActiveBackend)
	if !Active(p.request.Action) || !ok || !e.backend.Supported(p.request.Action) {
		return refuse(d, Unsupported)
	}
	if !c.Approved || d.HighRisk && c.Resource != p.request.Target.Name || d.Mode.Protected && c.Context != e.session.Context {
		return refuse(d, ConfirmationRequired)
	}
	if e.planExpired(start, p) {
		return refuse(d, Canceled)
	}
	if e.active.count() >= MaxActive {
		return refuse(d, Unavailable)
	}
	if err = e.CheckAudit(true); err != nil {
		return nil, result, err
	}
	err = e.access(start, p.request)
	if e.planExpired(start, p) {
		return refuse(d, Canceled)
	}
	if err != nil {
		return refuse(d, safeReason(err, Unavailable))
	}
	err = e.backend.Validate(start, p.request)
	if e.planExpired(start, p) {
		return refuse(d, Canceled)
	}
	if err != nil {
		return refuse(d, safeReason(err, Stale))
	}
	var (
		h       *ActiveHandle
		stream  ActiveStream
		started error
		fail    *activeFailure
	)
	err = e.dispatch(func() error {
		var unsettled *ActiveHandle
		defer func() {
			if unsettled != nil {
				e.abandon(unsettled, stream, p.request, d)
			}
		}()
		if err := e.record(id, p.request, d, "intent", ""); err != nil {
			return err
		}
		opened := false
		var openErr error
		if !e.planExpired(start, p) {
			life, cancelLife := context.WithCancel(e.ctx)
			h = &ActiveHandle{id: id, action: p.request.Action, cancel: cancelLife, done: make(chan struct{})}
			if e.active.admit(h) {
				unsettled = h
				e.dispatched(id, Dispatch{Sent: true})
				opened = true
				stream, openErr = opener.Open(life, start, p.request)
				if openErr == nil && stream != nil {
					started = e.record(id, p.request, d, "started", "")
					unsettled = nil
					return nil
				}
			} else {
				cancelLife()
				h = nil
			}
		}
		fail = failedOpen(id, opened, openErr)
		if h != nil {
			h.cancel()
		}
		fail.audit = e.record(id, p.request, d, fail.phase, fail.result.Outcome)
		unsettled = nil
		return nil
	})
	switch {
	case err != nil:
		return nil, result, err
	case fail != nil:
		return e.finishActive(h, *fail)
	}
	closed := e.ctx.Err() != nil
	if started != nil {
		h.cancel()
	}
	go e.watchActive(h, stream, p.request, d)
	switch {
	case started != nil:
		return h, ActiveResult{OperationID: id, Started: true, Outcome: Unknown}, started
	case closed:
		return h, ActiveResult{OperationID: id, Started: true, Outcome: Unknown, Recorded: true}, Canceled
	}
	return h, ActiveResult{OperationID: id, Started: true, Recorded: true}, nil
}

type activeFailure struct {
	phase  string
	result ActiveResult
	state  Dispatch
	audit  error
}

func failedOpen(id string, opened bool, openErr error) *activeFailure {
	canceled := &activeFailure{phase: "failed", result: ActiveResult{OperationID: id, Outcome: Canceled}}
	if !opened {
		return canceled
	}
	var unsent NotSent
	switch {
	case openErr == nil:
	case errors.As(openErr, &unsent):
		return &activeFailure{phase: "failed", result: ActiveResult{OperationID: id, Outcome: safeReason(unsent.Reason, Unavailable)}}
	case errors.Is(openErr, Denied), errors.Is(openErr, Stale):
		return &activeFailure{phase: "failed", result: ActiveResult{OperationID: id, Outcome: safeReason(openErr, Unknown)}, state: Dispatch{Sent: true}}
	}
	return &activeFailure{phase: "unknown", result: ActiveResult{OperationID: id, Outcome: Unknown}, state: Dispatch{Sent: true}}
}

func (e *Executor) abandon(h *ActiveHandle, stream ActiveStream, r Request, d Decision) {
	h.cancel()
	if stream != nil {
		go e.watchActive(h, stream, r, d)
		return
	}
	result := ActiveResult{OperationID: h.id, Outcome: Unknown}
	defer func() {
		e.settle(h.id, h, Dispatch{Sent: true, Outcome: Unknown, Recorded: result.Recorded}, result)
	}()
	result.Recorded = e.recordContained(h.id, r, d, "unknown", Unknown) == nil
}

func (e *Executor) recordContained(id string, r Request, d Decision, phase string, outcome Reason) (err error) {
	defer func() {
		if recover() != nil {
			err = e.failAudit(AuditFailed)
		}
	}()
	return e.record(id, r, d, phase, outcome)
}

func (e *Executor) finishActive(h *ActiveHandle, f activeFailure) (*ActiveHandle, ActiveResult, error) {
	f.result.Recorded = f.audit == nil
	f.state.Outcome, f.state.Recorded = f.result.Outcome, f.result.Recorded
	e.settle(f.result.OperationID, h, f.state, f.result)
	if f.audit != nil {
		return nil, f.result, f.audit
	}
	return nil, f.result, f.result.Outcome
}

func (e *Executor) watchActive(h *ActiveHandle, stream ActiveStream, r Request, d Decision) {
	end := stream.Wait()
	h.cancel()
	phase, result := activeEnd(h.id, h.action, end)
	auditErr := e.event(h.id, r, d, phase, result.Outcome)
	result.Recorded = auditErr == nil
	e.settle(h.id, h, Dispatch{Sent: true, Outcome: result.Outcome, Recorded: result.Recorded}, result)
}

func (e *Executor) settle(id string, h *ActiveHandle, state Dispatch, result ActiveResult) {
	e.sendMu.Lock()
	if state.Sent {
		e.sends[id] = state
	} else {
		delete(e.sends, id)
	}
	if h != nil {
		h.finished, h.result = true, result
	}
	e.sendMu.Unlock()
	if h != nil {
		e.active.remove(id)
		close(h.done)
	}
}

func activeEnd(id string, a Action, end ActiveEnd) (string, ActiveResult) {
	result := ActiveResult{OperationID: id, Started: true, Outcome: Unknown}
	switch {
	case end.Err != nil:
		return "unknown", result
	case a == Exec && end.ExitKnown:
		result.ExitCode, result.ExitKnown, result.Outcome = end.ExitCode, true, Succeeded
		if end.ExitCode != 0 {
			result.Outcome = RemoteFailed
		}
		return "finished", result
	case a == PortForward && end.Closed:
		result.Outcome = Succeeded
		return "finished", result
	}
	return "unknown", result
}
