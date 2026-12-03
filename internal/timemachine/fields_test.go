package timemachine

import (
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
)

func TestEveryFieldChangeIsShown(t *testing.T) {
	pod := func(mut func(*corev1.Pod)) *corev1.Pod {
		p := testPod("p", "uid-p", 1)
		p.Status.Conditions = []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}}
		mut(p)
		return p
	}
	deploy := func(mut func(*appsv1.Deployment)) *appsv1.Deployment {
		d := testDeploy("uid-d", 3, "img")
		d.Spec.Strategy.Type = appsv1.RollingUpdateDeploymentStrategyType
		d.Status = appsv1.DeploymentStatus{ReadyReplicas: 1, AvailableReplicas: 1, UpdatedReplicas: 1}
		mut(d)
		return d
	}
	for _, tc := range []struct {
		name        string
		first, next any
		want        string
	}{
		{"pod phase", pod(func(*corev1.Pod) {}), pod(func(p *corev1.Pod) { p.Status.Phase = corev1.PodFailed }), "fase Running -> Failed"},
		{"pod ready", pod(func(*corev1.Pod) {}), pod(func(p *corev1.Pod) { p.Status.Conditions[0].Status = corev1.ConditionFalse }), "Ready True -> False"},
		{"pod ready count", pod(func(*corev1.Pod) {}), pod(func(p *corev1.Pod) { p.Status.ContainerStatuses[0].Ready = true }), "prontas 0 -> 1"},
		{"pod containers", pod(func(*corev1.Pod) {}), pod(func(p *corev1.Pod) {
			p.Spec.Containers = append(p.Spec.Containers, corev1.Container{Name: "side"})
		}), "containers 1 -> 2"},
		{"pod restarts", pod(func(*corev1.Pod) {}), pod(func(p *corev1.Pod) { p.Status.ContainerStatuses[0].RestartCount = 2 }), "restarts 1 -> 2"},
		{"replicas", deploy(func(*appsv1.Deployment) {}), deploy(func(d *appsv1.Deployment) { r := int32(4); d.Spec.Replicas = &r }), "replicas 3 -> 4"},
		{"ready replicas", deploy(func(*appsv1.Deployment) {}), deploy(func(d *appsv1.Deployment) { d.Status.ReadyReplicas = 2 }), "prontas 1 -> 2"},
		{"available", deploy(func(*appsv1.Deployment) {}), deploy(func(d *appsv1.Deployment) { d.Status.AvailableReplicas = 2 }), "disponiveis 1 -> 2"},
		{"updated", deploy(func(*appsv1.Deployment) {}), deploy(func(d *appsv1.Deployment) { d.Status.UpdatedReplicas = 2 }), "atualizadas 1 -> 2"},
		{"strategy", deploy(func(*appsv1.Deployment) {}), deploy(func(d *appsv1.Deployment) { d.Spec.Strategy.Type = appsv1.RecreateDeploymentStrategyType }), "estrategia RollingUpdate -> Recreate"},
		{"paused", deploy(func(*appsv1.Deployment) {}), deploy(func(d *appsv1.Deployment) { d.Spec.Paused = true }), "pausado nao -> sim"},
		{"settled", deploy(func(*appsv1.Deployment) {}), deploy(func(d *appsv1.Deployment) { d.Generation = 2 }), "rollout observado sim -> nao"},
		{"unschedulable", testNode(corev1.ConditionTrue, corev1.ConditionFalse), func() *corev1.Node {
			n := testNode(corev1.ConditionTrue, corev1.ConditionFalse)
			n.Spec.Unschedulable = true
			return n
		}(), "unschedulable nao -> sim"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			j := newTestJournal(t, 0)
			mustUpsert(t, j, tc.first, tc.next)
			if got := j.Changes(1)[0].Summary(); got != tc.want {
				t.Fatalf("%q, want %q", got, tc.want)
			}
		})
	}
}
