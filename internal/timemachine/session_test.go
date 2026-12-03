package timemachine

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"errors"
	"fmt"
	"math"
	"runtime"
	"strings"
	"testing"
	"time"
	"unsafe"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/cache"
)

func worstPod(i int) *corev1.Pod {
	pod := manyContainers(maxImages, func(k int) string { return fmt.Sprintf("%s-%04d-%02d", strings.Repeat("i", maxImageBytes-8), i, k) })
	pod.Namespace = strings.Repeat("n", 63)
	pod.Name = fmt.Sprintf("%s-%08d", strings.Repeat("p", 244), i)
	pod.UID = types.UID(fmt.Sprintf("%s-%08d", strings.Repeat("u", 119), i))
	for range maxConditions {
		pod.Status.Conditions = append(pod.Status.Conditions, corev1.PodCondition{Type: "Other", Status: corev1.ConditionTrue})
	}
	return pod
}

func TestWorstCaseProjectionAllocatesNothing(t *testing.T) {
	var p projector
	p.ready()
	pod := worstPod(1)
	node := &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "n", UID: "u"}, Status: corev1.NodeStatus{
		Capacity: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("8"), corev1.ResourceMemory: resource.MustParse("32Gi")}}}
	for name, obj := range map[string]any{"pod": pod, "node": node} {
		if n := testing.AllocsPerRun(50, func() { _, _ = p.project(obj) }); n != 0 {
			t.Fatalf("%s: the worker projection allocates %v times; its work budget would not cover it", name, n)
		}
	}
	if got, _ := p.project(pod); got.omitted&OmitCutImages != 0 || got.facts.Image == ([8]byte{}) {
		t.Fatal("the worst case is inside the limits and hashed", got.omitted)
	}
	for _, e := range p.scan.entries {
		if e.name != "" || e.image != "" {
			t.Fatal("the worker keeps no reference to the source after a projection")
		}
	}
}

func TestMacStateFitsItsWorkBudget(t *testing.T) {
	var before, after runtime.MemStats
	const n = 64
	held := make([]any, n)
	runtime.GC()
	runtime.ReadMemStats(&before)
	for i := range held {
		held[i] = hmac.New(sha256.New, make([]byte, 32))
	}
	runtime.ReadMemStats(&after)
	runtime.KeepAlive(held)
	if per := (after.TotalAlloc - before.TotalAlloc) / n; per > macCost {
		t.Fatalf("the HMAC state takes %d bytes, the work budget charges %d", per, macCost)
	}
	j := newTestJournal(t, 0)
	if u := j.Usage(); u.Classes[ClassWork] != workCost || u.Classes[ClassLoss] != lossCost {
		t.Fatal(u.Classes)
	}
}

func TestLossCountersSaturate(t *testing.T) {
	j := newTestJournal(t, MinBudget())
	j.mu.Lock()
	j.paused = true
	t0 := j.tally()
	t0.dropped[KindPod] = math.MaxUint64 - 1
	t0.dropped[KindNode] = 5
	t0.refused[0] = math.MaxUint64
	j.mu.Unlock()
	for range 3 {
		_ = j.Upsert(testPod("a", "uid-a", 0))
	}
	_ = j.Upsert(&corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "s", UID: "u"}})
	u := j.Usage()
	if u.DroppedBy[KindPod] != math.MaxUint64 || u.Dropped != math.MaxUint64 || u.Forbidden != math.MaxUint64 {
		t.Fatalf("%+v", u)
	}
	if saturate(math.MaxUint64) != math.MaxUint64 || saturate(1) != 2 {
		t.Fatal("saturate")
	}
	j.drop(Kind(200))
	if j.tally().dropped[KindUnknown] != 1 {
		t.Fatal("an unknown kind is counted as other, never by its value")
	}
}

func TestCollidingIdentitiesPauseWithoutLosingHistory(t *testing.T) {
	for _, tc := range []struct {
		budget int64
		reason PauseReason
	}{
		{64 << 20, PauseIdentity},
		{MinBudget() + 4*objectChunkCost, PauseBudget},
	} {
		j := newTestJournal(t, tc.budget)
		j.ids.hash = func(string) uint64 { return 3 }
		var err error
		n := 0
		for ; n < 1000; n++ {
			if err = j.Upsert(testPod("p", fmt.Sprintf("uid-%d", n), 0)); err != nil {
				break
			}
		}
		u := j.Usage()
		if !errors.Is(err, ErrPaused) || u.Reason != tc.reason || u.Objects != n || u.Used > u.Budget {
			t.Fatalf("%d objects, %v: %+v", n, err, u)
		}
		if tc.reason == PauseIdentity {
			if n != probeLimit || j.ids.capacity() != lastStep {
				t.Fatal(n, j.ids.capacity())
			}
			identitySettles(t, j.account, int64(lastStep)*entryCost+cleanupCost)
		}
		for i := range n {
			if _, ok := j.ids.lookup(fmt.Sprintf("uid-%d", i)); !ok {
				t.Fatal("a refused identity loses nothing already recorded", i)
			}
		}
		if records := allRecords(j); len(records) != n+1 || records[n].Op != OpPause {
			t.Fatal(len(records))
		}
	}
}

func TestCloseGivesBackTheWholeSession(t *testing.T) {
	l := testLedger(t, 8<<20)
	j, err := openJournal(fixedClock(), Options{}, l)
	if err != nil {
		t.Fatal(err)
	}
	for i := range 300 {
		mustUpsert(t, j, testPod("p", fmt.Sprintf("uid-%d", i), 0))
	}
	if l.Usage().Used <= MeasureAllowance {
		t.Fatal("charged")
	}
	other, err := openJournal(fixedClock(), Options{}, l)
	if err != nil {
		t.Fatal(err)
	}
	r, err := other.account.Reserve(Cost{ClassRecords: l.Usage().Limit - l.Usage().Used - workCost})
	if err != nil {
		t.Fatal(err)
	}
	r.Commit()
	waiting, err := openJournal(fixedClock(), Options{}, l)
	if err != nil {
		t.Fatal(err)
	}
	if u := waiting.Usage(); !u.Paused || u.Reason != PauseWaiting || u.Used != workCost || u.Classes[ClassWork] != workCost {
		t.Fatalf("a session without room for its fixed reservations starts paused: %+v", u)
	}
	if err := waiting.Upsert(testPod("p", "uid-w", 0)); !errors.Is(err, ErrPaused) {
		t.Fatal(err)
	}
	held := l.Usage().Used
	if err := j.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := j.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	u := j.Usage()
	if u.Used != workCost || u.Records != 0 || u.Objects != 0 || u.Reason != PauseClosed || l.Usage().Used >= held || l.Usage().Closing {
		t.Fatalf("%+v %+v", u, l.Usage())
	}
	if err := j.Upsert(testPod("p", "uid-0", 1)); !errors.Is(err, ErrClosed) {
		t.Fatal(err)
	}
	if err := j.Delete(testPod("p", "uid-0", 1)); !errors.Is(err, ErrClosed) {
		t.Fatal(err)
	}
	if err := other.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := waiting.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	if rest := l.Usage().Used - MeasureAllowance; rest%workCost != 0 || rest > 3*workCost {
		t.Fatal("closed sessions keep only their handles charged until collected", rest)
	}
	j, other, waiting = nil, nil, nil
	settles(t, "dropped sessions are given back", ledgerUsed(l), MeasureAllowance)
}

func TestCloseWaitsForAnotherSessionClosing(t *testing.T) {
	l := testLedger(t, 8<<20)
	j, err := openJournal(fixedClock(), Options{}, l)
	if err != nil {
		t.Fatal(err)
	}
	if err := l.beginClose(context.Background()); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if err := j.Close(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal("a second session waits for the one already closing", err)
	}
	if j.Usage().Reason == PauseClosed {
		t.Fatal("a close that never started changes nothing")
	}
	l.endClose()
	if err := j.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestPauseReasons(t *testing.T) {
	for r := PauseNone; r <= PauseClosed+1; r++ {
		_ = r.String()
	}
	if PauseWaiting.String() != "aguardando liberar o historico anterior" || PauseReason(99).String() != PauseClosed.String() {
		t.Fatal(PauseWaiting.String())
	}
}

const allocNoise = 16

func allocated(n int, alloc func() any) int64 {
	least := int64(math.MaxInt64)
	for range 3 {
		held := make([]any, n)
		var a, b runtime.MemStats
		runtime.GC()
		runtime.ReadMemStats(&a)
		for i := range held {
			held[i] = alloc()
		}
		runtime.ReadMemStats(&b)
		runtime.KeepAlive(held)
		least = min(least, int64(b.HeapAlloc-a.HeapAlloc)/int64(n))
	}
	return least
}

func TestChunksAreChargedWhatTheAllocatorGives(t *testing.T) {
	if raceBuild {
		t.Skip("the race detector changes allocation sizes")
	}
	for name, tc := range map[string]struct {
		cost  int64
		alloc func() any
	}{
		"records":  {recordChunkCost, func() any { return new([chunkRecords]Record) }},
		"objects":  {objectChunkCost, func() any { return new([chunkObjects]object) }},
		"step":     {mustStepCost(firstStep*4) - cleanupCost, func() any { return &make([]tableEntry, firstStep*4)[0] }},
		"slot":     {allocCost(int64(unsafe.Sizeof(slot{}))), func() any { return &slot{} }},
		"consumer": {allocCost(4096), func() any { return &make([]byte, 4096)[0] }},
	} {
		if got := allocated(64, tc.alloc); got > tc.cost+allocNoise || (name != "slot" && name != "consumer" && got < tc.cost-allocNoise) {
			t.Errorf("%s: the allocator gives %d bytes, the ledger charges %d", name, got, tc.cost)
		}
	}
	targets := make([]*[64]byte, 256)
	for i := range targets {
		targets[i] = new([64]byte)
	}
	a := testLedger(t, 8<<20).open()
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	for _, p := range targets {
		runtime.AddCleanup(p, releaseHeld, held{a, 1, ClassRecords})
	}
	runtime.ReadMemStats(&after)
	if got := int64(after.HeapAlloc-before.HeapAlloc) / int64(len(targets)); got > cleanupCost {
		t.Errorf("each cleanup allocates %d bytes on the heap, the ledger charges %d", got, cleanupCost)
	}
	runtime.KeepAlive(targets)
	for _, n := range []int64{1, 8, 9, 4000, 32768, 32769, 40000} {
		if c := allocCost(n); c < n || (n > smallAlloc && c%allocPage != 0) {
			t.Fatal(n, c)
		}
	}
	if allocCost(0) != 0 || allocCost(-5) != 0 {
		t.Fatal("no cost")
	}
}

func mustStepCost(n int) int64 {
	c, _ := stepCost(n)
	return c
}

func TestBlockIndexesNeverGrowUncharged(t *testing.T) {
	j := newTestJournal(t, 0)
	mustUpsert(t, j, testPod("p", "uid-0", 0))
	j.mu.Lock()
	j.objects = j.objects[:len(j.objects):len(j.objects)]
	j.mu.Unlock()
	for i := 1; i < chunkObjects; i++ {
		mustUpsert(t, j, testPod("p", fmt.Sprintf("uid-%d", i), 0))
	}
	if err := j.Upsert(testPod("p", "uid-new", 0)); !errors.Is(err, ErrPaused) || cap(j.objects) != 1 {
		t.Fatal("a full object index pauses instead of growing", err, cap(j.objects))
	}
	g := newTestJournal(t, 0)
	mustUpsert(t, g, testPod("p", "uid-0", 0))
	g.mu.Lock()
	g.chunks = g.chunks[:len(g.chunks):len(g.chunks)]
	g.mu.Unlock()
	for i := 1; i < chunkRecords; i++ {
		mustUpsert(t, g, testPod("p", "uid-0", int32(i)))
	}
	if err := g.Upsert(testPod("p", "uid-0", 9999)); !errors.Is(err, ErrPaused) || cap(g.chunks) != 1 {
		t.Fatal("a full record index pauses instead of growing", err, cap(g.chunks))
	}
	if err := g.Delete(testPod("p", "uid-0", 9999)); !errors.Is(err, ErrPaused) {
		t.Fatal(err)
	}
	h := newTestJournal(t, 0)
	mustUpsert(t, h, testPod("p", "uid-0", 0))
	h.mu.Lock()
	h.chunks = h.chunks[:len(h.chunks):len(h.chunks)]
	h.mu.Unlock()
	for range chunkRecords - 1 {
		if err := h.Delete(cache.DeletedFinalStateUnknown{}); err != nil {
			t.Fatal(err)
		}
	}
	if err := h.Delete(cache.DeletedFinalStateUnknown{}); !errors.Is(err, ErrPaused) || cap(h.chunks) != 1 {
		t.Fatal("a gap past a full record index pauses", err)
	}
}

func TestEveryJournalSharesTheProcessLedger(t *testing.T) {
	l, err := processLedger()
	if err != nil {
		t.Fatal(err)
	}
	before := l.Usage()
	if before.Limit != DefaultBudget {
		t.Fatalf("the process ceiling is %d", before.Limit)
	}
	first, err := NewJournal(fixedClock(), Options{})
	if err != nil {
		t.Fatal(err)
	}
	second, err := NewJournal(fixedClock(), Options{Synthetic: true})
	if err != nil {
		t.Fatal(err)
	}
	if first.ledger != l || second.ledger != l {
		t.Fatal("a journal built by the public API has a ledger of its own")
	}
	open, _ := openCost(DefaultBudget).sum()
	if got := l.Usage().Used - before.Used; got < 2*open {
		t.Fatalf("both sessions are charged to the one process ledger: %d for %d each", got, open)
	}
	usage, err := ProcessUsage()
	if err != nil || usage.Limit != DefaultBudget || usage.Used != l.Usage().Used {
		t.Fatal(usage, err)
	}
	if err := first.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := second.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
}
