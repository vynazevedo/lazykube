package timemachine

import (
	"math"
	"testing"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestRecordedMemoryChangeIsNotHiddenByRounding(t *testing.T) {
	j := newTestJournal(t, 0)
	n := &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "node", UID: "node"}}
	n.Status.Capacity = corev1.ResourceList{corev1.ResourceMemory: resource.MustParse("8193Mi")}
	mustUpsert(t, j, n)
	n = n.DeepCopy()
	n.Status.Capacity[corev1.ResourceMemory] = resource.MustParse("8194Mi")
	mustUpsert(t, j, n)
	rs := allRecords(j)
	if len(rs) != 2 || rs[0].Facts.MemoryBytes == rs[1].Facts.MemoryBytes {
		t.Fatal("fixture")
	}
	if got := j.Changes(1)[0].Summary(); got != "memoria 8193Mi -> 8194Mi" {
		t.Fatalf("a recorded change must not disappear: %q", got)
	}
}

func TestOneByteAndOneMilliChangesAreShown(t *testing.T) {
	j := newTestJournal(t, 0)
	n := &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "node", UID: "node"}}
	n.Status.Capacity = corev1.ResourceList{corev1.ResourceMemory: *resource.NewQuantity(8<<30, resource.BinarySI), corev1.ResourceCPU: *resource.NewMilliQuantity(4000, resource.DecimalSI)}
	mustUpsert(t, j, n)
	n = n.DeepCopy()
	n.Status.Capacity = corev1.ResourceList{corev1.ResourceMemory: *resource.NewQuantity(8<<30+1, resource.BinarySI), corev1.ResourceCPU: *resource.NewMilliQuantity(4001, resource.DecimalSI)}
	mustUpsert(t, j, n)
	if got := j.Changes(1)[0].Summary(); got != "CPU 4 -> 4001m, memoria 8Gi -> 8589934593" {
		t.Fatalf("%q", got)
	}
}

func TestFormatsAreInjective(t *testing.T) {
	seen := map[string]int64{}
	check := func(kind string, v int64, text string) {
		t.Helper()
		key := kind + "|" + text
		if prev, ok := seen[key]; ok && prev != v {
			t.Fatalf("%s: %d and %d both print %q", kind, prev, v, text)
		}
		seen[key] = v
	}
	var values []int64
	for _, base := range []int64{0, 1, 999, 1000, 1001, 1023, 1024, 1025, 1 << 20, 1<<20 + 1, 1 << 30, 3 << 29, 8193 << 20, 8194 << 20, 1 << 40, math.MaxInt64, math.MinInt64} {
		for d := int64(-2); d <= 2; d++ {
			values = append(values, base+d, -(base + d))
		}
	}
	for _, v := range values {
		check("bytes", v, bytes(v))
		check("milli", v, milli(v))
		if v >= math.MinInt32 && v <= math.MaxInt32 {
			check("num", v, num(int32(v)))
		}
	}
	if num(-1) != "sem valor" || num(-5) != "-5" {
		t.Fatal(num(-1), num(-5))
	}
	texts := map[string]bool{}
	for v := range PhaseUnrecognized + 1 {
		texts["phase|"+v.String()] = true
	}
	for v := range ConditionUnrecognized + 1 {
		texts["cond|"+v.String()] = true
	}
	for v := range StrategyUnrecognized + 1 {
		texts["strategy|"+v.String()] = true
	}
	if len(texts) != int(PhaseUnrecognized+1)+int(ConditionUnrecognized+1)+int(StrategyUnrecognized+1) {
		t.Fatalf("an enum prints two values the same way: %d", len(texts))
	}
}

func TestNegativeCountIsNotTheMissingValue(t *testing.T) {
	j := newTestJournal(t, 0)
	missing := testDeploy("uid-d", 0, "i")
	missing.Spec.Replicas = nil
	negative := testDeploy("uid-d", -5, "i")
	mustUpsert(t, j, missing, negative)
	if got := j.Changes(1)[0].Summary(); got != "replicas sem valor -> -5" {
		t.Fatalf("%q", got)
	}
}
