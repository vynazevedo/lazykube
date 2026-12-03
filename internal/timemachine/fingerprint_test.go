package timemachine

import (
	"strings"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func fingerprintDeployment(spec corev1.PodSpec) *appsv1.Deployment {
	return &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Namespace: "ns", Name: "dep", UID: "uid-dep"}, Spec: appsv1.DeploymentSpec{Template: corev1.PodTemplateSpec{Spec: spec}}}
}

func regular(pairs ...string) []corev1.Container {
	var out []corev1.Container
	for i := 0; i < len(pairs); i += 2 {
		out = append(out, corev1.Container{Name: pairs[i], Image: pairs[i+1]})
	}
	return out
}

func imageRecords(t *testing.T, first, next corev1.PodSpec) int {
	t.Helper()
	j := newTestJournal(t, 0)
	mustUpsert(t, j, fingerprintDeployment(first), fingerprintDeployment(next))
	return j.Usage().Records
}

func TestImageFingerprintFollowsTheContainer(t *testing.T) {
	always := corev1.ContainerRestartPolicyAlways
	base := corev1.PodSpec{Containers: regular("app", "app:v1", "sidecar", "side:v1")}
	for _, tc := range []struct {
		name string
		next corev1.PodSpec
		want int
	}{
		{"reorder only", corev1.PodSpec{Containers: regular("sidecar", "side:v1", "app", "app:v1")}, 1},
		{"swapped associations", corev1.PodSpec{Containers: regular("sidecar", "app:v1", "app", "side:v1")}, 2},
		{"swapped without reorder", corev1.PodSpec{Containers: regular("app", "side:v1", "sidecar", "app:v1")}, 2},
		{"renamed container", corev1.PodSpec{Containers: regular("main", "app:v1", "sidecar", "side:v1")}, 2},
		{"moved to init", corev1.PodSpec{Containers: regular("app", "app:v1"), InitContainers: regular("sidecar", "side:v1")}, 2},
		{"init became sidecar", corev1.PodSpec{Containers: regular("app", "app:v1"), InitContainers: []corev1.Container{{Name: "sidecar", Image: "side:v1", RestartPolicy: &always}}}, 2},
		{"same image reordered", corev1.PodSpec{Containers: regular("sidecar", "side:v1", "app", "app:v1")}, 1},
		{"one image changed", corev1.PodSpec{Containers: regular("app", "app:v2", "sidecar", "side:v1")}, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := imageRecords(t, base, tc.next); got != tc.want {
				t.Fatalf("records %d, want %d", got, tc.want)
			}
		})
	}
	init := corev1.PodSpec{Containers: regular("app", "app:v1"), InitContainers: regular("sidecar", "side:v1")}
	sidecar := corev1.PodSpec{Containers: regular("app", "app:v1"), InitContainers: []corev1.Container{{Name: "sidecar", Image: "side:v1", RestartPolicy: &always}}}
	if imageRecords(t, init, sidecar) != 2 {
		t.Fatal("an init container and a sidecar are different groups")
	}
}

func TestCanonicalOrderCoversTies(t *testing.T) {
	shared := corev1.PodSpec{Containers: regular("a", "img", "b", "img")}
	if imageRecords(t, shared, corev1.PodSpec{Containers: regular("b", "img", "a", "img")}) != 1 {
		t.Fatal("two containers with the same image keep their order by name")
	}
	duplicate := corev1.PodSpec{Containers: regular("x", "one", "x", "two")}
	if imageRecords(t, duplicate, corev1.PodSpec{Containers: regular("x", "two", "x", "one")}) != 1 {
		t.Fatal("a repeated name keeps its order by image")
	}
	var p projector
	plain, _ := p.project(fingerprintDeployment(corev1.PodSpec{Containers: regular("a", "x", "b", "y")}))
	debug, _ := p.project(fingerprintDeployment(corev1.PodSpec{Containers: regular("a", "x"), EphemeralContainers: []corev1.EphemeralContainer{{EphemeralContainerCommon: corev1.EphemeralContainerCommon{Name: "b", Image: "y"}}}}))
	if plain.facts.Image == debug.facts.Image {
		t.Fatal("an ephemeral container is not a regular one")
	}
}

func TestEphemeralContainerIsItsOwnGroup(t *testing.T) {
	j := newTestJournal(t, 0)
	pod := testPod("web", "uid-web", 0)
	pod.Spec.Containers = regular("app", "app:v1")
	mustUpsert(t, j, pod)
	debug := pod.DeepCopy()
	debug.Spec.EphemeralContainers = []corev1.EphemeralContainer{{EphemeralContainerCommon: corev1.EphemeralContainerCommon{Name: "app", Image: "app:v1", Env: []corev1.EnvVar{{Name: "A", Value: "b"}}}}}
	mustUpsert(t, j, debug)
	r := allRecords(j)
	if len(r) != 2 || r[0].Facts.Image == r[1].Facts.Image || r[1].Omitted&OmitEnv == 0 {
		t.Fatalf("an ephemeral container with the same name and image still changes the template: %+v", r)
	}
}

func TestLongContainerNameIsNotHashed(t *testing.T) {
	var p projector
	spec := corev1.PodSpec{Containers: regular(strings.Repeat("n", maxContainerName+1), "img")}
	got, _ := p.project(fingerprintDeployment(spec))
	if got.omitted&OmitTruncated == 0 || got.facts.Image != [8]byte{} {
		t.Fatal(got)
	}
	spec = corev1.PodSpec{Containers: regular(strings.Repeat("n", maxContainerName), "img")}
	if got, _ := p.project(fingerprintDeployment(spec)); got.omitted&OmitTruncated != 0 || got.facts.Image == [8]byte{} {
		t.Fatal(got)
	}
}

func TestFingerprintFieldsAreSeparated(t *testing.T) {
	var p projector
	a, _ := p.project(fingerprintDeployment(corev1.PodSpec{Containers: regular("ab", "c")}))
	b, _ := p.project(fingerprintDeployment(corev1.PodSpec{Containers: regular("a", "bc")}))
	if a.facts.Image == b.facts.Image {
		t.Fatal("name and image are length prefixed")
	}
}
