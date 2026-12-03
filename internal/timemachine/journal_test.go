package timemachine

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/cache"
)

func testPod(name, uid string, restarts int32) *corev1.Pod {
	return &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Namespace: "ns", Name: name, UID: types.UID(uid), ResourceVersion: "1"},
		Spec:   corev1.PodSpec{Containers: []corev1.Container{{Name: "app", Image: "img:1"}}},
		Status: corev1.PodStatus{Phase: corev1.PodRunning, ContainerStatuses: []corev1.ContainerStatus{{RestartCount: restarts}}}}
}

func testNode(ready, memory corev1.ConditionStatus) *corev1.Node {
	return &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "node-1", UID: "uid-node"}, Status: corev1.NodeStatus{
		Conditions: []corev1.NodeCondition{{Type: corev1.NodeReady, Status: ready}, {Type: corev1.NodeMemoryPressure, Status: memory}}}}
}

func testDeploy(uid string, replicas int32, image string) *appsv1.Deployment {
	return &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Namespace: "ns", Name: "web", UID: types.UID(uid)},
		Spec: appsv1.DeploymentSpec{Replicas: &replicas, Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{Containers: []corev1.Container{{Image: image}}}}}}
}

func mustUpsert(t *testing.T, j *Journal, objs ...any) {
	t.Helper()
	for _, o := range objs {
		if err := j.Upsert(o); err != nil {
			t.Fatal(err)
		}
	}
}

func TestIdentityFollowsUIDNotName(t *testing.T) {
	j := newTestJournal(t, 0)
	mustUpsert(t, j, testPod("web-0", "uid-a", 0), testPod("web-0", "uid-a", 1))
	if err := j.Delete(testPod("web-0", "uid-a", 1)); err != nil {
		t.Fatal(err)
	}
	mustUpsert(t, j, testPod("web-0", "uid-b", 0), testPod("renamed", "uid-b", 0))
	r := allRecords(j)
	if len(r) != 4 || r[0].Object != r[1].Object || r[1].Object != r[2].Object || r[3].Object == r[0].Object {
		t.Fatalf("%+v", r)
	}
	if r[2].Op != OpDelete || r[3].Op != OpUpsert {
		t.Fatal(r)
	}
	mustUpsert(t, j, testPod("web-0", "uid-a", 1))
	if c := j.Changes(1)[0]; !c.First || c.Object != r[0].Object || len(c.Fields) != 0 {
		t.Fatalf("an object seen again after its delete starts over: %+v", c)
	}
	changes := j.Changes(10)[1:]
	if !changes[0].First || changes[0].Label != "ns/renamed" || changes[2].Label != "ns/web-0" {
		t.Fatalf("%+v", changes)
	}
	if got := changes[2].Summary(); got != "restarts 0 -> 1" {
		t.Fatal(got)
	}
}

func TestDuplicatesDoNotCreateChanges(t *testing.T) {
	j := newTestJournal(t, 0)
	p := testPod("web-0", "uid-a", 0)
	mustUpsert(t, j, p, p, testPod("web-0", "uid-a", 0))
	q := testPod("web-0", "uid-a", 0)
	q.ResourceVersion = "99"
	q.Labels = map[string]string{"x": "y"}
	mustUpsert(t, j, q)
	if got := j.Usage().Records; got != 2 {
		t.Fatal("only the omission change is new", got)
	}
	if err := j.Delete(p); err != nil {
		t.Fatal(err)
	}
	if err := j.Delete(p); err != nil {
		t.Fatal(err)
	}
	if got := j.Usage().Records; got != 3 {
		t.Fatal("a repeated delete is a duplicate", got)
	}
}

func TestTombstones(t *testing.T) {
	j := newTestJournal(t, 0)
	mustUpsert(t, j, testPod("web-0", "uid-a", 0))
	if err := j.Delete(cache.DeletedFinalStateUnknown{Key: "ns/web-0", Obj: testPod("web-0", "uid-a", 0)}); err != nil {
		t.Fatal(err)
	}
	for _, obj := range []any{nil, testPod("web-0", "", 0), "junk"} {
		if err := j.Delete(cache.DeletedFinalStateUnknown{Key: "ns/web-1", Obj: obj}); err != nil {
			t.Fatal(err)
		}
	}
	r := allRecords(j)
	if len(r) != 5 || r[1].Op != OpDelete || r[1].Object != r[0].Object {
		t.Fatalf("%+v", r)
	}
	for _, g := range r[2:] {
		if g.Op != OpGap || g.Object != (ObjectID{}) {
			t.Fatalf("a tombstone without identity is a gap, never an inferred delete: %+v", g)
		}
	}
	if c := j.Changes(1)[0]; c.Label != "" || !strings.HasPrefix(c.Summary(), "lacuna") {
		t.Fatalf("%+v", c)
	}
	if err := j.Upsert(cache.DeletedFinalStateUnknown{Obj: testPod("web-0", "uid-z", 0)}); !errors.Is(err, ErrUnsupported) || j.Usage().Records != 5 {
		t.Fatal(err)
	}
}

func TestInvalidIdentityStoresNothing(t *testing.T) {
	j := newTestJournal(t, 0)
	if err := j.Upsert(testPod("web-0", "", 0)); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	if err := j.Delete(testPod("web-0", "a b", 0)); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	if u := j.Usage(); u.Records != 0 || u.Objects != 0 || u.Invalid != 2 || u.Used != openUsed(j) {
		t.Fatalf("%+v", u)
	}
}

func TestUnsafeNamesFallBackToAliases(t *testing.T) {
	j := newTestJournal(t, 0)
	mustUpsert(t, j, testPod("bad\x1b]8;;evil\x07", "uid-a", 0), testPod("ok", "uid-b", 0), testDeploy("uid-c", 1, "i"))
	ref, _ := j.ids.lookup("uid-c")
	j.object(ref).nameLen = 0
	labels := map[string]bool{}
	for _, c := range j.Changes(10) {
		labels[c.Label] = true
	}
	if !labels["Pod#1"] || !labels["ns/ok"] || !labels["Deployment#1"] {
		t.Fatal(labels)
	}
}

func TestChangesDiffSafeFields(t *testing.T) {
	j := newTestJournal(t, 0)
	mustUpsert(t, j, testDeploy("uid", 3, "img:1"), testDeploy("uid", 5, "img:1"), testDeploy("uid", 5, "img:2"))
	c := j.Changes(10)
	if len(c) != 3 || c[0].Seq != 3 || c[2].Seq != 1 {
		t.Fatalf("newest first: %+v", c)
	}
	if got := c[1].Summary(); got != "replicas 3 -> 5" {
		t.Fatal(got)
	}
	if len(c[0].Fields) != 1 || !c[0].Fields[0].Hidden || c[0].Fields[0].Before != "" || c[0].Summary() != "imagem mudou (valor omitido)" {
		t.Fatalf("%+v", c[0])
	}
	if c[2].Summary() != "primeira observacao" {
		t.Fatal(c[2].Summary())
	}
	if len(j.Changes(1)) != 1 || len(j.Changes(0)) != 0 || len(j.Changes(-1)) != 0 {
		t.Fatal("limit")
	}
	nilReplicas := testDeploy("uid-n", 0, "i")
	nilReplicas.Spec.Replicas = nil
	mustUpsert(t, j, nilReplicas, testDeploy("uid-n", 2, "i"))
	if got := j.Changes(1)[0].Summary(); got != "replicas sem valor -> 2" {
		t.Fatal(got)
	}
}

func TestNodeAndNamespaceDiffs(t *testing.T) {
	j := newTestJournal(t, 0)
	mustUpsert(t, j, testNode(corev1.ConditionTrue, corev1.ConditionFalse), testNode(corev1.ConditionFalse, corev1.ConditionTrue))
	if got := j.Changes(1)[0].Summary(); got != "Ready True -> False, pressao de memoria False -> True" {
		t.Fatal(got)
	}
	ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "shop", UID: "uid-ns"}, Status: corev1.NamespaceStatus{Phase: corev1.NamespaceActive}}
	mustUpsert(t, j, ns)
	ns2 := ns.DeepCopy()
	ns2.Status.Phase = corev1.NamespaceTerminating
	mustUpsert(t, j, ns2)
	if got := j.Changes(1)[0].Summary(); got != "fase Active -> Terminating" {
		t.Fatal(got)
	}
	for in, want := range map[int64]string{1500: "1500m", 8000: "8"} {
		if milli(in) != want {
			t.Fatal(in)
		}
	}
	for in, want := range map[int64]string{8 << 30: "8Gi", 3 << 29: "1536Mi", 0: "0", 1023: "1023", 1 << 40: "1Ti", 8193 << 20: "8193Mi", -(2 << 30): "-2Gi"} {
		if bytes(in) != want {
			t.Fatal(in)
		}
	}
}

func TestBudgetIsCheckedBeforeAllocating(t *testing.T) {
	small, err := newLedger(MinBudget() - 1)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := openJournal(fixedClock(), Options{}, small); !errors.Is(err, ErrBudgetSmall) {
		t.Fatal(err)
	}
	if _, err := openJournal(fixedClock(), Options{}, nil); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := NewJournal(nil, Options{}); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	j := newTestJournal(t, MinBudget())
	mustUpsert(t, j, testPod("a", "uid-a", 0))
	before := j.Usage()
	if before.Used != MinBudget()-MeasureAllowance || before.Used != before.Budget {
		t.Fatal(before)
	}
	for i := 1; i < chunkObjects; i++ {
		mustUpsert(t, j, testPod("p", fmt.Sprintf("uid-%d", i), 0))
	}
	if err := j.Upsert(testPod("b", "uid-b", 0)); !errors.Is(err, ErrPaused) {
		t.Fatal("the object past the first block needs a block the budget does not have", err)
	}
	if err := j.Upsert(testPod("a", "uid-a", 1)); !errors.Is(err, ErrPaused) {
		t.Fatal("paused stays paused", err)
	}
	if err := j.Delete(cache.DeletedFinalStateUnknown{}); !errors.Is(err, ErrPaused) {
		t.Fatal(err)
	}
	u := j.Usage()
	if !u.Paused || u.Reason != PauseBudget || u.Dropped != 3 || u.DroppedBy[KindPod] != 2 || u.DroppedBy[KindUnknown] != 1 || u.Used != before.Used || u.Records != chunkObjects+1 || u.Objects != chunkObjects || j.ids.live != chunkObjects || u.PausedAt.IsZero() {
		t.Fatalf("%+v", u)
	}
	records := allRecords(j)
	if records[0].Facts.Restarts != 0 || records[len(records)-1].Op != OpPause {
		t.Fatal("the recorded history is never overwritten to make room, and the pause is recorded")
	}
}

func TestBudgetCoversNewChunks(t *testing.T) {
	j := newTestJournal(t, MinBudget())
	for i := range chunkRecords {
		mustUpsert(t, j, testPod("a", "uid-a", int32(i)))
	}
	if err := j.Upsert(testPod("a", "uid-a", 9999)); !errors.Is(err, ErrPaused) {
		t.Fatal(err)
	}
	if u := j.Usage(); len(j.chunks) != 2 || u.Records != chunkRecords+1 || u.Used > u.Budget || u.Classes[ClassLoss] != lossCost {
		t.Fatalf("the pause record uses the block reserved for loss: %+v chunks=%d", u, len(j.chunks))
	}
	g := newTestJournal(t, MinBudget())
	mustUpsert(t, g, testPod("a", "uid-a", 0))
	for range chunkRecords - 1 {
		if err := g.Delete(cache.DeletedFinalStateUnknown{}); err != nil {
			t.Fatal(err)
		}
	}
	if err := g.Delete(cache.DeletedFinalStateUnknown{}); !errors.Is(err, ErrPaused) || len(g.chunks) != 2 {
		t.Fatal("gaps respect the budget too", err)
	}
}

func TestUsedNeverExceedsBudget(t *testing.T) {
	budget := MinBudget() + recordChunkCost
	j := newTestJournal(t, budget)
	for i := range 2000 {
		_ = j.Upsert(testPod("p", "uid-"+strings.Repeat("x", i%7), int32(i)))
		if u := j.Usage(); u.Used > u.Budget {
			t.Fatalf("%d: %+v", i, u)
		}
	}
	if !j.Usage().Paused {
		t.Fatal("expected the cap to be reached")
	}
}

func TestConcurrentUse(t *testing.T) {
	j := newTestJournal(t, 0)
	var wg sync.WaitGroup
	for w := range 8 {
		wg.Go(func() {
			for i := range 200 {
				_ = j.Upsert(testPod("p", "uid-"+string(rune('a'+w)), int32(i)))
				_ = j.Changes(5)
				_ = j.Usage()
			}
		})
	}
	wg.Wait()
	if u := j.Usage(); u.Records != 8*200 || u.Objects != 8 {
		t.Fatalf("%+v", u)
	}
}
