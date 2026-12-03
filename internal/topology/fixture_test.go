package topology

import (
	"context"
	"testing"
	"time"

	"github.com/vynazevedo/lazykube/internal/appdiag"
	"github.com/vynazevedo/lazykube/internal/data"
	"github.com/vynazevedo/lazykube/internal/netpath"
)

var (
	complete = appdiag.Source{Coverage: appdiag.CoverageComplete}
	base     = time.Date(2026, 12, 2, 14, 0, 0, 0, time.UTC)
	now      = base.Add(45 * time.Minute)
	appLabel = data.Labels{{Key: "app", Value: "checkout"}}
)

func ref(ns, name, uid string) data.ResourceMetadataRef {
	return data.ResourceMetadataRef{Namespace: ns, Name: name, UID: uid, ResourceVersion: "1"}
}

func podRow(name, uid string, ready data.Tri) data.ResourceRow {
	return data.ResourceRow{Ref: ref("loja", name, uid), Network: &data.NetworkFacts{Pod: &data.PodFacts{Labels: appLabel, Ready: ready, Phase: "Running"}}}
}

func serviceRow(name, uid string, selector data.Labels) data.ResourceRow {
	return data.ResourceRow{Ref: ref("loja", name, uid), Network: &data.NetworkFacts{Service: &data.ServiceFacts{Type: "ClusterIP", ClusterIPs: []string{"10.0.0.10"}, Selector: selector, Ports: []data.ServicePort{{Name: "http", Port: 8080, Protocol: "TCP", Target: "8080"}}}}}
}

func sliceRow(name, uid, service string, ready int) data.ResourceRow {
	s := &data.SliceFacts{Service: service, AddressType: "IPv4", Ports: []data.SlicePort{{Name: "http", Port: 8080, Protocol: "TCP"}}}
	for i := range ready {
		s.Endpoints = append(s.Endpoints, data.SliceEndpoint{Addresses: []string{"10.1.0." + string(rune('1'+i))}, Ready: data.TriTrue, Serving: data.TriTrue, Terminating: data.TriFalse, TargetKind: "Pod"})
	}
	s.Total, s.Ready = ready, ready
	return data.ResourceRow{Ref: ref("loja", name, uid), Network: &data.NetworkFacts{Slice: s}}
}

func ingressRow(name, uid, service string) data.ResourceRow {
	return data.ResourceRow{Ref: ref("loja", name, uid), Network: &data.NetworkFacts{Ingress: &data.IngressFacts{
		Class:     "nginx",
		Rules:     []data.IngressRule{{Host: "loja.example.com", Paths: []data.IngressPath{{Path: "/checkout", Type: "Prefix", Backend: data.IngressBackend{Service: service, PortNumber: 8080}}}}},
		TLS:       []data.IngressTLS{{Hosts: []string{"loja.example.com"}, Secret: "loja-tls"}},
		Addresses: []data.LoadBalancerAddress{{IP: "203.0.113.10"}},
	}}}
}

func nodeRow(name, uid string, ready data.Tri) data.ResourceRow {
	return data.ResourceRow{Ref: data.ResourceMetadataRef{Name: name, UID: uid, ResourceVersion: "1"}, Network: &data.NetworkFacts{Node: &data.NodeFacts{Ready: ready, Internal: []string{"192.168.0.1"}}}}
}

func pod(name, uid, owner, ready string) appdiag.Pod {
	return appdiag.Pod{Namespace: "loja", Name: name, UID: uid, ResourceVersion: "7", OwnerUID: owner, Labels: map[string]string{"app": "checkout"}, Phase: "Running", Ready: ready, Scheduled: "True", Containers: []appdiag.Container{{Name: "app", Readiness: true}}, ObservedSince: base}
}

func spec(name, uid, node string) PodSpec {
	return PodSpec{Namespace: "loja", Name: name, UID: uid, Node: node, ConfigMaps: []string{"checkout-config"}, Secrets: []string{"checkout-db"}, Claims: []string{"checkout-cache"}}
}

func healthy() Input {
	dep := &appdiag.Controller{
		Kind: appdiag.KindDeployment, Namespace: "loja", Name: "checkout", UID: "dep-1", ResourceVersion: "41",
		Generation: 41, ObservedGeneration: 41, Desired: appdiag.N(3), Updated: appdiag.N(3), Ready: appdiag.N(3), Available: appdiag.N(3),
		Revision: "41", Images: []appdiag.Image{{Container: "app", Image: "checkout:2.2"}},
		Conditions: []appdiag.Condition{{Type: "Progressing", Status: "True", Reason: "NewReplicaSetAvailable", At: base}},
	}
	app := appdiag.Input{
		Target:           appdiag.Target{Kind: appdiag.KindDeployment, Namespace: "loja", Name: "checkout", UID: "dep-1", ResourceVersion: "41", Session: 3},
		Opened:           base,
		Controller:       dep,
		ControllerSource: complete,
		ReplicaSets:      []appdiag.ReplicaSet{{Namespace: "loja", Name: "checkout-41", UID: "rs-41", OwnerUID: "dep-1", Revision: "41", Replicas: appdiag.N(3), Ready: appdiag.N(3)}},
		ReplicaSetSource: complete,
		JobSource:        complete,
		Pods:             []appdiag.Pod{pod("checkout-a", "pod-a", "rs-41", "True"), pod("checkout-b", "pod-b", "rs-41", "True"), pod("checkout-c", "pod-c", "rs-41", "True")},
		PodSource:        complete,
		EventSource:      complete,
		HPAs:             []appdiag.HPA{{Name: "checkout", UID: "hpa-1", TargetKind: "Deployment", TargetName: "checkout", Min: appdiag.N(3), Max: appdiag.N(10), Current: appdiag.N(3), Desired: appdiag.N(3), Generation: 2, ObservedGeneration: 2, Conditions: []appdiag.Condition{{Type: "AbleToScale", Status: "True", Reason: "ReadyForNewScale"}, {Type: "ScalingActive", Status: "True", Reason: "ValidMetricFound"}}}},
		HPASource:        complete,
		PDBs:             []appdiag.PDB{{Name: "checkout", UID: "pdb-1", Selector: &appdiag.Selector{MatchLabels: map[string]string{"app": "checkout"}}, DisruptionsAllowed: appdiag.N(1), CurrentHealthy: appdiag.N(3), DesiredHealthy: appdiag.N(2), Expected: appdiag.N(3), Generation: 1, ObservedGeneration: 1}},
		PDBSource:        complete,
		QuotaSource:      complete,
		LimitSource:      complete,
		NetworkSource:    complete,
	}
	return Input{
		App:         app,
		Labels:      appLabel,
		LabelsKnown: true,
		Network: netpath.Graph{
			Services:  netpath.Set{State: netpath.SetKnown, Rows: []data.ResourceRow{serviceRow("checkout", "svc-1", appLabel), serviceRow("outro", "svc-2", data.Labels{{Key: "app", Value: "outro"}})}},
			Slices:    netpath.Set{State: netpath.SetKnown, Rows: []data.ResourceRow{sliceRow("checkout-x1", "es-1", "checkout", 3), sliceRow("outro-x1", "es-2", "outro", 1)}},
			Ingresses: netpath.Set{State: netpath.SetKnown, Rows: []data.ResourceRow{ingressRow("loja", "ing-1", "checkout"), ingressRow("blog", "ing-2", "outro")}},
			Classes:   netpath.Set{State: netpath.SetKnown, Rows: []data.ResourceRow{{Ref: data.ResourceMetadataRef{Name: "nginx", UID: "ic-1"}, Network: &data.NetworkFacts{Class: &data.IngressClassFacts{Controller: "k8s.io/ingress-nginx", Default: true}}}}},
			Policies:  netpath.Set{State: netpath.SetKnown},
			Pods:      netpath.Set{State: netpath.SetKnown, Rows: []data.ResourceRow{podRow("checkout-a", "pod-a", data.TriTrue), podRow("checkout-b", "pod-b", data.TriTrue), podRow("checkout-c", "pod-c", data.TriTrue)}},
			Nodes:     netpath.Set{State: netpath.SetKnown, Rows: []data.ResourceRow{nodeRow("node-1", "n-1", data.TriTrue), nodeRow("node-2", "n-2", data.TriTrue)}},
		},
		Specs:        []PodSpec{spec("checkout-a", "pod-a", "node-1"), spec("checkout-b", "pod-b", "node-2"), spec("checkout-c", "pod-c", "node-1")},
		SpecSource:   complete,
		ConfigMaps:   []Object{{Namespace: "loja", Name: "checkout-config", UID: "cm-1", ResourceVersion: "3"}, {Namespace: "outro", Name: "checkout-config", UID: "cm-x"}},
		ConfigSource: complete,
		Secrets:      []Object{{Namespace: "loja", Name: "checkout-db", UID: "sec-1"}},
		SecretSource: complete,
		Claims:       []Claim{{Object: Object{Namespace: "loja", Name: "checkout-cache", UID: "pvc-1"}, Phase: "Bound"}},
		ClaimSource:  complete,
	}
}

func rollout(in Input) Input {
	c := *in.App.Controller
	c.ResourceVersion, c.Generation, c.ObservedGeneration, c.Revision, c.Updated = "42", 42, 42, "42", appdiag.N(1)
	c.Images = []appdiag.Image{{Container: "app", Image: "checkout:2.3"}}
	c.Conditions = []appdiag.Condition{{Type: "Progressing", Status: "False", Reason: "ProgressDeadlineExceeded", Message: "ReplicaSet checkout-42 has timed out progressing.", At: base.Add(41 * time.Minute)}}
	in.App.Controller = &c
	in.App.ReplicaSets = append(in.App.ReplicaSets, appdiag.ReplicaSet{Namespace: "loja", Name: "checkout-42", UID: "rs-42", OwnerUID: "dep-1", Revision: "42", Replicas: appdiag.N(1), Ready: appdiag.N(0)})
	x := pod("checkout-x", "pod-x", "rs-42", "False")
	x.Containers = []appdiag.Container{{Name: "app", WaitingReason: "CrashLoopBackOff", Restarts: 9, Readiness: true, LastTerminated: &appdiag.Termination{Reason: "Error", ExitCode: 1, FinishedAt: base.Add(40 * time.Minute)}}}
	in.App.Pods = append(in.App.Pods, x)
	in.Network.Pods.Rows = append(in.Network.Pods.Rows, podRow("checkout-x", "pod-x", data.TriFalse))
	in.Specs = append(in.Specs, spec("checkout-x", "pod-x", "node-2"))
	return in
}

func build(t *testing.T, in Input) Graph {
	t.Helper()
	g, err := Build(context.Background(), in, now)
	if err != nil {
		t.Fatal(err)
	}
	return g
}

func find(t *testing.T, g Graph, k Kind, name string) Node {
	t.Helper()
	for _, n := range g.Nodes {
		if n.Kind == k && n.Name == name {
			return n
		}
	}
	t.Fatalf("nó %s %s ausente em %+v", k, name, names(g))
	return Node{}
}

func names(g Graph) []string {
	out := make([]string, len(g.Nodes))
	for i, n := range g.Nodes {
		out[i] = string(n.Kind) + " " + n.Name
	}
	return out
}

func edge(g Graph, from, to string, k EdgeKind) (Edge, bool) {
	for _, e := range g.Edges {
		if e.From == from && e.To == to && e.Kind == k {
			return e, true
		}
	}
	return Edge{}, false
}
