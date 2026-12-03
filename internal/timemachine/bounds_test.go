package timemachine

import (
	"fmt"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func manyContainers(n int, image func(int) string) *corev1.Pod {
	pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Namespace: "ns", Name: "wide", UID: "uid-wide"}}
	for i := range n {
		pod.Spec.Containers = append(pod.Spec.Containers, corev1.Container{Name: fmt.Sprint(i), Image: image(i)})
	}
	return pod
}

func TestImageChangeBeyondTheLimitIsIndeterminate(t *testing.T) {
	j := newTestJournal(t, 0)
	base := func(i int) string { return fmt.Sprintf("img-%d", i) }
	mustUpsert(t, j, manyContainers(maxImages+6, base))
	changed := manyContainers(maxImages+6, func(i int) string {
		if i == maxImages+3 {
			return "img-changed"
		}
		return base(i)
	})
	mustUpsert(t, j, changed, changed)
	r := allRecords(j)
	if len(r) != 3 || r[1].Facts != r[0].Facts || r[1].Omitted&OmitTruncated == 0 {
		t.Fatalf("a truncated projection is never deduplicated: %d records", len(r))
	}
	for _, c := range j.Changes(2) {
		if len(c.Fields) != 1 || !c.Fields[0].Indeterminate || c.Summary() != "imagem: mudanca nao determinada (alem do limite de projecao)" {
			t.Fatalf("%+v", c)
		}
	}
}

func TestLongImageIsNotHashed(t *testing.T) {
	var p projector
	long := manyContainers(1, func(int) string { return strings.Repeat("r", maxImageBytes+1) })
	got, _ := p.project(long)
	if got.omitted&OmitTruncated == 0 || got.facts.Image != [8]byte{} {
		t.Fatal(got)
	}
	ok := manyContainers(1, func(int) string { return strings.Repeat("r", maxImageBytes) })
	if got, _ := p.project(ok); got.omitted&OmitTruncated != 0 || got.facts.Image == [8]byte{} {
		t.Fatal(got)
	}
}

func TestProjectionWorkIsBounded(t *testing.T) {
	var p projector
	wide := manyContainers(maxContainers+40, func(int) string { return "" })
	wide.Spec.Containers[maxContainers+10].Env = []corev1.EnvVar{{Name: "A", Value: "b"}}
	got, _ := p.project(wide)
	if got.omitted&OmitTruncated == 0 || got.omitted&OmitEnv != 0 || got.facts.Containers != maxContainers+40 {
		t.Fatalf("containers past the limit are not scanned: %b", got.omitted)
	}
	edge := manyContainers(maxContainers, func(int) string { return "" })
	edge.Spec.Containers[maxContainers-1].Env = []corev1.EnvVar{{Name: "A", Value: "b"}}
	if got, _ := p.project(edge); got.omitted&OmitTruncated != 0 || got.omitted&OmitEnv == 0 {
		t.Fatalf("%b", got.omitted)
	}
	statuses := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "s", UID: "u"}}
	for range maxContainers {
		statuses.Status.ContainerStatuses = append(statuses.Status.ContainerStatuses, corev1.ContainerStatus{Ready: true, RestartCount: 1})
	}
	if got, _ := p.project(statuses); got.facts.Restarts != maxContainers || got.facts.ReadyCount != maxContainers || got.omitted&OmitTruncated != 0 {
		t.Fatal(got.facts)
	}
	statuses.Status.ContainerStatuses = append(statuses.Status.ContainerStatuses, corev1.ContainerStatus{})
	if got, _ := p.project(statuses); got.facts.Restarts != -1 || got.facts.ReadyCount != -1 || got.omitted&OmitTruncated == 0 {
		t.Fatal(got.facts)
	}
	conds := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "c", UID: "u"}}
	node := &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "n", UID: "u"}}
	for range maxConditions {
		conds.Status.Conditions = append(conds.Status.Conditions, corev1.PodCondition{Type: "Other"})
		node.Status.Conditions = append(node.Status.Conditions, corev1.NodeCondition{Type: "Other"})
	}
	conds.Status.Conditions = append(conds.Status.Conditions, corev1.PodCondition{Type: corev1.PodReady, Status: corev1.ConditionTrue})
	node.Status.Conditions = append(node.Status.Conditions, corev1.NodeCondition{Type: corev1.NodeReady, Status: corev1.ConditionTrue})
	if got, _ := p.project(conds); got.facts.Ready != ConditionUnset || got.omitted&OmitTruncated == 0 {
		t.Fatal(got)
	}
	if got, _ := p.project(node); got.facts.Ready != ConditionUnset || got.omitted&OmitTruncated == 0 {
		t.Fatal(got)
	}
}
