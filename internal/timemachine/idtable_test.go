package timemachine

import (
	"errors"
	"fmt"
	"math"
	"runtime"
	"testing"
	"time"
)

type tableFixture struct {
	t    *idTable
	uids []string
	l    *Ledger
	a    *Account
}

func newTableFixture(t *testing.T, limit int64, hash func(string) uint64) *tableFixture {
	t.Helper()
	f := &tableFixture{l: testLedger(t, limit)}
	f.a = f.l.open()
	f.t = &idTable{hash: hash, match: func(ref int32, uid string) bool { return f.uids[ref] == uid }}
	return f
}

func (f *tableFixture) add(uid string) error {
	ref := int32(len(f.uids))
	f.uids = append(f.uids, uid)
	if err := f.t.admit(f.a, uid, ref); err != nil {
		f.uids = f.uids[:ref]
		return err
	}
	return nil
}

func keyed(s string) uint64 { return siphash(sipKey{1, 2}, s) }

func identityHeld(f *tableFixture) int64 {
	return heldIdentity(f.a)
}

func heldIdentity(a *Account) int64 {
	used, _, _ := a.snapshot()
	return used[ClassIdentity]
}

func identitySettles(t *testing.T, a *Account, want int64) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for heldIdentity(a) != want {
		if time.Now().After(deadline) {
			t.Fatalf("an old step is given back only after the collector frees it: held %d, want %d", heldIdentity(a), want)
		}
		runtime.GC()
		time.Sleep(time.Millisecond)
	}
}

func TestTableGrowsInStepsChargedWhole(t *testing.T) {
	f := newTableFixture(t, 8<<20, keyed)
	if f.t.capacity() != 0 || identityHeld(f) != 0 {
		t.Fatal("nothing before the first object")
	}
	steps := map[int]bool{}
	for i := range 2000 {
		if err := f.add(fmt.Sprintf("uid-%d", i)); err != nil {
			t.Fatal(i, err)
		}
		want, _ := stepCost(f.t.capacity())
		if held := identityHeld(f); held < want || held >= 2*want {
			t.Fatalf("held %d for a step of %d plus old steps not yet collected", held, want)
		}
		steps[f.t.capacity()] = true
	}
	if !steps[firstStep] || !steps[firstStep*2] || f.t.capacity() != 4096 {
		t.Fatal(steps, f.t.capacity())
	}
	identitySettles(t, f.a, mustStep(t, 4096))
	for i := range 2000 {
		ref, ok := f.t.lookup(fmt.Sprintf("uid-%d", i))
		if !ok || ref != int32(i) {
			t.Fatal(i, ref, ok)
		}
	}
	if _, ok := f.t.lookup("missing"); ok {
		t.Fatal("found a missing uid")
	}
	if u := f.l.Usage(); u.Peak < MeasureAllowance+mustStep(t, 2048)+mustStep(t, 4096) {
		t.Fatal("the old and the new step coexist during the rehash and both are charged", u)
	}
}

func mustStep(t *testing.T, n int) int64 {
	t.Helper()
	c, ok := stepCost(n)
	if !ok {
		t.Fatal(n)
	}
	return c
}

func TestFailedStepReservationDoesNotGrow(t *testing.T) {
	limit := MeasureAllowance + mustStep(t, firstStep) + mustStep(t, firstStep*2) - 1
	f := newTableFixture(t, limit+MeasureAllowance, keyed)
	r, err := f.a.Reserve(Cost{ClassRecords: MeasureAllowance})
	if err != nil {
		t.Fatal(err)
	}
	r.Commit()
	var failed error
	n := 0
	for ; n < 1000; n++ {
		if failed = f.add(fmt.Sprintf("uid-%d", n)); failed != nil {
			break
		}
	}
	if !errors.Is(failed, ErrLedgerFull) || f.t.capacity() != firstStep || n != firstStep/2 {
		t.Fatalf("stopped at %d with %v, capacity %d", n, failed, f.t.capacity())
	}
	if identityHeld(f) != mustStep(t, firstStep) {
		t.Fatal("a refused step leaves the ledger as it was", identityHeld(f))
	}
	for i := range n {
		if _, ok := f.t.lookup(fmt.Sprintf("uid-%d", i)); !ok {
			t.Fatal("a refused step loses nothing", i)
		}
	}
}

func TestCollidingUIDsForceTheNextStepThenStop(t *testing.T) {
	f := newTableFixture(t, 64<<20, func(string) uint64 { return 7 })
	for i := range probeLimit {
		if err := f.add(fmt.Sprintf("uid-%d", i)); err != nil {
			t.Fatal(i, err)
		}
	}
	if f.t.collisions != 0 || f.t.capacity() != firstStep {
		t.Fatal(f.t.collisions, f.t.capacity())
	}
	err := f.add("one-more")
	if !errors.Is(err, errTableFull) {
		t.Fatal("a probe beyond the limit grows until the last step and then refuses", err)
	}
	if f.t.collisions == 0 || f.t.capacity() != lastStep {
		t.Fatal(f.t.collisions, f.t.capacity())
	}
	identitySettles(t, f.a, mustStep(t, lastStep))
	for i := range probeLimit {
		if ref, ok := f.t.lookup(fmt.Sprintf("uid-%d", i)); !ok || ref != int32(i) {
			t.Fatal(i)
		}
	}
}

func TestTombstonesKeepProbingAndTriggerARehash(t *testing.T) {
	f := newTableFixture(t, 8<<20, func(s string) uint64 { return uint64(len(s)) })
	for _, uid := range []string{"a1", "b2", "c3"} {
		if err := f.add(uid); err != nil {
			t.Fatal(err)
		}
	}
	if !f.t.remove("b2") || f.t.remove("b2") || f.t.remove("zz") || f.t.remove("x") {
		t.Fatal("remove")
	}
	if _, ok := f.t.lookup("c3"); !ok {
		t.Fatal("a tombstone does not cut the probe chain")
	}
	if _, ok := f.t.lookup("b2"); ok {
		t.Fatal("removed")
	}
	if f.t.live != 2 || f.t.dead != 1 {
		t.Fatal(f.t.live, f.t.dead)
	}
	if err := f.add("d4"); err != nil || f.t.dead != 0 {
		t.Fatal("an insert reuses the tombstone", err, f.t.dead)
	}
	g := newTableFixture(t, 8<<20, keyed)
	for i := range 100 {
		if err := g.add(fmt.Sprintf("u%d", i)); err != nil {
			t.Fatal(err)
		}
	}
	for i := range 90 {
		g.t.remove(fmt.Sprintf("u%d", i))
	}
	if err := g.t.grow(g.a, false); err != nil {
		t.Fatal(err)
	}
	if g.t.capacity() != firstStep || g.t.dead != 0 || g.t.live != 10 {
		t.Fatal("mostly tombstones rehash at the same step", g.t.capacity(), g.t.dead, g.t.live)
	}
	identitySettles(t, g.a, mustStep(t, firstStep))
	for i := 90; i < 100; i++ {
		if ref, ok := g.t.lookup(fmt.Sprintf("u%d", i)); !ok || ref != int32(i) {
			t.Fatal(i)
		}
	}
	if err := g.t.grow(g.a, true); err != nil || g.t.capacity() != firstStep*2 {
		t.Fatal("a probe beyond the limit always takes the next step", g.t.capacity())
	}
	for i := 90; i < 300; i++ {
		if err := g.add(fmt.Sprintf("v%d", i)); err != nil {
			t.Fatal(err)
		}
	}
	for i := range 250 {
		g.t.remove(fmt.Sprintf("v%d", i))
	}
	for i := 0; g.t.dead > 0; i++ {
		if err := g.add(fmt.Sprintf("w%d", i)); err != nil {
			t.Fatal(err)
		}
		if i > 1000 {
			t.Fatal("tombstones are counted in the rehash trigger", g.t.dead)
		}
	}
	empty := &idTable{hash: keyed}
	if _, ok := empty.lookup("a"); ok || empty.remove("a") {
		t.Fatal("empty table")
	}
}

func TestStepCostIsChecked(t *testing.T) {
	for _, n := range []int{0, -1, lastStep + 1, math.MaxInt} {
		if _, ok := stepCost(n); ok {
			t.Fatal(n)
		}
	}
	if c, ok := stepCost(lastStep); !ok || c != int64(lastStep)*entryCost+cleanupCost {
		t.Fatal(c)
	}
	full := &idTable{hash: keyed, entries: make([]tableEntry, lastStep)}
	if _, ok := full.next(false); ok {
		t.Fatal("no step after the last")
	}
}

func TestTombstonesCountTowardsTheRehashTrigger(t *testing.T) {
	tab := &idTable{hash: keyed, entries: make([]tableEntry, firstStep), live: 10, dead: firstStep/2 - 10}
	if !tab.crowded() {
		t.Fatal("a table full of tombstones probes as if it were full")
	}
	tab.dead--
	if tab.crowded() {
		t.Fatal("at most half")
	}
}

func TestProbeLimitFitsTheClusterOfAHalfFullTable(t *testing.T) {
	f := newTableFixture(t, 1<<30, func(string) uint64 { return 7 })
	for i := range 60 {
		if err := f.add(fmt.Sprintf("same-%d", i)); err != nil {
			t.Fatal(i, err)
		}
	}
	if f.t.capacity() != firstStep {
		t.Fatalf("a cluster within the probe limit stays at the first step: %d", f.t.capacity())
	}
}

func TestHostileClusterBoundsEveryProbe(t *testing.T) {
	matches := 0
	tab := &idTable{
		hash:  func(string) uint64 { return 3 },
		match: func(int32, string) bool { matches++; return false },
	}
	tab.entries = make([]tableEntry, firstStep)
	for i := range tab.entries {
		tab.entries[i] = tableEntry{hash: 3, ref: int32(i), state: entryLive}
	}
	tab.live = firstStep
	if _, ok := tab.lookup("absent"); ok || matches != probeLimit {
		t.Fatalf("a lookup in a table that is one cluster stops at the probe limit: %d matches", matches)
	}
	matches = 0
	if tab.remove("absent") || matches != probeLimit {
		t.Fatalf("a remove stops at the probe limit: %d matches", matches)
	}
}

func TestRehashThatCannotPlaceAClusterKeepsTheOldTable(t *testing.T) {
	f := newTableFixture(t, 64<<20, func(string) uint64 { return 5 })
	if err := f.t.grow(f.a, false); err != nil {
		t.Fatal(err)
	}
	old := f.t.entries
	cluster := probeLimit + 8
	mask := uint64(len(old) - 1)
	for i := range cluster {
		f.uids = append(f.uids, fmt.Sprintf("hostile-%d", i))
		old[(5+uint64(i))&mask] = tableEntry{hash: 5, ref: int32(i), state: entryLive}
	}
	f.t.live = cluster
	before := f.t.collisions
	if err := f.t.grow(f.a, true); !errors.Is(err, errTableFull) {
		t.Fatalf("a cluster longer than the probe limit fits no step: %v", err)
	}
	if &f.t.entries[0] != &old[0] || f.t.live != cluster || f.t.collisions <= before {
		t.Fatal("the failed rehash keeps the old table and counts the collision")
	}
	for i := range cluster {
		if ref, ok := f.t.lookup(f.uids[i]); i < probeLimit && (!ok || ref != int32(i)) {
			t.Fatalf("entry %d is still found in the old table", i)
		}
	}
	settles(t, "the steps the failed rehash tried are given back once collected", func() int64 { return identityHeld(f) }, mustStep(t, firstStep))
	runtime.KeepAlive(old)
}

func TestRehashBeyondTheBudgetFailsClosed(t *testing.T) {
	f := newTableFixture(t, MinBudget(), keyed)
	for i := 0; ; i++ {
		err := f.add(fmt.Sprintf("uid-%d", i))
		if err == nil {
			continue
		}
		if !errors.Is(err, ErrLedgerFull) {
			t.Fatal(err)
		}
		break
	}
	live, entries := f.t.live, f.t.entries
	for i := range live {
		if _, ok := f.t.lookup(f.uids[i]); !ok {
			t.Fatalf("entry %d survives a refused step", i)
		}
	}
	if &f.t.entries[0] != &entries[0] {
		t.Fatal("a refused step leaves the table as it was")
	}
}

func TestFailedRehashTriesTheNextStep(t *testing.T) {
	f := newTableFixture(t, 64<<20, keyed)
	if err := f.t.grow(f.a, false); err != nil {
		t.Fatal(err)
	}
	cluster := probeLimit + 6
	f.t.hash = func(uid string) uint64 {
		var i uint64
		_, _ = fmt.Sscanf(uid, "spread-%d", &i)
		return i * 512
	}
	for i := range cluster {
		f.uids = append(f.uids, fmt.Sprintf("spread-%d", i))
		f.t.entries[i] = tableEntry{hash: uint64(i) * 512, ref: int32(i), state: entryLive}
	}
	f.t.live = cluster
	if err := f.t.grow(f.a, true); err != nil {
		t.Fatal("a cluster that fits a later step lands there", err)
	}
	if f.t.capacity() != 1024 || f.t.live != cluster {
		t.Fatalf("512 keeps one home for all, 1024 splits them in two: %d", f.t.capacity())
	}
	for i := range cluster {
		if ref, ok := f.t.lookup(f.uids[i]); !ok || ref != int32(i) {
			t.Fatal(i)
		}
	}
}
