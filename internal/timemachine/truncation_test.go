package timemachine

import (
	"strconv"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

const indeterminate = ": mudanca nao determinada (alem do limite de projecao)"

func nodeWith(extra int, conds ...corev1.NodeCondition) *corev1.Node {
	n := &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "n", UID: "uid-n"}}
	for i := range extra {
		n.Status.Conditions = append(n.Status.Conditions, corev1.NodeCondition{Type: corev1.NodeConditionType("Other" + strconv.Itoa(i)), Status: corev1.ConditionFalse})
	}
	n.Status.Conditions = append(n.Status.Conditions, conds...)
	return n
}

func lastSummary(t *testing.T, j *Journal) string {
	t.Helper()
	return j.Changes(1)[0].Summary()
}

func TestTruncatedPressureIsNotRecovery(t *testing.T) {
	memory := corev1.NodeCondition{Type: corev1.NodeMemoryPressure, Status: corev1.ConditionTrue}
	ready := corev1.NodeCondition{Type: corev1.NodeReady, Status: corev1.ConditionTrue}
	j := newTestJournal(t, 0)
	mustUpsert(t, j, nodeWith(0, memory, ready), nodeWith(maxConditions, memory, ready))
	r := allRecords(j)[1]
	got := lastSummary(t, j)
	if r.Omitted&OmitTruncated == 0 || r.Facts.MemoryPressure != ConditionUnset {
		t.Fatalf("fixture %+v", r)
	}
	allNode := "Ready" + indeterminate + ", pressao de memoria" + indeterminate + ", pressao de disco" + indeterminate + ", pressao de PID" + indeterminate
	if got != allNode {
		t.Fatalf("truncation is never a recovery: %q", got)
	}
	mustUpsert(t, j, nodeWith(0, memory, ready))
	if got := lastSummary(t, j); got != allNode {
		t.Fatalf("coming back from a truncated read is not a change either: %q", got)
	}
	mustUpsert(t, j, nodeWith(0, corev1.NodeCondition{Type: corev1.NodeMemoryPressure, Status: corev1.ConditionFalse}, ready))
	if got := lastSummary(t, j); got != "pressao de memoria True -> False" {
		t.Fatalf("a real recovery is still shown: %q", got)
	}
}

func TestPressureStatesStayDistinct(t *testing.T) {
	j := newTestJournal(t, 0)
	states := []corev1.ConditionStatus{corev1.ConditionUnknown, "FutureValue", corev1.ConditionFalse, corev1.ConditionTrue}
	for _, s := range states {
		mustUpsert(t, j, nodeWith(0, corev1.NodeCondition{Type: corev1.NodeDiskPressure, Status: s}))
	}
	mustUpsert(t, j, nodeWith(0))
	r := allRecords(j)
	want := []Condition{ConditionReportedUnknown, ConditionUnrecognized, ConditionFalse, ConditionTrue, ConditionUnset}
	if len(r) != len(want) {
		t.Fatalf("Unknown, unrecognized, False, True and absent are five observations: %d", len(r))
	}
	for i, w := range want {
		if r[i].Facts.DiskPressure != w || r[i].Facts.MemoryPressure != ConditionUnset || r[i].Facts.PIDPressure != ConditionUnset {
			t.Fatalf("%d: %+v", i, r[i].Facts)
		}
	}
	if got := lastSummary(t, j); got != "pressao de disco True -> sem condicao" {
		t.Fatalf("an absent condition read in full is not indeterminate: %q", got)
	}
	j2 := newTestJournal(t, 0)
	mustUpsert(t, j2, nodeWith(0, corev1.NodeCondition{Type: corev1.NodePIDPressure, Status: corev1.ConditionUnknown}), nodeWith(0, corev1.NodeCondition{Type: corev1.NodePIDPressure, Status: "FutureValue"}))
	if got := lastSummary(t, j2); got != "pressao de PID Unknown -> valor desconhecido" {
		t.Fatal(got)
	}
}

func TestTruncatedPodFieldsAreIndeterminate(t *testing.T) {
	pod := func(conds, statuses int) *corev1.Pod {
		p := testPod("p", "uid-p", 0)
		p.Status.Conditions = nil
		for i := range conds {
			p.Status.Conditions = append(p.Status.Conditions, corev1.PodCondition{Type: corev1.PodConditionType("Other" + strconv.Itoa(i))})
		}
		p.Status.Conditions = append(p.Status.Conditions, corev1.PodCondition{Type: corev1.PodReady, Status: corev1.ConditionTrue})
		p.Status.ContainerStatuses = nil
		for range statuses {
			p.Status.ContainerStatuses = append(p.Status.ContainerStatuses, corev1.ContainerStatus{Ready: true, RestartCount: 1})
		}
		return p
	}
	j := newTestJournal(t, 0)
	mustUpsert(t, j, pod(0, 2), pod(maxConditions, 2))
	if got := lastSummary(t, j); got != "Ready"+indeterminate {
		t.Fatalf("%q", got)
	}
	j = newTestJournal(t, 0)
	mustUpsert(t, j, pod(0, 2), pod(0, maxContainers+1))
	got := lastSummary(t, j)
	if !strings.Contains(got, "prontas"+indeterminate) || !strings.Contains(got, "restarts"+indeterminate) || strings.Contains(got, "sem valor") {
		t.Fatalf("%q", got)
	}
	j = newTestJournal(t, 0)
	mustUpsert(t, j, pod(maxConditions, 2), pod(maxConditions, 3))
	if got := lastSummary(t, j); got != "Ready"+indeterminate+", prontas 2 -> 3, restarts 2 -> 3" {
		t.Fatalf("fields read in full keep their values on a truncated record: %q", got)
	}
}

func TestDesiredWithoutReplicasIsNotIndeterminate(t *testing.T) {
	j := newTestJournal(t, 0)
	many := testDeploy("uid-d", 2, "i")
	for i := range maxContainers + 1 {
		many.Spec.Template.Spec.Containers = append(many.Spec.Template.Spec.Containers, corev1.Container{Name: strconv.Itoa(i)})
	}
	unset := many.DeepCopy()
	unset.Spec.Replicas = nil
	mustUpsert(t, j, many, unset)
	if got := lastSummary(t, j); got != "replicas 2 -> sem valor, imagem"+indeterminate {
		t.Fatalf("nil replicas is a value, not a truncated read: %q", got)
	}
}

func TestBothSidesTruncatedStayIndeterminate(t *testing.T) {
	for _, tc := range []struct {
		name         string
		before, next corev1.ConditionStatus
	}{
		{"real change after the limit", corev1.ConditionTrue, corev1.ConditionFalse},
		{"same value after the limit", corev1.ConditionTrue, corev1.ConditionTrue},
	} {
		t.Run(tc.name, func(t *testing.T) {
			j := newTestJournal(t, 0)
			mustUpsert(t, j,
				nodeWith(maxConditions, corev1.NodeCondition{Type: corev1.NodeMemoryPressure, Status: tc.before}),
				nodeWith(maxConditions, corev1.NodeCondition{Type: corev1.NodeMemoryPressure, Status: tc.next}))
			if got := lastSummary(t, j); !strings.Contains(got, "pressao de memoria"+indeterminate) || strings.Contains(got, "sem mudanca") {
				t.Fatalf("%q", got)
			}
		})
	}
	pod := func(restarts int32) *corev1.Pod {
		p := testPod("p", "uid-p", 0)
		p.Status.ContainerStatuses = nil
		for range maxContainers + 1 {
			p.Status.ContainerStatuses = append(p.Status.ContainerStatuses, corev1.ContainerStatus{Ready: true, RestartCount: restarts})
		}
		return p
	}
	for _, next := range []int32{1, 2} {
		j := newTestJournal(t, 0)
		mustUpsert(t, j, pod(1), pod(next))
		if got := lastSummary(t, j); got != "prontas"+indeterminate+", restarts"+indeterminate {
			t.Fatalf("%d: %q", next, got)
		}
	}
}

func TestTruncationIsTrackedBySource(t *testing.T) {
	wide := func(image string) *corev1.Pod {
		p := testPod("p", "uid-p", 0)
		p.Status.Conditions = []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}}
		p.Spec.Containers = nil
		for i := range maxImages + 1 {
			p.Spec.Containers = append(p.Spec.Containers, corev1.Container{Name: strconv.Itoa(i), Image: image})
		}
		return p
	}
	j := newTestJournal(t, 0)
	mustUpsert(t, j, wide("a"), wide("b"))
	if got := lastSummary(t, j); got != "imagem"+indeterminate {
		t.Fatalf("too many images do not hide the conditions: %q", got)
	}
	r := allRecords(j)[1]
	if r.Omitted&(OmitTruncated|OmitCutImages) != OmitTruncated|OmitCutImages || r.Omitted&(OmitCutConditions|OmitCutStatuses) != 0 {
		t.Fatalf("%b", r.Omitted)
	}
}

func TestConditionReadBeforeTheLimitKeepsItsValue(t *testing.T) {
	early := func(s corev1.ConditionStatus) *corev1.Node {
		n := nodeWith(maxConditions)
		n.Status.Conditions = append([]corev1.NodeCondition{{Type: corev1.NodeMemoryPressure, Status: s}}, n.Status.Conditions...)
		return n
	}
	first, second := early(corev1.ConditionTrue), early(corev1.ConditionFalse)
	j := newTestJournal(t, 0)
	mustUpsert(t, j, first, second)
	got := lastSummary(t, j)
	if !strings.Contains(got, "pressao de memoria True -> False") || strings.Contains(got, "pressao de memoria"+indeterminate) || !strings.Contains(got, "pressao de disco"+indeterminate) {
		t.Fatalf("a condition read before the limit is a real value: %q", got)
	}
}
