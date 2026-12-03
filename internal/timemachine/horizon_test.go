package timemachine

import (
	"context"
	"sync"
	"testing"
	"time"
)

type manualClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *manualClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *manualClock) set(t time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = t
}

func horizonJournal(t *testing.T, clock Clock) *Journal {
	t.Helper()
	l := testLedger(t, 8<<20)
	j, err := openJournal(clock, Options{}, l)
	if err != nil {
		t.Fatal(err)
	}
	return j
}

func visible(t *testing.T, l *ReadLease) []uint64 {
	t.Helper()
	var seqs []uint64
	err := l.Read(context.Background(), ReadRequest{A: Page{Limit: MaxPage}}, func(v View) error {
		for i := range v.Len(SideA) {
			r, _ := v.Row(SideA, i)
			seqs = append(seqs, r.Seq)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return seqs
}

func TestRecordsOlderThanTheHorizonAreNotRead(t *testing.T) {
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	clock := &manualClock{now: start}
	j := horizonJournal(t, clock)
	mustUpsert(t, j, testPod("p", "uid-a", 0))
	clock.set(start.Add(time.Hour))
	mustUpsert(t, j, testPod("p", "uid-b", 0))
	l := lease(t, consumer(t, j))
	if got := visible(t, l); len(got) != 2 {
		t.Fatal(got)
	}
	used := j.Usage().Used
	clock.set(start.Add(QueryHorizon + time.Minute))
	if got := visible(t, l); len(got) != 1 || got[0] != 2 {
		t.Fatalf("a record past 24 h is not read: %v", got)
	}
	clock.set(start.Add(QueryHorizon + time.Hour))
	if got := visible(t, l); len(got) != 1 {
		t.Fatalf("exactly 24 h old is still inside the horizon: %v", got)
	}
	clock.set(start.Add(QueryHorizon + time.Hour + 1))
	if got := visible(t, l); len(got) != 0 {
		t.Fatal(got)
	}
	clock.set(start.Add(time.Hour))
	if got := visible(t, l); len(got) != 0 {
		t.Fatalf("a clock moved back does not bring expired records back: %v", got)
	}
	if j.Usage().Used != used || j.Usage().Records != 2 {
		t.Fatal("the horizon hides records; it frees nothing in G1")
	}
}

func TestRecordWrittenWhileTheClockWasBehindHidesWhatCameBefore(t *testing.T) {
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	clock := &manualClock{now: start.Add(10 * time.Hour)}
	j := horizonJournal(t, clock)
	mustUpsert(t, j, testPod("p", "uid-a", 0))
	clock.set(start)
	mustUpsert(t, j, testPod("p", "uid-b", 0))
	clock.set(start.Add(QueryHorizon + time.Minute))
	if got := visible(t, horizonLease(t, j)); len(got) != 0 {
		t.Fatalf("reading stops at the first expired record, never skipping over it: %v", got)
	}
}

func horizonLease(t *testing.T, j *Journal) *ReadLease {
	t.Helper()
	return lease(t, consumer(t, j))
}

func TestStuckReaderLosesRowsAsTheyPassTheHorizon(t *testing.T) {
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	clock := &manualClock{now: start}
	j := horizonJournal(t, clock)
	mustUpsert(t, j, testPod("p", "uid-a", 0))
	clock.set(start.Add(2 * time.Hour))
	mustUpsert(t, j, testPod("p", "uid-b", 0))
	l := lease(t, consumer(t, j))
	err := l.Read(context.Background(), ReadRequest{A: Page{Limit: 2}}, func(v View) error {
		if v.Len(SideA) != 2 {
			t.Fatal(v.Len(SideA))
		}
		clock.set(start.Add(QueryHorizon + time.Hour))
		if v.Len(SideA) != 1 {
			t.Fatal("a row that passes the horizon during the read disappears from the open view", v.Len(SideA))
		}
		if _, ok := v.Row(SideA, 1); ok {
			t.Fatal("expired row")
		}
		if r, ok := v.Row(SideA, 0); !ok || r.Seq != 2 {
			t.Fatal(r.Seq)
		}
		clock.set(start.Add(QueryHorizon + 3*time.Hour))
		if v.Len(SideA) != 0 {
			t.Fatal(v.Len(SideA))
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
