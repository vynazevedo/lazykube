package timemachine

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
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
			seqs = append(seqs, r.Seq-l.j.seqBase)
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
	clock.set(start.Add(24*time.Hour + time.Minute))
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
	if u := j.Usage(); u.Used != used || j.count != 2 || u.Records != 0 || u.Objects != 0 {
		t.Fatal("the horizon hides records and their counts; it frees nothing in G1", u.Records, u.Objects)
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
		if r, ok := v.Row(SideA, 0); !ok || r.Seq != j.seqBase+2 {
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

func rowsOf(t *testing.T, l *ReadLease) []Row {
	t.Helper()
	var rows []Row
	err := l.Read(context.Background(), ReadRequest{A: Page{Limit: MaxPage}}, func(v View) error {
		for i := range v.Len(SideA) {
			r, _ := v.Row(SideA, i)
			rows = append(rows, r)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return rows
}

func noPastValue(t *testing.T, r Row) {
	t.Helper()
	if !r.PrevExpired || r.First || r.NFields != 0 || r.Fields != ([maxFields]FieldRow{}) || r.prevAt != 0 || r.diffed {
		t.Fatalf("a row whose predecessor passed the horizon carries nothing from it: %+v", r)
	}
	if got := r.Summary(); got != "anterior fora do horizonte de 24 h, sem valor anterior" || strings.Contains(got, "8") {
		t.Fatal(got)
	}
}

func TestDiffNeverReadsAPredecessorPastTheHorizon(t *testing.T) {
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	clock := &manualClock{now: start}
	j := horizonJournal(t, clock)
	mustUpsert(t, j, testPod("p", "uid-p", 8))
	clock.set(start.Add(23 * time.Hour))
	mustUpsert(t, j, testPod("p", "uid-p", 9))
	l := lease(t, consumer(t, j))
	if rows := rowsOf(t, l); len(rows) != 2 || rows[0].Summary() != "restarts 8 -> 9" {
		t.Fatal("inside the horizon the diff shows both values", rows)
	}
	clock.set(start.Add(25 * time.Hour))
	rows := rowsOf(t, l)
	if len(rows) != 1 || rows[0].Seq != j.seqBase+2 {
		t.Fatal(rows)
	}
	noPastValue(t, rows[0])
	clock.set(start.Add(time.Hour))
	if rows := rowsOf(t, l); len(rows) != 1 {
		t.Fatal(rows)
	} else {
		noPastValue(t, rows[0])
	}
}

func TestOpenViewDropsTheDiffWhenThePredecessorExpires(t *testing.T) {
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	clock := &manualClock{now: start}
	j := horizonJournal(t, clock)
	mustUpsert(t, j, testPod("p", "uid-p", 8))
	clock.set(start.Add(23 * time.Hour))
	mustUpsert(t, j, testPod("p", "uid-p", 9))
	l := lease(t, consumer(t, j))
	err := l.Read(context.Background(), ReadRequest{A: Page{Limit: 2}}, func(v View) error {
		if r, _ := v.Row(SideA, 0); r.Summary() != "restarts 8 -> 9" || r.prevAt != 0 || r.diffed {
			t.Fatal("the copy handed out never carries the predecessor time", r)
		}
		clock.set(start.Add(24*time.Hour + time.Minute))
		if v.Len(SideA) != 1 {
			t.Fatal(v.Len(SideA))
		}
		r, ok := v.Row(SideA, 0)
		if !ok {
			t.Fatal("the recent row stays")
		}
		noPastValue(t, r)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestAfterTheHorizonEveryObservationIsRecorded(t *testing.T) {
	for _, restarts := range []int32{8, 9} {
		start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
		clock := &manualClock{now: start}
		j := horizonJournal(t, clock)
		mustUpsert(t, j, testPod("p", "uid-p", 8))
		clock.set(start.Add(25 * time.Hour))
		mustUpsert(t, j, testPod("p", "uid-p", restarts))
		rows := rowsOf(t, lease(t, consumer(t, j)))
		if len(rows) != 1 || j.count != 2 || j.Usage().Records != 1 {
			t.Fatalf("restarts %d: an equal value would be skipped and its absence would reveal the expired one: %d rows", restarts, len(rows))
		}
		noPastValue(t, rows[0])
	}
}

func TestRecreationPastTheHorizonDoesNotRevealTheDelete(t *testing.T) {
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	clock := &manualClock{now: start}
	j := horizonJournal(t, clock)
	mustUpsert(t, j, testPod("p", "uid-p", 8))
	if err := j.Delete(testPod("p", "uid-p", 8)); err != nil {
		t.Fatal(err)
	}
	clock.set(start.Add(25 * time.Hour))
	mustUpsert(t, j, testPod("p", "uid-p", 8))
	rows := rowsOf(t, lease(t, consumer(t, j)))
	if len(rows) != 1 {
		t.Fatal(rows)
	}
	noPastValue(t, rows[0])
}

func TestTheSlotNeverHoldsAnExpiredPredecessorValue(t *testing.T) {
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	clock := &manualClock{now: start}
	j := horizonJournal(t, clock)
	mustUpsert(t, j, testPod("p", "uid-p", 8))
	clock.set(start.Add(23 * time.Hour))
	mustUpsert(t, j, testPod("p", "uid-p", 9))
	clock.set(start.Add(25 * time.Hour))
	l := lease(t, consumer(t, j))
	err := l.Read(context.Background(), ReadRequest{A: Page{Limit: 2}}, func(v View) error {
		s := l.s.Load()
		if n := recent(s, SideA, j.cutoff()); n != 1 {
			t.Fatal(n)
		}
		if r := s.rows[SideA][0]; !r.PrevExpired || r.NFields != 0 || r.Fields != ([maxFields]FieldRow{}) || r.diffed {
			t.Fatalf("the slot itself never receives a value past the horizon: %+v", r)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestPredecessorExactlyAtTheHorizonStillDiffs(t *testing.T) {
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	clock := &manualClock{now: start}
	j := horizonJournal(t, clock)
	mustUpsert(t, j, testPod("p", "uid-p", 8))
	clock.set(start.Add(time.Hour))
	mustUpsert(t, j, testPod("p", "uid-p", 9))
	l := lease(t, consumer(t, j))
	clock.set(start.Add(24 * time.Hour))
	if rows := rowsOf(t, l); len(rows) != 2 || rows[0].Summary() != "restarts 8 -> 9" {
		t.Fatal("a predecessor exactly 24 h old is inside the horizon", rows)
	}
	clock.set(start.Add(24*time.Hour + time.Nanosecond))
	if rows := rowsOf(t, l); len(rows) != 1 {
		t.Fatal(rows)
	} else {
		noPastValue(t, rows[0])
	}
	err := l.Read(context.Background(), ReadRequest{A: Page{Limit: 2}}, func(View) error {
		if r := l.s.Load().rows[SideA][0]; !r.PrevExpired || r.NFields != 0 || r.diffed {
			t.Fatalf("one nanosecond past the horizon the slot already holds no value: %+v", r)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestCountsShowOnlyWhatIsInsideTheHorizon(t *testing.T) {
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	clock := &manualClock{now: start}
	j := horizonJournal(t, clock)
	mustUpsert(t, j, testPod("a", "uid-a", 0), testPod("a", "uid-a", 1), testPod("b", "uid-b", 0))
	clock.set(start.Add(23 * time.Hour))
	mustUpsert(t, j, testPod("a", "uid-a", 2))
	if u := j.Usage(); u.Records != 4 || u.Objects != 2 {
		t.Fatal(u.Records, u.Objects)
	}
	clock.set(start.Add(24*time.Hour + time.Nanosecond))
	if u := j.Usage(); u.Records != 1 || u.Objects != 1 {
		t.Fatalf("only the record and the object seen in the last 24 h are counted: %d records, %d objects", u.Records, u.Objects)
	}
	clock.set(start.Add(time.Hour))
	if u := j.Usage(); u.Records != 1 || u.Objects != 1 {
		t.Fatal("a clock moved back does not bring the counts back", u.Records, u.Objects)
	}
	clock.set(start.Add(48 * time.Hour))
	if u := j.Usage(); u.Records != 0 || u.Objects != 0 {
		t.Fatal(u.Records, u.Objects)
	}
	mustUpsert(t, j, testPod("a", "uid-a", 3))
	if u := j.Usage(); u.Records != 1 || u.Objects != 1 {
		t.Fatal("a new record is counted at once", u.Records, u.Objects)
	}
}

func TestRefusalAndLossCountsExpireWithTheHorizon(t *testing.T) {
	start := time.Date(2026, 1, 1, 0, 30, 0, 0, time.UTC)
	clock := &manualClock{now: start}
	j := horizonJournal(t, clock)
	secret := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "s", UID: "u"}}
	if err := j.Upsert(secret); !errors.Is(err, ErrForbidden) {
		t.Fatal(err)
	}
	j.mu.Lock()
	j.paused = true
	j.mu.Unlock()
	_ = j.Upsert(testPod("a", "uid-a", 0))
	if u := j.Usage(); u.Forbidden != 1 || u.Dropped != 1 || u.DroppedBy[KindPod] != 1 {
		t.Fatalf("%+v", u)
	}
	hourStart := start.Truncate(time.Hour)
	clock.set(hourStart.Add(QueryHorizon))
	if u := j.Usage(); u.Forbidden != 1 || u.Dropped != 1 {
		t.Fatal("counted by the hour: the hour that began 24 h ago is still inside", u.Forbidden, u.Dropped)
	}
	clock.set(hourStart.Add(QueryHorizon + time.Nanosecond))
	if u := j.Usage(); u.Forbidden != 0 || u.Dropped != 0 || u.DroppedBy != ([kindSlots]uint64{}) {
		t.Fatalf("an hour that began more than 24 h ago is never counted, even if part of it is newer: %+v", u)
	}
	clock.set(start)
	if u := j.Usage(); u.Forbidden != 0 || u.Dropped != 0 {
		t.Fatal("a clock moved back does not bring the counts back")
	}
	if err := j.Upsert(secret); !errors.Is(err, ErrForbidden) {
		t.Fatal(err)
	}
	if u := j.Usage(); u.Forbidden != 1 {
		t.Fatal("an event under a clock moved back is counted in the newest hour seen, never in an expired one", u.Forbidden)
	}
}

func TestTalliesCoverTheHorizonWithoutWrapping(t *testing.T) {
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	clock := &manualClock{now: start}
	j := horizonJournal(t, clock)
	secret := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "s", UID: "u"}}
	for h := range 30 {
		clock.set(start.Add(time.Duration(h) * time.Hour))
		_ = j.Upsert(secret)
	}
	if u := j.Usage(); u.Forbidden != 25 {
		t.Fatalf("on the hour, the 25 hours that began at or after the cutoff are counted and no more: %d", u.Forbidden)
	}
	clock.set(start.Add(29*time.Hour + time.Minute))
	if u := j.Usage(); u.Forbidden != 24 {
		t.Fatalf("inside an hour, only the 24 hours that began after the cutoff: %d", u.Forbidden)
	}
}

func TestSequenceIsOpaque(t *testing.T) {
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	seen := map[uint64]bool{}
	for range 8 {
		clock := &manualClock{now: start}
		j := horizonJournal(t, clock)
		mustUpsert(t, j, testPod("a", "uid-a", 0), testPod("a", "uid-a", 1))
		rows := rowsOf(t, lease(t, consumer(t, j)))
		if len(rows) != 2 || rows[0].Seq != rows[1].Seq+1 || rows[1].Seq <= seqFloor || rows[1].Seq > seqFloor+seqSpread {
			t.Fatalf("rows keep their order but the first one is not numbered from 1: %d %d", rows[0].Seq, rows[1].Seq)
		}
		seen[rows[1].Seq] = true
		older, err := readRows(j, ReadRequest{A: Page{Before: rows[0].Seq - j.seqBase, Limit: 1}})
		if err != nil || len(older[0]) != 1 || older[0][0].Seq != rows[1].Seq-j.seqBase {
			t.Fatal("the opaque sequence still works as a cursor", older, err)
		}
		below, err := readRows(j, ReadRequest{A: Page{Before: 1, Limit: 1}})
		if err != nil || len(below[0]) != 0 {
			t.Fatal(below, err)
		}
	}
	if len(seen) < 8 {
		t.Fatal("each session draws its own origin", seen)
	}
}
