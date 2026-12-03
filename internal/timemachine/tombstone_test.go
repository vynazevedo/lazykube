package timemachine

import (
	"errors"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/tools/cache"
)

func TestUnsupportedTombstoneIsCountedNotGap(t *testing.T) {
	partial := &metav1.PartialObjectMetadata{ObjectMeta: metav1.ObjectMeta{Name: "cm", Namespace: "ns", UID: "uid-p"}}
	partial.SetGroupVersionKind(schema.GroupVersionKind{Version: "v1", Kind: "ConfigMap"})
	for _, obj := range []any{
		&corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: "cm", Namespace: "ns", UID: "uid-cm"}},
		&corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: "svc", Namespace: "ns"}},
		&appsv1.ReplicaSet{ObjectMeta: metav1.ObjectMeta{Name: "rs", Namespace: "ns", UID: "uid-rs"}},
		partial,
	} {
		j := newTestJournal(t, 0)
		err := j.Delete(cache.DeletedFinalStateUnknown{Key: "ns/x", Obj: obj})
		if u := j.Usage(); !errors.Is(err, ErrUnsupported) || u.Records != 0 || u.Unsupported != 1 || u.Used != readReserve {
			t.Fatalf("%T: %v %+v", obj, err, u)
		}
	}
}

func TestTypedNilIsInvalidNotAPanic(t *testing.T) {
	j := newTestJournal(t, 0)
	for _, obj := range []any{(*corev1.ConfigMap)(nil), (*metav1.PartialObjectMetadata)(nil), (*appsv1.ReplicaSet)(nil)} {
		if err := j.Upsert(obj); !errors.Is(err, ErrInvalid) {
			t.Fatalf("%T: %v", obj, err)
		}
		if err := j.Delete(cache.DeletedFinalStateUnknown{Obj: obj}); err != nil {
			t.Fatalf("%T: %v", obj, err)
		}
	}
	u := j.Usage()
	if u.Invalid != 3 || u.Records != 3 || u.Objects != 0 {
		t.Fatalf("a tombstone that cannot be read is a gap: %+v", u)
	}
	for _, r := range allRecords(j) {
		if r.Op != OpGap {
			t.Fatalf("%+v", r)
		}
	}
}
