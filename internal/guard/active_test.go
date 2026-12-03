package guard

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

const (
	argvSentinel  = "argv-sentinel-rm-rf"
	stdinSentinel = "stdin-sentinel"
)

type fakeStream struct {
	life     context.Context
	end      chan ActiveEnd
	ignore   bool
	onCancel *ActiveEnd
	waiting  chan struct{}
}

func (s *fakeStream) Wait() ActiveEnd {
	close(s.waiting)
	if s.ignore {
		return <-s.end
	}
	select {
	case end := <-s.end:
		return end
	case <-s.life.Done():
		if s.onCancel != nil {
			return *s.onCancel
		}
		return ActiveEnd{Err: s.life.Err()}
	}
}

type activeFake struct {
	mu        sync.Mutex
	allowed   bool
	authErr   error
	invalid   error
	openErr   error
	failPhase string
	checkErr  error
	ignore    bool
	openHook  func(life, start context.Context) error
	events    []AuditEvent
	accesses  []Access
	opens     []Request
	streams   []*fakeStream
	unsupport bool
	realSends int
	onCancel  *ActiveEnd
	sendHook  func()
	inflight  int
	overlap   bool
	slowAudit time.Duration
	onRecord  func(AuditEvent)
	onCheck   func()
	afterSave func(AuditEvent)
}

func (f *activeFake) Allowed(_ context.Context, a Access) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.accesses = append(f.accesses, a)
	return f.allowed, f.authErr
}
func (f *activeFake) Supported(Action) bool { return !f.unsupport }
func (f *activeFake) Observe(_ context.Context, _ Action, t Target) (Observation, error) {
	return Observation{Target: t}, nil
}
func (f *activeFake) Validate(context.Context, Request) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.invalid
}
func (f *activeFake) Send(_ context.Context, r Request, dry bool) error {
	if dry {
		return nil
	}
	f.mu.Lock()
	f.realSends++
	hook := f.sendHook
	f.mu.Unlock()
	if hook != nil {
		hook()
	}
	if Active(r.Action) {
		return errors.New("short path used")
	}
	return nil
}
func (f *activeFake) Check(bool) error {
	f.mu.Lock()
	hook := f.onCheck
	f.mu.Unlock()
	if hook != nil {
		hook()
	}
	f.mu.Lock()
	f.inflight++
	if f.inflight > 1 {
		f.overlap = true
	}
	slow := f.slowAudit
	f.mu.Unlock()
	time.Sleep(slow)
	f.mu.Lock()
	defer f.mu.Unlock()
	f.inflight--
	return f.checkErr
}
func (f *activeFake) Record(e AuditEvent) error {
	f.mu.Lock()
	hook := f.onRecord
	f.mu.Unlock()
	if hook != nil {
		hook(e)
	}
	f.mu.Lock()
	f.inflight++
	if f.inflight > 1 {
		f.overlap = true
	}
	slow := f.slowAudit
	f.mu.Unlock()
	time.Sleep(slow)
	f.mu.Lock()
	defer f.mu.Unlock()
	f.inflight--
	if e.Phase == f.failPhase {
		return AuditFailed
	}
	f.events = append(f.events, e)
	if after := f.afterSave; after != nil {
		f.mu.Unlock()
		defer f.mu.Lock()
		after(e)
	}
	return nil
}
func (f *activeFake) Open(life, start context.Context, r Request) (ActiveStream, error) {
	f.mu.Lock()
	f.opens = append(f.opens, r)
	hook, err, ignore := f.openHook, f.openErr, f.ignore
	f.mu.Unlock()
	if hook != nil {
		if err := hook(life, start); err != nil {
			return nil, err
		}
	}
	if err != nil {
		return nil, err
	}
	f.mu.Lock()
	s := &fakeStream{life: life, end: make(chan ActiveEnd, 1), ignore: ignore, onCancel: f.onCancel, waiting: make(chan struct{})}
	f.streams = append(f.streams, s)
	f.mu.Unlock()
	return s, nil
}

func (f *activeFake) phases(id string) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, e := range f.events {
		if e.OperationID == id {
			out = append(out, e.Phase+":"+string(e.Outcome))
		}
	}
	return out
}

func (f *activeFake) openCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.opens)
}

func (f *activeFake) stream(i int) *fakeStream {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.streams[i]
}

type activeClock struct {
	mu   sync.Mutex
	now  time.Time
	hook func()
}

func (c *activeClock) Now() time.Time {
	c.mu.Lock()
	hook := c.hook
	c.mu.Unlock()
	if hook != nil {
		hook()
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *activeClock) advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

func activeExecutor(t *testing.T) (*Executor, *activeFake, *activeClock) {
	t.Helper()
	f := &activeFake{allowed: true}
	clock := &activeClock{now: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}
	e, err := NewExecutor(context.Background(), guardSession(), NewPolicy(true), f, f, f, clock)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(e.Close)
	return e, f, clock
}

func execRequest() Request {
	r := guardRequest()
	r.Action = Exec
	r.Parameters = Parameters{Container: "app", Command: []string{"sh", "-c", argvSentinel}}
	return r
}

func forwardRequest() Request {
	r := guardRequest()
	r.Action = PortForward
	r.Parameters = Parameters{Address: "127.0.0.1", LocalPort: 8080, RemotePort: 80}
	return r
}

var approved = Confirmation{Approved: true, Resource: "pod"}

func prepareActive(t *testing.T, e *Executor, r Request) Preview {
	t.Helper()
	p, err := e.Prepare(context.Background(), r)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func waitDone(t *testing.T, h *ActiveHandle) ActiveResult {
	t.Helper()
	select {
	case <-h.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("handle never finished")
	}
	r, ok := h.Result()
	if !ok {
		t.Fatal("finished handle without result")
	}
	return r
}

func TestActiveLifecycleIsAudited(t *testing.T) {
	for _, tc := range []struct {
		name  string
		r     Request
		end   ActiveEnd
		phase string
		want  Reason
		exit  bool
	}{
		{"exit zero", execRequest(), ActiveEnd{ExitKnown: true}, "finished", Succeeded, true},
		{"exit non zero", execRequest(), ActiveEnd{ExitCode: 3, ExitKnown: true}, "finished", RemoteFailed, true},
		{"exec clean end without exit", execRequest(), ActiveEnd{}, "unknown", Unknown, false},
		{"exec closed is not an exit", execRequest(), ActiveEnd{Closed: true}, "unknown", Unknown, false},
		{"exec code without evidence", execRequest(), ActiveEnd{ExitCode: 7}, "unknown", Unknown, false},
		{"exit with error", execRequest(), ActiveEnd{ExitKnown: true, Err: errors.New("late")}, "unknown", Unknown, false},
		{"stream lost", execRequest(), ActiveEnd{Err: errors.New("websocket closed: " + stdinSentinel)}, "unknown", Unknown, false},
		{"forward closed", forwardRequest(), ActiveEnd{Closed: true}, "finished", Succeeded, false},
		{"forward clean end without close", forwardRequest(), ActiveEnd{}, "unknown", Unknown, false},
		{"forward exit is not a close", forwardRequest(), ActiveEnd{ExitKnown: true}, "unknown", Unknown, false},
		{"forward lost", forwardRequest(), ActiveEnd{Closed: true, Err: errors.New("reset")}, "unknown", Unknown, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, f, _ := activeExecutor(t)
			p := prepareActive(t, e, tc.r)
			h, started, err := e.StartActive(context.Background(), p.ID, approved)
			if err != nil || h == nil || !started.Started || !started.Recorded || h.ID() != p.ID || h.Action() != tc.r.Action {
				t.Fatal(started, err)
			}
			if got := f.phases(p.ID); strings.Join(got, ",") != "preview:,intent:,started:" {
				t.Fatal(got)
			}
			if _, done := h.Result(); done || e.ActiveCount() != 1 || !e.Dispatch(p.ID).Sent {
				t.Fatal("a live handle has no result yet")
			}
			f.stream(0).end <- tc.end
			r := waitDone(t, h)
			if r.Outcome != tc.want || r.ExitKnown != tc.exit || r.ExitCode != map[bool]int{true: tc.end.ExitCode}[tc.exit] || !r.Started || !r.Recorded {
				t.Fatalf("%+v", r)
			}
			if got := f.phases(p.ID); got[len(got)-1] != tc.phase+":"+string(tc.want) || len(got) != 4 {
				t.Fatal(got)
			}
			if d := e.Dispatch(p.ID); d != (Dispatch{Sent: true, Outcome: tc.want, Recorded: true}) || e.ActiveCount() != 0 || f.openCount() != 1 {
				t.Fatal(d)
			}
			raw, err := json.Marshal(f.events)
			if err != nil {
				t.Fatal(err)
			}
			for _, secret := range []string{argvSentinel, stdinSentinel, "sh -c", `"-c"`} {
				if strings.Contains(string(raw), secret) {
					t.Fatalf("audit leaked %q", secret)
				}
			}
		})
	}
}

func TestStartActiveRefusesBeforeHandshake(t *testing.T) {
	for _, tc := range []struct {
		name    string
		change  func(*Executor, *activeFake, *activeClock)
		confirm Confirmation
		want    Reason
		phase   string
	}{
		{"read only", func(e *Executor, _ *activeFake, _ *activeClock) { e.policy = NewPolicy(false) }, approved, ReadOnly, "denied"},
		{"protected", func(e *Executor, _ *activeFake, _ *activeClock) { e.session.Environment.Protected = true }, approved, ReadOnly, "denied"},
		{"config", func(e *Executor, _ *activeFake, _ *activeClock) { e.session.Environment.Valid = false }, approved, InvalidConfig, "denied"},
		{"identity", func(e *Executor, _ *activeFake, _ *activeClock) { e.session.Identity = "" }, approved, Invalid, "denied"},
		{"not approved", nil, Confirmation{Resource: "pod"}, ConfirmationRequired, "denied"},
		{"wrong name", nil, Confirmation{Approved: true, Resource: "other"}, ConfirmationRequired, "denied"},
		{"ssar denied", func(_ *Executor, f *activeFake, _ *activeClock) { f.allowed = false }, approved, Denied, "denied"},
		{"ssar inconclusive", func(_ *Executor, f *activeFake, _ *activeClock) { f.authErr = errors.New("private") }, approved, Unavailable, "unavailable"},
		{"recreated", func(_ *Executor, f *activeFake, _ *activeClock) { f.invalid = Stale }, approved, Stale, "denied"},
		{"expired", func(_ *Executor, _ *activeFake, c *activeClock) { c.advance(3 * time.Minute) }, approved, Canceled, "canceled"},
		{"no transport", func(_ *Executor, f *activeFake, _ *activeClock) { f.unsupport = true }, approved, Unsupported, "denied"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, f, clock := activeExecutor(t)
			p := prepareActive(t, e, execRequest())
			before := len(f.events)
			if tc.change != nil {
				tc.change(e, f, clock)
			}
			h, r, err := e.StartActive(context.Background(), p.ID, tc.confirm)
			if h != nil || !errors.Is(err, tc.want) || r.Outcome != tc.want || r.Started || f.openCount() != 0 {
				t.Fatal(h, r, err, f.openCount())
			}
			if got := f.phases(p.ID)[before:]; len(got) != 1 || got[0] != tc.phase+":"+string(tc.want) {
				t.Fatal(got)
			}
			if _, _, err = e.StartActive(context.Background(), p.ID, approved); !errors.Is(err, Invalid) || f.openCount() != 0 {
				t.Fatal("a consumed preview cannot start again", err)
			}
		})
	}
}

func TestStartActiveWithoutAuditNeverOpens(t *testing.T) {
	for name, change := range map[string]func(*activeFake){
		"refused path": func(f *activeFake) { f.checkErr = RefusedOwner },
		"intent":       func(f *activeFake) { f.failPhase = "intent" },
	} {
		t.Run(name, func(t *testing.T) {
			e, f, _ := activeExecutor(t)
			p := prepareActive(t, e, execRequest())
			change(f)
			if h, _, err := e.StartActive(context.Background(), p.ID, approved); h != nil || !errors.Is(err, AuditFailed) || f.openCount() != 0 || !e.AuditBlocked() {
				t.Fatal(h, err)
			}
		})
	}
}

func TestShortAndActivePathsStaySeparate(t *testing.T) {
	e, f, _ := activeExecutor(t)
	active := prepareActive(t, e, execRequest())
	if r, err := e.Execute(context.Background(), active.ID, approved); !errors.Is(err, Unsupported) || r.Outcome != Unsupported || f.openCount() != 0 {
		t.Fatal("Execute never runs an active session", r, err)
	}
	short := prepareActive(t, e, guardRequest())
	if h, r, err := e.StartActive(context.Background(), short.ID, approved); h != nil || !errors.Is(err, Unsupported) || r.Outcome != Unsupported || f.openCount() != 0 {
		t.Fatal("StartActive never runs a short mutation", r, err)
	}
	if got := f.phases(short.ID); got[len(got)-1] != "denied:unsupported" || f.realSends != 0 {
		t.Fatal(got, f.realSends)
	}
}

func TestHandshakeFailuresAreTyped(t *testing.T) {
	for _, tc := range []struct {
		err   error
		phase string
		want  Reason
		sent  bool
	}{
		{NotSent{Unavailable}, "failed", Unavailable, false},
		{NotSent{Canceled}, "failed", Canceled, false},
		{NotSent{Succeeded}, "failed", Unavailable, false},
		{Denied, "failed", Denied, true},
		{Stale, "failed", Stale, true},
		{errors.New("upgrade reset"), "unknown", Unknown, true},
		{context.DeadlineExceeded, "unknown", Unknown, true},
	} {
		e, f, _ := activeExecutor(t)
		p := prepareActive(t, e, execRequest())
		f.openErr = tc.err
		var life context.Context
		f.openHook = func(l, _ context.Context) error {
			life = l
			return nil
		}
		h, r, err := e.StartActive(context.Background(), p.ID, approved)
		if h != nil || r.Outcome != tc.want || !errors.Is(err, tc.want) || r.Started || f.openCount() != 1 || life.Err() == nil || e.ActiveCount() != 0 {
			t.Fatal(tc.err, r, err)
		}
		if got := f.phases(p.ID); got[len(got)-1] != tc.phase+":"+string(tc.want) {
			t.Fatal(tc.err, got)
		}
		if d := e.Dispatch(p.ID); d.Sent != tc.sent || tc.sent && d.Outcome != tc.want {
			t.Fatal(tc.err, d)
		}
		if _, _, err = e.StartActive(context.Background(), p.ID, approved); !errors.Is(err, Invalid) || f.openCount() != 1 {
			t.Fatal("no automatic retry", err)
		}
	}
}

func TestDeadlineBoundsOnlyTheHandshake(t *testing.T) {
	e, f, clock := activeExecutor(t)
	p := prepareActive(t, e, execRequest())
	clock.advance(2*time.Minute - 50*time.Millisecond)
	var startDeadline time.Time
	f.openHook = func(life, start context.Context) error {
		var ok bool
		if startDeadline, ok = start.Deadline(); !ok {
			return errors.New("start has no deadline")
		}
		if _, ok = life.Deadline(); ok {
			return errors.New("stream must not inherit the preview deadline")
		}
		return nil
	}
	h, _, err := e.StartActive(context.Background(), p.ID, approved)
	if err != nil || time.Until(startDeadline) > 100*time.Millisecond {
		t.Fatal(err, startDeadline)
	}
	time.Sleep(150 * time.Millisecond)
	clock.advance(10 * time.Minute)
	select {
	case <-h.Done():
		t.Fatal("the stream outlived the preview deadline")
	default:
	}
	f.stream(0).end <- ActiveEnd{ExitKnown: true}
	if r := waitDone(t, h); r.Outcome != Succeeded {
		t.Fatal(r)
	}
}

func TestSlowHandshakeIsCutByTheDeadline(t *testing.T) {
	e, f, clock := activeExecutor(t)
	p := prepareActive(t, e, execRequest())
	clock.advance(2*time.Minute - 30*time.Millisecond)
	f.openHook = func(_, start context.Context) error {
		<-start.Done()
		return NotSent{Canceled}
	}
	started := time.Now()
	h, r, err := e.StartActive(context.Background(), p.ID, approved)
	if h != nil || !errors.Is(err, Canceled) || r.Outcome != Canceled || time.Since(started) > 2*time.Second {
		t.Fatal(r, err)
	}
}

func TestStreamBelongsToTheSessionNotTheCaller(t *testing.T) {
	e, f, _ := activeExecutor(t)
	p := prepareActive(t, e, forwardRequest())
	caller, cancel := context.WithCancel(context.Background())
	h, _, err := e.StartActive(caller, p.ID, approved)
	if err != nil {
		t.Fatal(err)
	}
	cancel()
	<-f.stream(0).waiting
	select {
	case <-h.Done():
		t.Fatal("canceling the caller must not end the stream")
	case <-time.After(50 * time.Millisecond):
	}
	h.Cancel()
	if r := waitDone(t, h); r.Outcome != Unknown {
		t.Fatal("a local cancel without remote confirmation stays unknown", r)
	}
}

func TestMutexIsReleasedAfterTheHandshake(t *testing.T) {
	e, f, _ := activeExecutor(t)
	p := prepareActive(t, e, execRequest())
	h, _, err := e.StartActive(context.Background(), p.ID, approved)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := e.Prepare(context.Background(), forwardRequest())
		done <- err
	}()
	select {
	case err = <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("a live stream holds the executor")
	}
	f.stream(0).end <- ActiveEnd{}
	waitDone(t, h)
}

func TestNoDoubleAdmissionDuringHandshake(t *testing.T) {
	e, f, _ := activeExecutor(t)
	first, second := prepareActive(t, e, execRequest()), prepareActive(t, e, forwardRequest())
	entered, release := make(chan struct{}), make(chan struct{})
	f.openHook = func(_, _ context.Context) error {
		f.mu.Lock()
		n := len(f.opens)
		f.mu.Unlock()
		if n == 1 {
			close(entered)
			<-release
		}
		return nil
	}
	results := make(chan *ActiveHandle, 2)
	go func() {
		h, _, _ := e.StartActive(context.Background(), first.ID, approved)
		results <- h
	}()
	<-entered
	go func() {
		h, _, _ := e.StartActive(context.Background(), second.ID, approved)
		results <- h
	}()
	time.Sleep(50 * time.Millisecond)
	if f.openCount() != 1 {
		t.Fatal("a second handshake started while the first was admitted")
	}
	close(release)
	a, b := <-results, <-results
	if a == nil || b == nil || f.openCount() != 2 || e.ActiveCount() != 2 {
		t.Fatal(a, b, f.openCount())
	}
	e.Close()
}

func TestActiveSessionsAreLimited(t *testing.T) {
	e, f, _ := activeExecutor(t)
	var handles []*ActiveHandle
	for range MaxActive {
		h, _, err := e.StartActive(context.Background(), prepareActive(t, e, forwardRequest()).ID, approved)
		if err != nil {
			t.Fatal(err)
		}
		handles = append(handles, h)
	}
	extra := prepareActive(t, e, forwardRequest())
	if h, r, err := e.StartActive(context.Background(), extra.ID, approved); h != nil || !errors.Is(err, Unavailable) || r.Outcome != Unavailable || f.openCount() != MaxActive {
		t.Fatal(r, err)
	}
	handles[0].Cancel()
	waitDone(t, handles[0])
	again := prepareActive(t, e, forwardRequest())
	if _, _, err := e.StartActive(context.Background(), again.ID, approved); err != nil {
		t.Fatal("a freed slot admits a new session", err)
	}
}

func TestConcurrentStartsRespectTheLimit(t *testing.T) {
	e, f, _ := activeExecutor(t)
	var ids []string
	for range 12 {
		ids = append(ids, prepareActive(t, e, forwardRequest()).ID)
	}
	var wg sync.WaitGroup
	var mu sync.Mutex
	admitted := 0
	for _, id := range ids {
		wg.Go(func() {
			if h, _, err := e.StartActive(context.Background(), id, approved); err == nil && h != nil {
				mu.Lock()
				admitted++
				mu.Unlock()
			}
		})
	}
	wg.Wait()
	if admitted != MaxActive || e.ActiveCount() != MaxActive || f.openCount() != MaxActive {
		t.Fatal(admitted, e.ActiveCount(), f.openCount())
	}
}

func TestCloseCancelsAndAwaitsHandles(t *testing.T) {
	e, f, _ := activeExecutor(t)
	var handles []*ActiveHandle
	for _, r := range []Request{execRequest(), forwardRequest()} {
		h, _, err := e.StartActive(context.Background(), prepareActive(t, e, r).ID, approved)
		if err != nil {
			t.Fatal(err)
		}
		handles = append(handles, h)
	}
	e.Close()
	for _, h := range handles {
		select {
		case <-h.Done():
		default:
			t.Fatal("Close returned before the handle finished")
		}
		if r, _ := h.Result(); r.Outcome != Unknown {
			t.Fatal(r)
		}
		if got := f.phases(h.ID()); got[len(got)-1] != "unknown:outcome_unknown" {
			t.Fatal(got)
		}
	}
	if e.ActiveCount() != 0 {
		t.Fatal(e.ActiveCount())
	}
}

func TestCloseIsBoundedWhenTheStreamIgnoresCancel(t *testing.T) {
	e, f, _ := activeExecutor(t)
	f.ignore = true
	h, _, err := e.StartActive(context.Background(), prepareActive(t, e, execRequest()).ID, approved)
	if err != nil {
		t.Fatal(err)
	}
	started := time.Now()
	e.Close()
	if took := time.Since(started); took < closeWait || took > closeWait+time.Second {
		t.Fatal(took)
	}
	f.stream(0).end <- ActiveEnd{Err: errors.New("late")}
	if r := waitDone(t, h); r.Outcome != Unknown {
		t.Fatal(r)
	}
}

func TestStartedAuditFailureStopsTheStream(t *testing.T) {
	e, f, _ := activeExecutor(t)
	f.failPhase = "started"
	p := prepareActive(t, e, execRequest())
	h, r, err := e.StartActive(context.Background(), p.ID, approved)
	if h == nil || !errors.Is(err, AuditFailed) || r.Outcome != Unknown || !r.Started || !e.AuditBlocked() {
		t.Fatal(h, r, err)
	}
	if got := waitDone(t, h); got.Outcome != Unknown || got.Recorded {
		t.Fatal(got)
	}
	if d := e.Dispatch(p.ID); !d.Sent || d.Recorded {
		t.Fatal(d)
	}
	if _, err = e.Prepare(context.Background(), forwardRequest()); !errors.Is(err, AuditFailed) || f.openCount() != 1 {
		t.Fatal("a broken audit blocks new sessions", err)
	}
}

func TestSessionClosedBeforeStart(t *testing.T) {
	e, f, _ := activeExecutor(t)
	p := prepareActive(t, e, execRequest())
	e.Close()
	if h, r, err := e.StartActive(context.Background(), p.ID, approved); h != nil || !errors.Is(err, Canceled) || r.Outcome != Canceled || f.openCount() != 0 {
		t.Fatal(r, err)
	}
	if got := f.phases(p.ID); len(got) != 2 || got[1] != "canceled:canceled" {
		t.Fatal(got)
	}
}

func TestCancelWithoutEvidenceIsUnknown(t *testing.T) {
	for _, tc := range []struct {
		name     string
		r        Request
		onCancel ActiveEnd
		close    bool
		want     Reason
	}{
		{"exec cancel clean", execRequest(), ActiveEnd{}, false, Unknown},
		{"exec close clean", execRequest(), ActiveEnd{}, true, Unknown},
		{"forward cancel clean", forwardRequest(), ActiveEnd{}, false, Unknown},
		{"forward close clean", forwardRequest(), ActiveEnd{}, true, Unknown},
		{"exec cancel with remote exit", execRequest(), ActiveEnd{ExitKnown: true}, false, Succeeded},
		{"forward cancel with listener closed", forwardRequest(), ActiveEnd{Closed: true}, false, Succeeded},
		{"forward close with listener closed", forwardRequest(), ActiveEnd{Closed: true}, true, Succeeded},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, f, _ := activeExecutor(t)
			f.onCancel = &tc.onCancel
			h, _, err := e.StartActive(context.Background(), prepareActive(t, e, tc.r).ID, approved)
			if err != nil {
				t.Fatal(err)
			}
			if tc.close {
				e.Close()
			} else {
				h.Cancel()
			}
			if r := waitDone(t, h); r.Outcome != tc.want || !r.Recorded {
				t.Fatal(r)
			}
		})
	}
}

func TestConfirmedEndRacingCancel(t *testing.T) {
	for range 50 {
		e, f, _ := activeExecutor(t)
		h, _, err := e.StartActive(context.Background(), prepareActive(t, e, execRequest()).ID, approved)
		if err != nil {
			t.Fatal(err)
		}
		go h.Cancel()
		f.stream(0).end <- ActiveEnd{ExitKnown: true, ExitCode: 2}
		r := waitDone(t, h)
		if r.Outcome != RemoteFailed && r.Outcome != Unknown || r.Outcome == Unknown && r.ExitKnown {
			t.Fatal(r)
		}
		if got := f.phases(h.ID()); len(got) != 4 {
			t.Fatal(got)
		}
		e.Close()
	}
}

func TestStreamEndAuditWaitsForAnOpenHandshake(t *testing.T) {
	e, f, _ := activeExecutor(t)
	first, err := startOne(t, e, forwardRequest())
	if err != nil {
		t.Fatal(err)
	}
	second := prepareActive(t, e, execRequest())
	entered, release := make(chan struct{}), make(chan struct{})
	f.openHook = func(_, _ context.Context) error {
		close(entered)
		<-release
		return nil
	}
	f.failPhase = "finished"
	started := make(chan error, 1)
	go func() {
		_, _, err := e.StartActive(context.Background(), second.ID, approved)
		started <- err
	}()
	<-entered
	f.stream(0).end <- ActiveEnd{Closed: true}
	select {
	case <-first.Done():
		t.Fatal("the end of a stream was audited in the middle of another handshake")
	case <-time.After(50 * time.Millisecond):
	}
	if e.AuditBlocked() {
		t.Fatal("audit failed while the handshake was being decided")
	}
	close(release)
	if err := <-started; err != nil {
		t.Fatal("the handshake was decided before the failure", err)
	}
	if r := waitDone(t, first); r.Recorded || r.Outcome != Succeeded || !e.AuditBlocked() {
		t.Fatal(r)
	}
	if got := f.phases(second.ID); strings.Join(got, ",") != "preview:,intent:,started:" {
		t.Fatal(got)
	}
	if _, err := e.Prepare(context.Background(), execRequest()); !errors.Is(err, AuditFailed) || f.openCount() != 2 {
		t.Fatal("no new preview after the audit failed", err, f.openCount())
	}
}

func startOne(t *testing.T, e *Executor, r Request) (*ActiveHandle, error) {
	t.Helper()
	h, _, err := e.StartActive(context.Background(), prepareActive(t, e, r).ID, approved)
	return h, err
}

func TestFailedEndAuditBlocksTheNextHandshake(t *testing.T) {
	e, f, _ := activeExecutor(t)
	first, err := startOne(t, e, forwardRequest())
	if err != nil {
		t.Fatal(err)
	}
	second := prepareActive(t, e, execRequest())
	f.failPhase = "finished"
	f.stream(0).end <- ActiveEnd{Closed: true}
	if r := waitDone(t, first); r.Recorded || r.Outcome != Succeeded {
		t.Fatal(r)
	}
	if h, _, err := e.StartActive(context.Background(), second.ID, approved); h != nil || !errors.Is(err, AuditFailed) || f.openCount() != 1 {
		t.Fatal(h, err)
	}
}

func TestStreamEndAuditWaitsForAShortSend(t *testing.T) {
	e, f, _ := activeExecutor(t)
	first, err := startOne(t, e, forwardRequest())
	if err != nil {
		t.Fatal(err)
	}
	short := prepareActive(t, e, guardRequest())
	entered, release := make(chan struct{}), make(chan struct{})
	f.sendHook = func() {
		close(entered)
		<-release
	}
	f.failPhase = "finished"
	done := make(chan error, 1)
	go func() {
		_, err := e.Execute(context.Background(), short.ID, approved)
		done <- err
	}()
	<-entered
	f.stream(0).end <- ActiveEnd{Closed: true}
	select {
	case <-first.Done():
		t.Fatal("the end of a stream was audited while a short mutation was being sent")
	case <-time.After(50 * time.Millisecond):
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if got := f.phases(short.ID); got[len(got)-1] != "result:succeeded" {
		t.Fatal(got)
	}
	if r := waitDone(t, first); r.Recorded || !e.AuditBlocked() {
		t.Fatal(r)
	}
}

func TestAuditorIsNeverCalledConcurrently(t *testing.T) {
	e, f, _ := activeExecutor(t)
	f.slowAudit = time.Millisecond
	var handles []*ActiveHandle
	for range MaxActive {
		h, err := startOne(t, e, forwardRequest())
		if err != nil {
			t.Fatal(err)
		}
		handles = append(handles, h)
	}
	var wg sync.WaitGroup
	for i := range MaxActive {
		wg.Go(func() { f.stream(i).end <- ActiveEnd{Closed: true} })
		wg.Go(func() { _, _ = e.Prepare(context.Background(), execRequest()) })
		wg.Go(func() { _ = e.CheckAudit(true) })
	}
	wg.Wait()
	for _, h := range handles {
		waitDone(t, h)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.overlap {
		t.Fatal("two audit records overlapped")
	}
}

func TestLateEndAfterCloseIsVisible(t *testing.T) {
	for _, tc := range []struct {
		name      string
		failPhase string
		recorded  bool
	}{
		{"recorded late", "", true},
		{"late record fails", "finished", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, f, _ := activeExecutor(t)
			f.ignore = true
			h, err := startOne(t, e, execRequest())
			if err != nil {
				t.Fatal(err)
			}
			e.Close()
			if got := e.Unfinished(); len(got) != 1 || got[0] != h.ID() {
				t.Fatal(got)
			}
			if d := e.Dispatch(h.ID()); d != (Dispatch{Sent: true, Outcome: Unknown}) {
				t.Fatal(d)
			}
			if _, done := h.Result(); done {
				t.Fatal("the handle outlived Close and has no result yet")
			}
			f.mu.Lock()
			f.failPhase = tc.failPhase
			f.mu.Unlock()
			f.stream(0).end <- ActiveEnd{ExitKnown: true}
			r := waitDone(t, h)
			if r.Recorded != tc.recorded || r.Outcome != Succeeded {
				t.Fatal(r)
			}
			if d := e.Dispatch(h.ID()); d != (Dispatch{Sent: true, Outcome: Succeeded, Recorded: tc.recorded}) || e.AuditBlocked() == tc.recorded {
				t.Fatal(d, e.AuditBlocked())
			}
			if got := f.phases(h.ID()); tc.recorded != (got[len(got)-1] == "finished:succeeded") {
				t.Fatal(got)
			}
			e.Close()
			if got := e.Unfinished(); len(got) != 1 {
				t.Fatal("Unfinished keeps the handles left by the first Close", got)
			}
		})
	}
}

func TestAuditCheckWaitsForAnOpenHandshake(t *testing.T) {
	e, f, _ := activeExecutor(t)
	p := prepareActive(t, e, execRequest())
	entered, release := make(chan struct{}), make(chan struct{})
	f.openHook = func(_, _ context.Context) error {
		close(entered)
		<-release
		return nil
	}
	started := make(chan error, 1)
	go func() {
		_, _, err := e.StartActive(context.Background(), p.ID, approved)
		started <- err
	}()
	<-entered
	f.mu.Lock()
	f.checkErr = RefusedOwner
	f.mu.Unlock()
	observed := make(chan error, 1)
	go func() {
		_, err := e.Observe(context.Background(), Exec, execRequest().Target)
		observed <- err
	}()
	select {
	case err := <-observed:
		t.Fatal("an audit check failed in the middle of a handshake", err)
	case <-time.After(50 * time.Millisecond):
	}
	if e.AuditBlocked() {
		t.Fatal("audit blocked while the handshake was being decided")
	}
	close(release)
	if err := <-started; err != nil {
		t.Fatal(err)
	}
	if err := <-observed; !errors.Is(err, AuditFailed) || !e.AuditBlocked() {
		t.Fatal(err)
	}
	if got := f.phases(p.ID); strings.Join(got, ",") != "preview:,intent:,started:" {
		t.Fatal(got)
	}
}

func TestMarkingNeverOverwritesAFinalResult(t *testing.T) {
	e, f, _ := activeExecutor(t)
	h, err := startOne(t, e, forwardRequest())
	if err != nil {
		t.Fatal(err)
	}
	snapshot := e.active.all()
	f.stream(0).end <- ActiveEnd{Closed: true}
	waitDone(t, h)
	e.markUnfinished(snapshot)
	if got := e.Unfinished(); len(got) != 0 {
		t.Fatal(got)
	}
	if d := e.Dispatch(h.ID()); d != (Dispatch{Sent: true, Outcome: Succeeded, Recorded: true}) {
		t.Fatal(d)
	}
}

func TestMarkingRacingTheFinalResult(t *testing.T) {
	for i := range 40 {
		e, f, _ := activeExecutor(t)
		h, err := startOne(t, e, forwardRequest())
		if err != nil {
			t.Fatal(err)
		}
		snapshot := e.active.all()
		e.sendMu.Lock()
		f.stream(0).end <- ActiveEnd{Closed: true}
		marked := make(chan struct{})
		go func() {
			defer close(marked)
			e.markUnfinished(snapshot)
		}()
		time.Sleep(time.Duration(i%4) * time.Millisecond)
		e.sendMu.Unlock()
		<-marked
		waitDone(t, h)
		if d := e.Dispatch(h.ID()); d != (Dispatch{Sent: true, Outcome: Succeeded, Recorded: true}) {
			t.Fatal(i, d, e.Unfinished())
		}
		e.Close()
	}
}

func TestOpenBlockedPastClose(t *testing.T) {
	for _, tc := range []struct {
		name     string
		openErr  error
		started  bool
		want     Reason
		wantErr  Reason
		phase    string
		final    Reason
		dispatch Dispatch
	}{
		{"late success", nil, true, Unknown, Canceled, "unknown", Unknown, Dispatch{Sent: true, Outcome: Unknown, Recorded: true}},
		{"late failure", errors.New("reset"), false, Unknown, Unknown, "unknown", Unknown, Dispatch{Sent: true, Outcome: Unknown, Recorded: true}},
		{"late refusal", NotSent{Canceled}, false, Canceled, Canceled, "failed", Canceled, Dispatch{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, f, _ := activeExecutor(t)
			p := prepareActive(t, e, execRequest())
			entered, release := make(chan struct{}), make(chan struct{})
			f.openHook = func(_, _ context.Context) error {
				close(entered)
				<-release
				return tc.openErr
			}
			type outcome struct {
				h   *ActiveHandle
				r   ActiveResult
				err error
			}
			done := make(chan outcome, 1)
			go func() {
				h, r, err := e.StartActive(context.Background(), p.ID, approved)
				done <- outcome{h, r, err}
			}()
			<-entered
			e.Close()
			if got := e.Unfinished(); len(got) != 1 || got[0] != p.ID {
				t.Fatal("a handshake in flight at Close is reported", got)
			}
			if d := e.Dispatch(p.ID); d != (Dispatch{Sent: true, Outcome: Unknown}) {
				t.Fatal(d)
			}
			close(release)
			o := <-done
			if (o.h != nil) != tc.started || o.r.Outcome != tc.want || !errors.Is(o.err, tc.wantErr) {
				t.Fatal(o.h != nil, o.r, o.err)
			}
			if o.h != nil {
				if r := waitDone(t, o.h); r.Outcome != Unknown || !r.Recorded {
					t.Fatal(r)
				}
			}
			got := f.phases(p.ID)
			if got[len(got)-1] != tc.phase+":"+string(tc.final) || tc.started != slices.Contains(got, "started:") {
				t.Fatal(got)
			}
			if d := e.Dispatch(p.ID); d != tc.dispatch || e.ActiveCount() != 0 {
				t.Fatal(d, e.ActiveCount())
			}
			if got := e.Unfinished(); len(got) != 1 {
				t.Fatal(got)
			}
		})
	}
}

func TestCloseBetweenPreflightAndAdmission(t *testing.T) {
	e, f, clock := activeExecutor(t)
	p := prepareActive(t, e, execRequest())
	paused, resume := make(chan struct{}), make(chan struct{})
	var once sync.Once
	clock.mu.Lock()
	clock.hook = func() {
		if slices.Contains(f.phases(p.ID), "intent:") {
			once.Do(func() {
				close(paused)
				<-resume
			})
		}
	}
	clock.mu.Unlock()
	type outcome struct {
		started bool
		r       ActiveResult
		err     error
	}
	done := make(chan outcome, 1)
	go func() {
		h, r, err := e.StartActive(context.Background(), p.ID, approved)
		done <- outcome{h != nil, r, err}
	}()
	<-paused
	began := time.Now()
	e.Close()
	if time.Since(began) < closeWait {
		t.Fatal("Close did not wait for the paused start")
	}
	if got := e.Unfinished(); len(got) != 0 {
		t.Fatal(got)
	}
	close(resume)
	o := <-done
	if o.started || !errors.Is(o.err, Canceled) || o.r.Outcome != Canceled || f.openCount() != 0 || e.ActiveCount() != 0 {
		t.Fatal(o, f.openCount())
	}
	if got := f.phases(p.ID); got[len(got)-1] != "failed:canceled" {
		t.Fatal(got)
	}
	if d := e.Dispatch(p.ID); d.Sent {
		t.Fatal(d)
	}
}
