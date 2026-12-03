package timemachine

import (
	"fmt"
	"runtime"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
)

func TestReadsArePaged(t *testing.T) {
	j := newTestJournal(t, 0)
	for i := range 3 * MaxPage {
		mustUpsert(t, j, testPod("p", "uid", int32(i)))
	}
	if got := j.Records(0, 1<<30); len(got) != MaxPage || got[0].Seq != 1 {
		t.Fatal(len(got))
	}
	if got := j.Records(3*MaxPage-2, MaxPage); len(got) != 2 {
		t.Fatal(len(got))
	}
	for _, args := range [][2]int{{-5, 2}, {0, -1}, {1 << 30, 5}} {
		if got := j.Records(args[0], args[1]); len(got) > 2 {
			t.Fatal(args, len(got))
		}
	}
	if got := j.Changes(1 << 30); len(got) != MaxPage {
		t.Fatal(len(got))
	}
}

func heap() uint64 {
	runtime.GC()
	runtime.GC()
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	return m.HeapAlloc
}

func TestHeapNearTheCapStaysWithinTheBudget(t *testing.T) {
	const budget = 4 << 20
	before := heap()
	j := newTestJournal(t, budget)
	for i := 0; !j.Usage().Paused; i++ {
		ns := fmt.Sprintf("%055d-%07d", 0, i)
		name := fmt.Sprintf("%s-%08d", strings.Repeat("n", 244), i)
		uid := fmt.Sprintf("%s-%08d", strings.Repeat("u", 119), i)
		pod := testPod(name, uid, int32(i))
		pod.Namespace = ns
		_ = j.Upsert(pod)
		if i%3 == 0 {
			pod = testPod(name, uid, int32(i+1))
			pod.Namespace = ns
			_ = j.Upsert(pod)
		}
	}
	held := [][]Change{j.Changes(MaxPage)}
	after := heap()
	runtime.KeepAlive(held)
	runtime.KeepAlive(j)
	if after > before && after-before > budget {
		t.Fatalf("heap grew %d bytes for a %d budget (%+v)", after-before, budget, j.Usage())
	}
}

func TestStoredStringsDoNotPinLargeBuffers(t *testing.T) {
	j := newTestJournal(t, 0)
	before := heap()
	for i := range 40 {
		buf := strings.Repeat("a", 1<<20) + fmt.Sprintf("x%03d", i)
		name, uid := buf[len(buf)-30:], buf[len(buf)-40:]
		mustUpsert(t, j, &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: name, UID: types.UID(uid)}})
		mustUpsert(t, j, &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: name, UID: types.UID(uid)}, Spec: corev1.NodeSpec{Unschedulable: true}})
		renamed := strings.Repeat("b", 1<<20) + fmt.Sprintf("y%03d", i)
		mustUpsert(t, j, &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: renamed[len(renamed)-30:], UID: types.UID(uid)}, Spec: corev1.NodeSpec{Unschedulable: true}})
	}
	if j.Usage().Records != 80 {
		t.Fatal("the rename with the same facts is deduplicated", j.Usage().Records)
	}
	after := heap()
	runtime.KeepAlive(j)
	if after > before && after-before > 4<<20 {
		t.Fatalf("80 MiB of source buffers retained: heap grew %d", after-before)
	}
}
