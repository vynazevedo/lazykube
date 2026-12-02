package appdiag

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"reflect"
	"testing"

	"github.com/vynazevedo/lazykube/internal/netpath"
)

func busy() Input {
	in := healthy()
	in.Controller.Available = N(1)
	in.Controller.Images = []Image{{Container: "sidecar", Image: "proxy:2"}, {Container: "api", Image: "api:v2"}}
	in.Controller.Conditions = []Condition{{Type: "Progressing", Status: condFalse, Reason: "ProgressDeadlineExceeded", At: at(8, 0)}}
	prev := *in.Controller
	prev.Images = []Image{{Container: "api", Image: "api:v1"}, {Container: "sidecar", Image: "proxy:1"}}
	in.Previous = &prev
	for i := range 6 {
		p := readyPod(fmt.Sprintf("api-%02d", i))
		p.Containers = append(p.Containers, Container{Name: "sidecar", Readiness: true, RestartsAtStart: N(0)})
		if i%2 == 0 {
			p.Ready = condFalse
			in.Events = append(in.Events, warning(fmt.Sprintf("ev-%d", i), p.UID, "Unhealthy", "Readiness probe failed: 503", at(4, i%3)))
		}
		if i == 5 {
			p.Containers[0].LastTerminated = &Termination{Reason: "OOMKilled", ExitCode: 137, FinishedAt: at(2, 0)}
		}
		in.Pods = append(in.Pods, p)
	}
	in.Events = append(in.Events, warning("ev-same-time", "uid-api-01", "Unhealthy", "Liveness probe failed", at(4, 0)))
	in.ReplicaSets = append(in.ReplicaSets, ReplicaSet{Namespace: "apps", Name: "api-4", UID: "rs-4", OwnerUID: "dep-1", Revision: "4", Replicas: N(0), Ready: N(0)})
	in.HPAs = []HPA{
		{Name: "web", UID: "hpa-2", TargetKind: "Deployment", TargetName: "web", Current: N(1)},
		{Name: "api", UID: "hpa-1", TargetKind: "Deployment", TargetName: "api", Min: N(1), Max: N(5), Current: N(5), Desired: N(5)},
	}
	in.PDBs = []PDB{
		{Name: "web", UID: "pdb-2", Selector: &Selector{MatchLabels: map[string]string{"app": "web"}}, DisruptionsAllowed: N(1)},
		{Name: "api", UID: "pdb-1", Selector: &Selector{MatchLabels: map[string]string{"app": "api", "tier": "be"}}, DisruptionsAllowed: N(0)},
	}
	for i := range in.Pods {
		in.Pods[i].Labels = map[string]string{"app": "api", "tier": "be"}
	}
	in.Quotas = []Quota{{Name: "b", UID: "q-2", Hard: map[string]string{"pods": "9", "cpu": "4"}, Used: map[string]string{"cpu": "4", "pods": "3"}}, {Name: "a", UID: "q-1", Hard: map[string]string{"pods": "10"}, Used: map[string]string{"pods": "10"}}}
	in.Limits = []LimitRange{{Name: "z", UID: "lr-2"}, {Name: "a", UID: "lr-1"}}
	in.Network = &netpath.Report{Routes: []netpath.Route{
		route("Ingress apps/api z.example.com /", netpath.StatusBroken, netpath.StepService, "x"),
		okRoute("Ingress apps/api a.example.com /"),
		route("Ingress apps/api m.example.com /", netpath.StatusDraining, netpath.StepEndpoints, "1 em drenagem"),
	}}
	return in
}

func shuffled(rng *rand.Rand, in Input) Input {
	mix := func(n int, swap func(i, j int)) { rng.Shuffle(n, swap) }
	in.Pods = append([]Pod(nil), in.Pods...)
	mix(len(in.Pods), func(i, j int) { in.Pods[i], in.Pods[j] = in.Pods[j], in.Pods[i] })
	for i := range in.Pods {
		cs := append([]Container(nil), in.Pods[i].Containers...)
		mix(len(cs), func(a, b int) { cs[a], cs[b] = cs[b], cs[a] })
		in.Pods[i].Containers = cs
	}
	in.Events = append([]Event(nil), in.Events...)
	mix(len(in.Events), func(i, j int) { in.Events[i], in.Events[j] = in.Events[j], in.Events[i] })
	in.ReplicaSets = append([]ReplicaSet(nil), in.ReplicaSets...)
	mix(len(in.ReplicaSets), func(i, j int) { in.ReplicaSets[i], in.ReplicaSets[j] = in.ReplicaSets[j], in.ReplicaSets[i] })
	in.HPAs = append([]HPA(nil), in.HPAs...)
	mix(len(in.HPAs), func(i, j int) { in.HPAs[i], in.HPAs[j] = in.HPAs[j], in.HPAs[i] })
	in.PDBs = append([]PDB(nil), in.PDBs...)
	mix(len(in.PDBs), func(i, j int) { in.PDBs[i], in.PDBs[j] = in.PDBs[j], in.PDBs[i] })
	in.Quotas = append([]Quota(nil), in.Quotas...)
	mix(len(in.Quotas), func(i, j int) { in.Quotas[i], in.Quotas[j] = in.Quotas[j], in.Quotas[i] })
	in.Limits = append([]LimitRange(nil), in.Limits...)
	mix(len(in.Limits), func(i, j int) { in.Limits[i], in.Limits[j] = in.Limits[j], in.Limits[i] })
	c := *in.Controller
	c.Images = append([]Image(nil), c.Images...)
	mix(len(c.Images), func(i, j int) { c.Images[i], c.Images[j] = c.Images[j], c.Images[i] })
	in.Controller = &c
	net := *in.Network
	net.Routes = append([]netpath.Route(nil), net.Routes...)
	mix(len(net.Routes), func(i, j int) { net.Routes[i], net.Routes[j] = net.Routes[j], net.Routes[i] })
	in.Network = &net
	return in
}

func TestPermutedFixturesProduceTheSameReport(t *testing.T) {
	want := analyze(t, busy())
	if want.First != LinkProbes || len(want.Routes) != 3 {
		t.Fatalf("fixture sem sinais suficientes: %+v", want)
	}
	rng := rand.New(rand.NewPCG(7, 11))
	for i := range 300 {
		got := analyze(t, shuffled(rng, busy()))
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("permutação %d mudou o relatório:\n%+v\nquero\n%+v", i, got, want)
		}
	}
}

func TestAnalyzeDoesNotReorderTheCallerInput(t *testing.T) {
	in := shuffled(rand.New(rand.NewPCG(1, 2)), busy())
	before := fmt.Sprintf("%v", in.Pods) + fmt.Sprintf("%v", in.Events) + fmt.Sprintf("%v", in.Controller.Images)
	analyze(t, in)
	after := fmt.Sprintf("%v", in.Pods) + fmt.Sprintf("%v", in.Events) + fmt.Sprintf("%v", in.Controller.Images)
	if before != after {
		t.Fatal("Analyze alterou a ordem da entrada do chamador")
	}
}

func TestCanceledAnalysisReturnsNoReport(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	r, err := Analyze(ctx, busy(), at(10, 0))
	if !errors.Is(err, context.Canceled) || !reflect.DeepEqual(r, Report{}) {
		t.Fatalf("cancelado: %v %+v", err, r)
	}
}
