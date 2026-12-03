package desktop

import (
	"time"

	"github.com/vynazevedo/lazykube/internal/appdiag"
	"github.com/vynazevedo/lazykube/internal/data"
	"github.com/vynazevedo/lazykube/internal/netpath"
	"github.com/vynazevedo/lazykube/internal/topology"
)

const (
	demoNamespace  = "loja"
	demoApp        = "checkout"
	demoTopoNodes  = 60
	demoHost       = "loja.example.com"
	demoUIDPrefix  = "demo-uid-"
	demoRolloutAge = 14 * time.Minute
)

var (
	demoComplete = appdiag.Source{Coverage: appdiag.CoverageComplete}
	demoLabels   = data.Labels{{Key: "app", Value: demoApp}}
)

func demoUID(name string) string {
	return demoUIDPrefix + name
}

func demoRef(name, rv string) data.ResourceMetadataRef {
	return data.ResourceMetadataRef{Namespace: demoNamespace, Name: name, UID: demoUID(name), ResourceVersion: rv}
}

func demoPodRow(name string, ready data.Tri) data.ResourceRow {
	return data.ResourceRow{Ref: demoRef(name, "7"), Network: &data.NetworkFacts{Pod: &data.PodFacts{Labels: demoLabels, Ready: ready, Phase: "Running"}}}
}

func demoPod(name, owner, ready string, since time.Time) appdiag.Pod {
	return appdiag.Pod{
		Namespace: demoNamespace, Name: name, UID: demoUID(name), ResourceVersion: "7", OwnerUID: demoUID(owner),
		Labels: map[string]string{"app": demoApp}, Phase: "Running", Ready: ready, Scheduled: "True",
		Containers: []appdiag.Container{{Name: "app", Readiness: true}}, ObservedSince: since,
	}
}

func demoSpecs(names ...string) []topology.PodSpec {
	out := make([]topology.PodSpec, 0, len(names))
	for _, n := range names {
		out = append(out, topology.PodSpec{Namespace: demoNamespace, Name: n, UID: demoUID(n)})
	}
	return out
}

func demoStableInput(now time.Time) topology.Input {
	opened := now.Add(-45 * time.Minute)
	dep := &appdiag.Controller{
		Kind: appdiag.KindDeployment, Namespace: demoNamespace, Name: demoApp, UID: demoUID(demoApp), ResourceVersion: "41",
		Generation: 41, ObservedGeneration: 41, Desired: appdiag.N(3), Updated: appdiag.N(3), Ready: appdiag.N(3), Available: appdiag.N(3),
		Revision: "41", Images: []appdiag.Image{{Container: "app", Image: "registry.local/checkout:2.2"}},
		Conditions: []appdiag.Condition{{Type: "Progressing", Status: "True", Reason: "NewReplicaSetAvailable", At: opened}},
	}
	app := appdiag.Input{
		Target:           appdiag.Target{Kind: appdiag.KindDeployment, Namespace: demoNamespace, Name: demoApp, UID: demoUID(demoApp), ResourceVersion: "41", Session: 1},
		Opened:           opened,
		Controller:       dep,
		ControllerSource: demoComplete,
		ReplicaSets:      []appdiag.ReplicaSet{{Namespace: demoNamespace, Name: "checkout-41", UID: demoUID("checkout-41"), OwnerUID: demoUID(demoApp), Revision: "41", Replicas: appdiag.N(3), Ready: appdiag.N(3)}},
		ReplicaSetSource: demoComplete,
		JobSource:        demoComplete,
		Pods: []appdiag.Pod{
			demoPod("checkout-7f6b-a", "checkout-41", "True", opened),
			demoPod("checkout-7f6b-b", "checkout-41", "True", opened),
			demoPod("checkout-7f6b-c", "checkout-41", "True", opened),
		},
		PodSource:   demoComplete,
		EventSource: demoComplete,
		HPAs: []appdiag.HPA{{
			Name: demoApp, UID: demoUID("hpa-checkout"), TargetKind: "Deployment", TargetName: demoApp,
			Min: appdiag.N(3), Max: appdiag.N(10), Current: appdiag.N(3), Desired: appdiag.N(3), Generation: 2, ObservedGeneration: 2,
			Conditions: []appdiag.Condition{{Type: "AbleToScale", Status: "True", Reason: "ReadyForNewScale"}, {Type: "ScalingActive", Status: "True", Reason: "ValidMetricFound"}},
		}},
		HPASource:     demoComplete,
		PDBSource:     demoComplete,
		QuotaSource:   demoComplete,
		LimitSource:   demoComplete,
		NetworkSource: demoComplete,
	}
	slice := &data.SliceFacts{Service: demoApp, AddressType: "IPv4", Ports: []data.SlicePort{{Name: "http", Port: 8080, Protocol: "TCP"}}, Total: 3, Ready: 3}
	for _, addr := range []string{"10.1.0.11", "10.1.0.12", "10.1.0.13"} {
		slice.Endpoints = append(slice.Endpoints, data.SliceEndpoint{Addresses: []string{addr}, Ready: data.TriTrue, Serving: data.TriTrue, Terminating: data.TriFalse, TargetKind: "Pod"})
	}
	return topology.Input{
		App:         app,
		Labels:      demoLabels,
		LabelsKnown: true,
		Network: netpath.Graph{
			Services: netpath.Set{State: netpath.SetKnown, Rows: []data.ResourceRow{{Ref: demoRef(demoApp, "5"), Network: &data.NetworkFacts{Service: &data.ServiceFacts{
				Type: "ClusterIP", ClusterIPs: []string{"10.0.0.10"}, Selector: demoLabels,
				Ports: []data.ServicePort{{Name: "http", Port: 8080, Protocol: "TCP", Target: "8080"}},
			}}}}},
			Slices: netpath.Set{State: netpath.SetKnown, Rows: []data.ResourceRow{{Ref: demoRef("checkout-x1", "9"), Network: &data.NetworkFacts{Slice: slice}}}},
			Ingresses: netpath.Set{State: netpath.SetKnown, Rows: []data.ResourceRow{{Ref: demoRef(demoNamespace, "3"), Network: &data.NetworkFacts{Ingress: &data.IngressFacts{
				Class:     "nginx",
				Rules:     []data.IngressRule{{Host: demoHost, Paths: []data.IngressPath{{Path: "/checkout", Type: "Prefix", Backend: data.IngressBackend{Service: demoApp, PortNumber: 8080}}}}},
				TLS:       []data.IngressTLS{{Hosts: []string{demoHost}, Secret: "loja-tls"}},
				Addresses: []data.LoadBalancerAddress{{IP: "203.0.113.10"}},
			}}}}},
			Classes:  netpath.Set{State: netpath.SetKnown, Rows: []data.ResourceRow{{Ref: data.ResourceMetadataRef{Name: "nginx", UID: demoUID("nginx")}, Network: &data.NetworkFacts{Class: &data.IngressClassFacts{Controller: "k8s.io/ingress-nginx", Default: true}}}}},
			Policies: netpath.Set{State: netpath.SetKnown},
			Pods: netpath.Set{State: netpath.SetKnown, Rows: []data.ResourceRow{
				demoPodRow("checkout-7f6b-a", data.TriTrue), demoPodRow("checkout-7f6b-b", data.TriTrue), demoPodRow("checkout-7f6b-c", data.TriTrue),
			}},
			Nodes: netpath.Set{State: netpath.SetKnown},
		},
		Specs:        demoSpecs("checkout-7f6b-a", "checkout-7f6b-b", "checkout-7f6b-c"),
		SpecSource:   demoComplete,
		ConfigSource: demoComplete,
		SecretSource: demoComplete,
		ClaimSource:  demoComplete,
		MaxNodes:     demoTopoNodes,
	}
}

func demoBrokenInput(now time.Time) topology.Input {
	in := demoStableInput(now)
	started := now.Add(-demoRolloutAge)
	c := *in.App.Controller
	c.ResourceVersion, c.Generation, c.ObservedGeneration, c.Revision, c.Updated = "42", 42, 42, "42", appdiag.N(1)
	c.Images = []appdiag.Image{{Container: "app", Image: "registry.local/checkout:2.3"}}
	c.Conditions = []appdiag.Condition{{Type: "Progressing", Status: "False", Reason: "ProgressDeadlineExceeded", Message: "ReplicaSet checkout-42 has timed out progressing.", At: now.Add(-4 * time.Minute)}}
	in.App.Controller = &c
	in.App.Target.ResourceVersion = "42"
	in.App.ReplicaSets = append(in.App.ReplicaSets, appdiag.ReplicaSet{Namespace: demoNamespace, Name: "checkout-42", UID: demoUID("checkout-42"), OwnerUID: demoUID(demoApp), Revision: "42", Replicas: appdiag.N(1), Ready: appdiag.N(0)})
	x := demoPod("checkout-9c2d-x", "checkout-42", "False", started)
	x.Containers = []appdiag.Container{{Name: "app", WaitingReason: "CrashLoopBackOff", Restarts: 9, Readiness: true, LastTerminated: &appdiag.Termination{Reason: "Error", ExitCode: 1, FinishedAt: now.Add(-5 * time.Minute)}}}
	in.App.Pods = append(in.App.Pods, x)
	in.Network.Pods.Rows = append(in.Network.Pods.Rows, demoPodRow("checkout-9c2d-x", data.TriFalse))
	in.Specs = append(in.Specs, demoSpecs("checkout-9c2d-x")...)
	return in
}
