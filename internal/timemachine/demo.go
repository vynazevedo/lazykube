package timemachine

import (
	"errors"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/cache"
)

var DemoStart = time.Date(2026, 1, 1, 9, 0, 0, 0, time.UTC)

const demoInterval = 17 * time.Second

type stepClock struct{ now time.Time }

func (c *stepClock) Now() time.Time { return c.now }

func NewDemo() (*Journal, error) {
	clock := &stepClock{now: DemoStart}
	j, err := NewJournal(clock, Options{Synthetic: true})
	if err != nil {
		return nil, err
	}
	for _, step := range demoSteps() {
		clock.now = clock.now.Add(demoInterval)
		err := step.apply(j)
		if err != nil && !errors.Is(err, step.expect) {
			return nil, err
		}
	}
	return j, nil
}

type demoStep struct {
	apply  func(*Journal) error
	expect error
}

func upsert(obj any) demoStep {
	return demoStep{apply: func(j *Journal) error { return j.Upsert(obj) }}
}

func remove(obj any) demoStep {
	return demoStep{apply: func(j *Journal) error { return j.Delete(obj) }}
}

func demoSteps() []demoStep {
	node := demoNode(corev1.ConditionTrue, corev1.ConditionFalse)
	checkout := func(replicas, ready, updated int32, image string, observed int64) *appsv1.Deployment {
		return &appsv1.Deployment{
			ObjectMeta: demoMeta("shop", "checkout", "uid-deploy-checkout", map[string]string{"team": "payments"}, 2),
			Spec: appsv1.DeploymentSpec{Replicas: &replicas, Strategy: appsv1.DeploymentStrategy{Type: appsv1.RollingUpdateDeploymentStrategyType}, Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": "checkout"}},
				Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "app", Image: image, Env: []corev1.EnvVar{{Name: "MODE", Value: "demo"}}}}}}},
			Status: appsv1.DeploymentStatus{ReadyReplicas: ready, AvailableReplicas: ready, UpdatedReplicas: updated, ObservedGeneration: observed},
		}
	}
	pod := func(uid string, phase corev1.PodPhase, ready corev1.ConditionStatus, restarts int32) *corev1.Pod {
		return &corev1.Pod{
			ObjectMeta: demoMeta("shop", "checkout-7f9c5-x2kqp", uid, nil, 1),
			Spec:       corev1.PodSpec{Containers: []corev1.Container{{Name: "app", Image: "registry.example/checkout:1.4"}}},
			Status: corev1.PodStatus{Phase: phase, Conditions: []corev1.PodCondition{{Type: corev1.PodReady, Status: ready}},
				ContainerStatuses: []corev1.ContainerStatus{{Name: "app", Ready: ready == corev1.ConditionTrue, RestartCount: restarts}}},
		}
	}
	return []demoStep{
		upsert(&corev1.Namespace{ObjectMeta: demoMeta("", "shop", "uid-ns-shop", nil, 1), Status: corev1.NamespaceStatus{Phase: corev1.NamespaceActive}}),
		upsert(node),
		upsert(checkout(3, 3, 3, "registry.example/checkout:1.4", 2)),
		upsert(pod("uid-pod-a", corev1.PodRunning, corev1.ConditionTrue, 0)),
		{apply: func(j *Journal) error {
			return j.Upsert(&corev1.Secret{ObjectMeta: demoMeta("shop", "db-credentials", "uid-secret", nil, 1), Data: map[string][]byte{"password": []byte("demo-only")}})
		}, expect: ErrForbidden},
		upsert(checkout(5, 3, 3, "registry.example/checkout:1.4", 2)),
		upsert(checkout(5, 3, 0, "registry.example/checkout:1.5", 1)),
		upsert(pod("uid-pod-a", corev1.PodRunning, corev1.ConditionFalse, 3)),
		upsert(demoNode(corev1.ConditionTrue, corev1.ConditionTrue)),
		remove(pod("uid-pod-a", corev1.PodRunning, corev1.ConditionFalse, 3)),
		upsert(pod("uid-pod-b", corev1.PodPending, corev1.ConditionFalse, 0)),
		upsert(pod("uid-pod-b", "Hibernating", corev1.ConditionFalse, 0)),
		{apply: func(j *Journal) error { return j.Delete(cache.DeletedFinalStateUnknown{Key: "shop/orphan"}) }},
		upsert(checkout(5, 5, 5, "registry.example/checkout:1.5", 2)),
	}
}

func demoNode(ready, memory corev1.ConditionStatus) *corev1.Node {
	return &corev1.Node{
		ObjectMeta: demoMeta("", "demo-node-01", "uid-node-01", nil, 1),
		Status: corev1.NodeStatus{
			Conditions: []corev1.NodeCondition{{Type: corev1.NodeReady, Status: ready}, {Type: corev1.NodeMemoryPressure, Status: memory}},
			Capacity:   corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("8"), corev1.ResourceMemory: resource.MustParse("32Gi")},
		},
	}
}

func demoMeta(namespace, name, uid string, labels map[string]string, generation int64) metav1.ObjectMeta {
	return metav1.ObjectMeta{Namespace: namespace, Name: name, UID: types.UID(uid), ResourceVersion: "1", Labels: labels, Generation: generation}
}
