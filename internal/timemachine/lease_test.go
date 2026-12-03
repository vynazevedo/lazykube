package timemachine

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"
)

func consumer(t *testing.T, j *Journal) *Consumer {
	t.Helper()
	c, err := j.Register(ConsumerSpec{Lines: 40, Width: 120})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close(context.Background()) })
	return c
}

func lease(t *testing.T, c *Consumer) *ReadLease {
	t.Helper()
	l, err := c.Open()
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func filled(t *testing.T, n int) *Journal {
	t.Helper()
	j := newTestJournal(t, 0)
	for i := range n {
		mustUpsert(t, j, testPod(fmt.Sprintf("p%d", i), fmt.Sprintf("uid-%d", i), 0))
	}
	return j
}

func TestTwoSlotsAndNoThird(t *testing.T) {
	j := filled(t, 3)
	a, b := consumer(t, j), consumer(t, j)
	la, lb := lease(t, a), lease(t, b)
	slotA, slotB := la.s.Load(), lb.s.Load()
	before := j.Usage()
	if _, err := a.Open(); !errors.Is(err, ErrReaders) {
		t.Fatal(err)
	}
	if n := testing.AllocsPerRun(20, func() { _, _ = b.Open() }); n != 0 {
		t.Fatal("a refused lease allocates nothing", n)
	}
	if after := j.Usage(); after.Used != before.Used || after.Classes[ClassRead] != readSlots*slotCost {
		t.Fatal(after)
	}
	if err := la.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := la.Close(context.Background()); err != nil {
		t.Fatal("close is idempotent", err)
	}
	if err := la.Read(context.Background(), ReadRequest{A: Page{Limit: 1}}, func(View) error { return nil }); !errors.Is(err, ErrLeaseClosed) {
		t.Fatal(err)
	}
	lc := lease(t, b)
	if lc.s.Load() != slotA || slotB == slotA || la.s.Load() != nil {
		t.Fatal("the freed slot is reused and the closed lease no longer reaches it")
	}
}

func TestRetainedViewExpires(t *testing.T) {
	j := filled(t, 5)
	l := lease(t, consumer(t, j))
	s := l.s.Load()
	var kept View
	err := l.Read(context.Background(), relative(j, ReadRequest{A: Page{Limit: 3}, B: Page{Limit: 2, Before: 3}}), func(v View) error {
		kept = v
		if !v.Valid() || v.Session() != j.session || v.Len(SideA) != 3 || v.Len(SideB) != 2 || v.Len(Side(9)) != 0 {
			t.Fatal(v.Len(SideA), v.Len(SideB))
		}
		if r, ok := v.Row(SideB, 0); !ok || r.Seq != j.seqBase+2 || r.Label() != "ns/p1" {
			t.Fatal(r.Seq, r.Label())
		}
		for _, bad := range []int{-1, 2, MaxPage} {
			if _, ok := v.Row(SideB, bad); ok {
				t.Fatal(bad)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if kept.Valid() || kept.Len(SideA) != 0 || kept.Session() != 0 {
		t.Fatal("a view kept after its lease reads nothing")
	}
	if _, ok := kept.Row(SideA, 0); ok {
		t.Fatal("expired row")
	}
	if s.rows[SideA][0].Seq != poisonSeq || s.rows[SideB][1].Label() != poisonLabelText {
		t.Fatal("test builds poison the slot after each lease")
	}
}

func TestRowsAreCopiesNotReferences(t *testing.T) {
	j := filled(t, 1)
	l := lease(t, consumer(t, j))
	err := l.Read(context.Background(), ReadRequest{A: Page{Limit: 1}}, func(v View) error {
		before, _ := v.Row(SideA, 0)
		mustUpsert(t, j, testPod("renamed", "uid-0", 0))
		after, _ := v.Row(SideA, 0)
		if before.Label() != "ns/p0" || after.Label() != "ns/p0" {
			t.Fatal("a name changed later does not change the row", after.Label())
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := j.Changes(1)[0].Label; got != "ns/renamed" {
		t.Fatal(got)
	}
}

func TestPagesFollowTheCursor(t *testing.T) {
	j := filled(t, 3*MaxPage)
	rows, err := readRows(j, ReadRequest{A: Page{Limit: 1 << 30}, B: Page{Before: 10, Limit: 4}})
	if err != nil {
		t.Fatal(err)
	}
	if len(rows[0]) != MaxPage || rows[0][0].Seq != 3*MaxPage || len(rows[1]) != 4 || rows[1][0].Seq != 9 || rows[1][3].Seq != 6 {
		t.Fatal(len(rows[0]), len(rows[1]))
	}
	for _, req := range []ReadRequest{{A: Page{Limit: -1}}, {A: Page{Before: 1, Limit: 5}}, {B: Page{Before: 1 << 62, Limit: 1}}} {
		rows, err := readRows(j, req)
		if err != nil || len(rows[0]) != 0 || len(rows[1]) > 1 {
			t.Fatal(req, len(rows[0]), len(rows[1]))
		}
	}
}

func TestReadErrorsAndCancel(t *testing.T) {
	j := filled(t, 1)
	l := lease(t, consumer(t, j))
	boom := errors.New("render failed")
	if err := l.Read(context.Background(), ReadRequest{A: Page{Limit: 1}}, func(View) error { return boom }); !errors.Is(err, boom) {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := l.Read(ctx, ReadRequest{}, func(View) error { t.Fatal("no read after cancel"); return nil }); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	entered, release := make(chan struct{}), make(chan struct{})
	go func() {
		_ = l.Read(context.Background(), ReadRequest{}, func(View) error {
			close(entered)
			<-release
			return nil
		})
	}()
	<-entered
	short, stop := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer stop()
	if err := l.Read(short, ReadRequest{}, func(View) error { return nil }); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal("one lease reads one page at a time", err)
	}
	close(release)
}

func TestCloseDuringReadWaitsThenFrees(t *testing.T) {
	j := filled(t, 2)
	c := consumer(t, j)
	l := lease(t, c)
	s := l.s.Load()
	entered, release := make(chan struct{}), make(chan struct{})
	readDone := make(chan error, 1)
	go func() {
		readDone <- l.Read(context.Background(), ReadRequest{A: Page{Limit: 2}}, func(v View) error {
			close(entered)
			<-release
			if v.Len(SideA) != 2 {
				return errors.New("the slot was cleared under a running read")
			}
			return nil
		})
	}()
	<-entered
	closed := make(chan error, 1)
	go func() { closed <- l.Close(context.Background()) }()
	select {
	case err := <-closed:
		t.Fatal("Close returned while the read was running", err)
	case <-time.After(20 * time.Millisecond):
	}
	close(release)
	if err := <-readDone; err != nil {
		t.Fatal(err)
	}
	if err := <-closed; err != nil {
		t.Fatal(err)
	}
	if s.owner != nil || s.n != [sidesPerSlot]int{} || s.rows[SideA][0].Seq != 0 || l.s.Load() != nil {
		t.Fatal("the slot is cleared before it is given back")
	}
	if _, err := c.Open(); err != nil {
		t.Fatal(err)
	}
}

func TestStuckReaderIsRetainedAndChargedUntilItEnds(t *testing.T) {
	l := testLedger(t, 8<<20)
	j, err := openJournal(fixedClock(), Options{}, l)
	if err != nil {
		t.Fatal(err)
	}
	mustUpsert(t, j, testPod("p", "uid-p", 0))
	c, err := j.Register(ConsumerSpec{Lines: 1, Width: 1})
	if err != nil {
		t.Fatal(err)
	}
	ls, err := c.Open()
	if err != nil {
		t.Fatal(err)
	}
	entered, release := make(chan struct{}), make(chan struct{})
	readDone := make(chan error, 1)
	go func() {
		readDone <- ls.Read(context.Background(), ReadRequest{A: Page{Limit: 1}}, func(View) error {
			close(entered)
			<-release
			return nil
		})
	}()
	<-entered
	short, stop := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer stop()
	if err := ls.Close(short); !errors.Is(err, ErrRetention) {
		t.Fatal(err)
	}
	short2, stop2 := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer stop2()
	if err := j.Close(short2); !errors.Is(err, ErrRetention) {
		t.Fatal(err)
	}
	u, lu := j.Usage(), l.Usage()
	if !u.Retaining || u.Used == 0 || !lu.Closing || lu.Used == MeasureAllowance {
		t.Fatalf("memory stays charged while a reader holds the slot: %+v %+v", u, lu)
	}
	if err := j.Close(context.Background()); !errors.Is(err, ErrRetention) {
		t.Fatal(err)
	}
	close(release)
	if err := <-readDone; err != nil {
		t.Fatal(err)
	}
	if u, lu := j.Usage(), l.Usage(); u.Retaining || lu.Closing {
		t.Fatalf("the late reader ends the close: %+v %+v", u, lu)
	}
	settles(t, "the late reader gives the history back once the collector frees it", historyHeld(j.account), 0)
	if err := j.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := c.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Open(); !errors.Is(err, ErrConsumerClosed) {
		t.Fatal(err)
	}
	if _, err := j.Register(ConsumerSpec{Lines: 1, Width: 1}); !errors.Is(err, ErrClosed) {
		t.Fatal(err)
	}
}

func TestRetainedViewReadFromAnotherGoroutine(t *testing.T) {
	j := filled(t, 4)
	l := lease(t, consumer(t, j))
	var kept View
	if err := l.Read(context.Background(), ReadRequest{A: Page{Limit: 4}}, func(v View) error { kept = v; return nil }); err != nil {
		t.Fatal(err)
	}
	stop := make(chan struct{})
	var wg sync.WaitGroup
	wg.Go(func() {
		for {
			select {
			case <-stop:
				return
			default:
			}
			if kept.Len(SideA) != 0 {
				t.Error("a stale view saw a reused slot")
				return
			}
			if r, ok := kept.Row(SideA, 0); ok || r.Seq != 0 {
				t.Error("a stale view read a row")
				return
			}
		}
	})
	for i := range 200 {
		mustUpsert(t, j, testPod("p", "uid-0", int32(i+1)))
		if err := l.Read(context.Background(), ReadRequest{A: Page{Limit: 4}, B: Page{Limit: 4}}, func(v View) error {
			if v.Len(SideA) != 4 {
				t.Error(v.Len(SideA))
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	close(stop)
	wg.Wait()
}

func TestSessionsNeverShareSlots(t *testing.T) {
	a, b := filled(t, 1), filled(t, 2)
	if a.session == b.session || a.session == 0 {
		t.Fatal("random session ids")
	}
	la, lb := lease(t, consumer(t, a)), lease(t, consumer(t, b))
	for _, tc := range []struct {
		j *Journal
		l *ReadLease
		n int
	}{{a, la, 1}, {b, lb, 2}} {
		if err := tc.l.Read(context.Background(), ReadRequest{A: Page{Limit: 5}}, func(v View) error {
			if v.Session() != tc.j.session || v.Len(SideA) != tc.n {
				t.Fatal(v.Session(), v.Len(SideA))
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	if la.s == lb.s {
		t.Fatal("slots belong to one session")
	}
}

func TestConsumerIsRegisteredAndCharged(t *testing.T) {
	j := filled(t, 1)
	for _, spec := range []ConsumerSpec{{}, {Lines: -1, Width: 1}, {Lines: maxRenderLines + 1, Width: 1}, {Lines: 1, Width: maxRenderWidth + 1}, {Lines: 1, Width: 1, Serialize: -1}, {Lines: 1, Width: 1, Serialize: maxSerialize + 1}} {
		if _, err := j.Register(spec); !errors.Is(err, ErrRenderSize) {
			t.Fatal(spec, err)
		}
	}
	before := j.Usage()
	c, err := j.Register(ConsumerSpec{Lines: 48, Width: 160, Serialize: 4096})
	if err != nil {
		t.Fatal(err)
	}
	spec := ConsumerSpec{Lines: 48, Width: 160, Serialize: 4096}
	want := spec.charge()
	if u := j.Usage(); u.Classes[ClassConsumers] != want || u.Used != before.Used+want || len(c.Buffer()) != 48*160*renderUTF8*renderEscape+4096 || want < int64(len(c.Buffer())) {
		t.Fatal(u.Classes)
	}
	if _, ok := c.Take(); ok {
		t.Fatal("nothing posted")
	}
	c.Post(Message{Generation: 1, Cursor: 10})
	c.Post(Message{Generation: 2, Cursor: 20})
	if m, ok := c.Take(); !ok || m != (Message{Generation: 2, Cursor: 20}) {
		t.Fatal("one message in flight, the newest replaces the older", m)
	}
	if _, ok := c.Take(); ok {
		t.Fatal("taken")
	}
	l1, l2 := lease(t, c), lease(t, c)
	if err := c.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := c.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !l1.done.Load() || !l2.done.Load() || c.Buffer() != nil {
		t.Fatal("closing a consumer closes its leases and drops its buffer")
	}
	c.Post(Message{Generation: 3})
	if _, ok := c.Take(); ok {
		t.Fatal("a closed consumer takes no message")
	}
	if u := j.Usage(); u.Classes[ClassConsumers] != want+2*leaseCost {
		t.Fatal("a closed consumer and its leases stay charged while they are reachable", u.Classes)
	}
	c, l1, l2 = nil, nil, nil
	settles(t, "a dropped consumer is given back", func() int64 { return j.Usage().Classes[ClassConsumers] }, 0)
	if u := j.Usage(); u.Used != before.Used {
		t.Fatal(u)
	}
	other := consumer(t, j)
	if _, err := other.Open(); err != nil {
		t.Fatal("slots returned", err)
	}
}

func TestWaitingSessionHasNoReaders(t *testing.T) {
	l := testLedger(t, 8<<20)
	full := l.open()
	r, err := full.Reserve(Cost{ClassRecords: l.Usage().Limit - l.Usage().Used})
	if err != nil {
		t.Fatal(err)
	}
	r.Commit()
	if _, err := openJournal(fixedClock(), Options{}, l); !errors.Is(err, ErrLedgerFull) {
		t.Fatal("without room for its own handle a session does not exist", err)
	}
	if err := full.Release(Cost{ClassRecords: workCost}); err != nil {
		t.Fatal(err)
	}
	j, err := openJournal(fixedClock(), Options{}, l)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := j.Register(ConsumerSpec{Lines: 1, Width: 1}); !errors.Is(err, ErrLedgerFull) {
		t.Fatal(err)
	}
	c := &Consumer{j: j}
	if _, err := c.Open(); !errors.Is(err, ErrReaders) {
		t.Fatal(err)
	}
}

func TestConsumersAreBoundedAndDroppedByClose(t *testing.T) {
	j := newTestJournal(t, 0)
	spec := ConsumerSpec{Lines: 1, Width: 1}
	var all []*Consumer
	for range maxConsumers {
		c, err := j.Register(spec)
		if err != nil {
			t.Fatal(err)
		}
		all = append(all, c)
	}
	before := j.Usage().Classes[ClassConsumers]
	if _, err := j.Register(spec); !errors.Is(err, ErrConsumers) || j.Usage().Classes[ClassConsumers] != before {
		t.Fatal("a consumer past the limit is refused without charging", err)
	}
	if err := all[0].Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	again, err := j.Register(spec)
	if err != nil {
		t.Fatal("a closed consumer frees its place", err)
	}
	all[0] = again
	all[1].Post(Message{Generation: 1})
	if err := j.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	for i, c := range all {
		c.mu.Lock()
		kept := c.buf != nil
		c.mu.Unlock()
		if kept || c.Buffer() != nil {
			t.Fatalf("consumer %d keeps its render buffer after the journal closed", i)
		}
		if _, ok := c.Take(); ok {
			t.Fatalf("consumer %d keeps a message after the journal closed", i)
		}
		if _, err := c.Open(); !errors.Is(err, ErrConsumerClosed) {
			t.Fatalf("consumer %d opens after the journal closed: %v", i, err)
		}
		if err := c.Close(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	l := j.ledger
	if got := l.Usage().Used; got <= MeasureAllowance {
		t.Fatalf("reachable consumers stay charged after the journal close: %d", got)
	}
	settles(t, "every consumer is given back once the collector frees it", ledgerUsed(l), MeasureAllowance)
}
