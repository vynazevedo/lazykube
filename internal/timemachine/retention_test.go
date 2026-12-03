package timemachine

import (
	"context"
	"errors"
	"runtime"
	"testing"
)

func TestRetainedBufferStaysChargedUntilCollected(t *testing.T) {
	l := testLedger(t, 8<<20)
	j, err := openJournal(fixedClock(), Options{}, l)
	if err != nil {
		t.Fatal(err)
	}
	spec := ConsumerSpec{Lines: 128, Width: 1024}
	c, err := j.Register(spec)
	if err != nil {
		t.Fatal(err)
	}
	buf := c.Buffer()
	before := l.Usage().Used
	if err := c.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	c = nil
	settles(t, "only the consumer handle is given back while its buffer is reachable", ledgerUsed(l), before-handleCost)
	buf[0] = 42
	runtime.KeepAlive(buf)
	settles(t, "the buffer is given back once the collector frees it", ledgerUsed(l), before-spec.charge())
	if err := j.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestRegisterCloseCyclesCannotKeepBuffersOffTheLedger(t *testing.T) {
	l := testLedger(t, 8<<20)
	j, err := openJournal(fixedClock(), Options{}, l)
	if err != nil {
		t.Fatal(err)
	}
	spec := ConsumerSpec{Lines: 128, Width: 1024}
	var kept [][]byte
	for range 16 {
		c, err := j.Register(spec)
		if errors.Is(err, ErrLedgerFull) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		b := c.Buffer()
		b[0] = 1
		kept = append(kept, b)
		if err := c.Close(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	retained := int64(len(kept)) * int64(len(kept[0]))
	if len(kept) == 16 || l.Usage().Used < MeasureAllowance+retained || l.Usage().Used > l.Usage().Limit {
		t.Fatalf("%d retained buffers of %d bytes, ledger %+v", len(kept), len(kept[0]), l.Usage())
	}
	runtime.KeepAlive(kept)
	runtime.GC()
	settles(t, "dropped buffers free room for a new consumer", func() int64 {
		c, err := j.Register(spec)
		if err != nil {
			return 1
		}
		_ = c.Close(context.Background())
		return 0
	}, 0)
	if err := j.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestRetainedViewsAndLeasesDoNotHoldTheHistory(t *testing.T) {
	l := testLedger(t, 8<<20)
	j, err := openJournal(fixedClock(), Options{}, l)
	if err != nil {
		t.Fatal(err)
	}
	mustUpsert(t, j, testPod("p", "uid-p", 0), testPod("p", "uid-p", 3))
	c, err := j.Register(ConsumerSpec{Lines: 1, Width: 1})
	if err != nil {
		t.Fatal(err)
	}
	lease, err := c.Open()
	if err != nil {
		t.Fatal(err)
	}
	before := l.Usage().Used
	views := make([]View, 0, 2000)
	keep := func(v View) error {
		if r, ok := v.Row(SideA, 0); !ok || r.NFields == 0 {
			return errors.New("the newest row carries a diff")
		}
		views = append(views, v)
		return nil
	}
	read := func() {
		if err := lease.Read(context.Background(), ReadRequest{A: Page{Limit: 2}, B: Page{Limit: 2}}, keep); err != nil {
			t.Fatal(err)
		}
	}
	if n := testing.AllocsPerRun(100, read); n != 0 {
		t.Fatalf("a read allocates nothing a callback could keep: %v", n)
	}
	for len(views) < cap(views) {
		read()
	}
	if l.Usage().Used != before || views[0].Valid() {
		t.Fatal("retained views are values: they add nothing and read nothing", l.Usage(), before)
	}
	if err := j.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	settles(t, "the history is given back while views, the lease and the consumer are still reachable", historyHeld(j.account), 0)
	if r, ok := views[len(views)-1].Row(SideA, 0); ok || r.Seq != 0 || views[0].Len(SideA) != 0 {
		t.Fatal("a kept view of a closed session reads nothing")
	}
	runtime.KeepAlive(views)
	runtime.KeepAlive(lease)
	runtime.KeepAlive(c)
}

func TestAbandonedJournalIsGivenBackWhenCollected(t *testing.T) {
	l := testLedger(t, 8<<20)
	j, err := openJournal(fixedClock(), Options{}, l)
	if err != nil {
		t.Fatal(err)
	}
	for i := range 300 {
		mustUpsert(t, j, testPod("p", string(rune('a'+i%26))+"-"+string(rune('a'+i/26)), 0))
	}
	if _, err := j.Register(ConsumerSpec{Lines: 4, Width: 4}); err != nil {
		t.Fatal(err)
	}
	if l.Usage().Used <= MeasureAllowance+workCost {
		t.Fatal("charged")
	}
	j = nil
	settles(t, "a session dropped without Close returns everything once collected", ledgerUsed(l), MeasureAllowance)
}

func TestReachableBlocksStayChargedAfterClose(t *testing.T) {
	l := testLedger(t, 8<<20)
	j, err := openJournal(fixedClock(), Options{}, l)
	if err != nil {
		t.Fatal(err)
	}
	mustUpsert(t, j, testPod("p", "uid-p", 0))
	records, objects := j.chunks[0], j.objects[0]
	if err := j.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	used, _, _ := j.account.snapshot()
	if used[ClassRecords] != recordCharge || used[ClassObjects] != objectCharge {
		t.Fatalf("blocks still reachable stay charged after the close: %v", used)
	}
	runtime.KeepAlive(records)
	runtime.KeepAlive(objects)
	settles(t, "the blocks are given back once collected", historyHeld(j.account), 0)
}

func TestReleaseNeverGivesBackHeldBytes(t *testing.T) {
	a := testLedger(t, 8<<20).open()
	r, err := a.Reserve(Cost{ClassRecords: 4096})
	if err != nil {
		t.Fatal(err)
	}
	r.Commit()
	p := new([4096]byte)
	if err := hold(a, p, ClassRecords, 4096); err != nil {
		t.Fatal(err)
	}
	if err := a.Release(Cost{ClassRecords: 1}); !errors.Is(err, ErrCost) {
		t.Fatal("bytes held by the collector are released only by the collector", err)
	}
	if err := hold(a, p, ClassMeasure, 1); !errors.Is(err, ErrCost) {
		t.Fatal(err)
	}
	runtime.KeepAlive(p)
}

func TestBufferNeverFallsInTheTinyAllocator(t *testing.T) {
	j := newTestJournal(t, 0)
	c, err := j.Register(ConsumerSpec{Lines: 1, Width: 1})
	if err != nil {
		t.Fatal(err)
	}
	if b := c.Buffer(); len(b) != renderUTF8*renderEscape || cap(b) < 16 {
		t.Fatalf("a buffer below 16 bytes would share a tiny block and its cleanup would have no deadline: len %d cap %d", len(b), cap(b))
	}
}
