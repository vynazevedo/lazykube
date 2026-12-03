package topology

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/vynazevedo/lazykube/internal/appdiag"
	"github.com/vynazevedo/lazykube/internal/data"
	"github.com/vynazevedo/lazykube/internal/netpath"
)

func TestDemoTopologyStatesAndColumns(t *testing.T) {
	cases := []struct {
		name  string
		in    Input
		graph appdiag.State
		want  map[string]appdiag.State
	}{
		{"estavel", healthy(), appdiag.StateReady, map[string]appdiag.State{
			"Ingress loja": appdiag.StateReady, "Service checkout": appdiag.StateReady, "EndpointSlice checkout-x1": appdiag.StateReady,
			"Deployment checkout": appdiag.StateReady, "HorizontalPodAutoscaler checkout": appdiag.StateReady, "PodDisruptionBudget checkout": appdiag.StateReady,
			"ReplicaSet checkout-41": appdiag.StateReady, "Pod checkout-a": appdiag.StateReady, "Node node-1": appdiag.StateReady,
			"ConfigMap checkout-config": appdiag.StateReady, "Secret checkout-db": appdiag.StateReady, "PersistentVolumeClaim checkout-cache": appdiag.StateReady,
		}},
		{"rollout quebrado", rollout(healthy()), appdiag.StateBroken, map[string]appdiag.State{
			"Deployment checkout": appdiag.StateBroken, "ReplicaSet checkout-41": appdiag.StateReady, "ReplicaSet checkout-42": appdiag.StateBroken,
			"Pod checkout-a": appdiag.StateReady, "Pod checkout-x": appdiag.StateBroken, "Service checkout": appdiag.StateReady,
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			g := build(t, c.in)
			if g.State != c.graph || g.Partial || g.Truncated || len(g.Gaps) > 0 {
				t.Fatalf("grafo %v parcial=%v truncado=%v lacunas=%v", g.State, g.Partial, g.Truncated, g.Gaps)
			}
			for key, st := range c.want {
				kind, name, _ := strings.Cut(key, " ")
				if n := find(t, g, Kind(kind), name); n.State != st || n.Coverage != appdiag.CoverageComplete || n.Conflict() {
					t.Errorf("%s: %+v", key, n)
				}
			}
			if slices.ContainsFunc(g.Nodes, func(n Node) bool { return n.Name == "outro" || n.Name == "blog" || n.Name == "outro-x1" }) {
				t.Fatalf("objeto de outra aplicação: %v", names(g))
			}
			for _, n := range g.Nodes {
				if n.Position.Column != columnOf(n.Kind) {
					t.Fatalf("coluna: %+v", n)
				}
			}
		})
	}
}

func TestDemoTopologyTextAndIdentity(t *testing.T) {
	g := build(t, rollout(healthy()))
	dep := find(t, g, KindDeployment, "checkout")
	if dep.UID != "dep-1" || dep.ResourceVersion != "42" || dep.Generation != appdiag.N(42) || !strings.Contains(dep.Text, "prazo de progresso excedido") || !slices.Contains(dep.Links, appdiag.LinkRollout) {
		t.Fatalf("%+v", dep)
	}
	x := find(t, g, KindPod, "checkout-x")
	if x.Text != "Running · não Ready · CrashLoopBackOff" || !slices.Contains(x.Links, appdiag.LinkPods) || x.Generation.Known {
		t.Fatalf("%+v", x)
	}
	cm := find(t, g, KindConfigMap, "checkout-config")
	if cm.UID != "cm-1" || cm.ResourceVersion != "3" {
		t.Fatalf("%+v", cm)
	}
	if rs := find(t, g, KindReplicaSet, "checkout-42"); rs.Text != "rev 42 · 0/1 prontas" {
		t.Fatalf("%+v", rs)
	}
}

func TestEdgesAreTypedWithEvidenceSource(t *testing.T) {
	g := build(t, rollout(healthy()))
	id := func(k Kind, name string) string { return find(t, g, k, name).ID }
	cases := []struct {
		from, to string
		kind     EdgeKind
		state    appdiag.State
		source   string
	}{
		{id(KindIngress, "loja"), id(KindService, "checkout"), EdgeRoutes, appdiag.StateReady, "spec.rules[].backend"},
		{id(KindService, "checkout"), id(KindEndpointSlice, "checkout-x1"), EdgeRoutes, appdiag.StateReady, "label kubernetes.io/service-name"},
		{id(KindService, "checkout"), id(KindPod, "checkout-a"), EdgeSelects, appdiag.StateReady, "spec.selector"},
		{id(KindService, "checkout"), id(KindPod, "checkout-x"), EdgeSelects, appdiag.StateAttention, "spec.selector"},
		{id(KindDeployment, "checkout"), id(KindReplicaSet, "checkout-42"), EdgeControls, appdiag.StateReady, "ownerReferences.uid"},
		{id(KindReplicaSet, "checkout-42"), id(KindPod, "checkout-x"), EdgeControls, appdiag.StateReady, "ownerReferences.uid"},
		{id(KindPod, "checkout-x"), id(KindNode, "node-2"), EdgeSchedules, appdiag.StateReady, "spec.nodeName"},
		{id(KindPod, "checkout-x"), id(KindConfigMap, "checkout-config"), EdgeMounts, appdiag.StateReady, "spec.volumes ou env"},
		{id(KindPod, "checkout-x"), id(KindSecret, "checkout-db"), EdgeMounts, appdiag.StateReady, "spec.volumes ou env, somente o nome"},
		{id(KindPod, "checkout-x"), id(KindPVC, "checkout-cache"), EdgeMounts, appdiag.StateReady, "spec.volumes[].persistentVolumeClaim"},
		{id(KindHPA, "checkout"), id(KindDeployment, "checkout"), EdgeScales, appdiag.StateReady, "spec.scaleTargetRef"},
		{id(KindPDB, "checkout"), id(KindPod, "checkout-x"), EdgeSelects, appdiag.StateReady, "spec.selector"},
	}
	for _, c := range cases {
		e, ok := edge(g, c.from, c.to, c.kind)
		if !ok || e.State != c.state || e.Source != c.source || e.Conflict {
			t.Errorf("%s -%s-> %s: %+v %v", c.from, c.kind, c.to, e, ok)
		}
	}
	if _, ok := edge(g, id(KindDeployment, "checkout"), id(KindPod, "checkout-a"), EdgeControls); ok {
		t.Fatal("pod controlado pelo ReplicaSet não pode ligar direto ao Deployment")
	}
}

func TestEdgeStatesFollowTheRelation(t *testing.T) {
	in := healthy()
	in.Network.Nodes.Rows[1] = nodeRow("node-2", "n-2", data.TriFalse)
	in.Claims[0].Phase = "Pending"
	in.Network.Pods.Rows[0].Network.Pod.Terminating = true
	g := build(t, in)
	if n := find(t, g, KindNode, "node-2"); n.State != appdiag.StateBroken || n.Text != "não Ready" {
		t.Fatalf("%+v", n)
	}
	if e, _ := edge(g, find(t, g, KindPod, "checkout-b").ID, find(t, g, KindNode, "node-2").ID, EdgeSchedules); e.State != appdiag.StateBroken {
		t.Fatalf("%+v", e)
	}
	if n := find(t, g, KindPVC, "checkout-cache"); n.State != appdiag.StateAttention {
		t.Fatalf("%+v", n)
	}
	a := find(t, g, KindPod, "checkout-a")
	if a.State != appdiag.StateDraining {
		t.Fatalf("%+v", a)
	}
	if e, _ := edge(g, find(t, g, KindService, "checkout").ID, a.ID, EdgeSelects); e.State != appdiag.StateDraining {
		t.Fatalf("%+v", e)
	}
	in.Claims[0].Phase = "Lost"
	if n := find(t, build(t, in), KindPVC, "checkout-cache"); n.State != appdiag.StateBroken {
		t.Fatalf("%+v", n)
	}
	in.Claims[0].Phase = ""
	if n := find(t, build(t, in), KindPVC, "checkout-cache"); n.State != appdiag.StateUnknown || n.Text != "fase não lida" {
		t.Fatalf("%+v", n)
	}
}

func TestAssociationIsByUIDAndNamespaceNeverByName(t *testing.T) {
	in := healthy()
	foreign := pod("checkout-a-extra", "pod-f", "rs-other", "True")
	otherNS := pod("checkout-d", "pod-n", "rs-41", "True")
	otherNS.Namespace = "outro"
	noOwner := pod("checkout-e", "pod-e", "", "True")
	sameName := pod("checkout-a", "pod-z", "rs-other", "False")
	in.App.Pods = append(in.App.Pods, foreign, otherNS, noOwner, sameName)
	in.App.ReplicaSets = append(in.App.ReplicaSets,
		appdiag.ReplicaSet{Namespace: "loja", Name: "checkout-41-copia", UID: "rs-other", OwnerUID: "dep-2", Replicas: appdiag.N(1), Ready: appdiag.N(1)},
		appdiag.ReplicaSet{Namespace: "outro", Name: "checkout-41", UID: "rs-ns", OwnerUID: "dep-1", Replicas: appdiag.N(1), Ready: appdiag.N(1)})
	in.App.HPAs = append(in.App.HPAs, appdiag.HPA{Name: "checkout-v2", UID: "hpa-2", TargetKind: "Deployment", TargetName: "checkout-v2"})
	in.App.PDBs = append(in.App.PDBs, appdiag.PDB{Name: "checkout-pdb", UID: "pdb-2", Selector: &appdiag.Selector{MatchLabels: map[string]string{"app": "checkout-v2"}}})
	in.Network.Services.Rows = append(in.Network.Services.Rows, data.ResourceRow{Ref: ref("outro", "checkout", "svc-ns"), Network: serviceRow("checkout", "svc-ns", appLabel).Network})
	in.Network.Pods.Rows = append(in.Network.Pods.Rows, data.ResourceRow{Ref: ref("loja", "checkout-a", "pod-z"), Network: &data.NetworkFacts{Pod: &data.PodFacts{Labels: data.Labels{{Key: "app", Value: "outro"}}, Ready: data.TriTrue}}})
	in.Specs = append(in.Specs, PodSpec{Namespace: "loja", Name: "checkout-a", UID: "pod-z", Node: "node-9", ConfigMaps: []string{"segredo-alheio"}})
	g := build(t, in)
	for _, n := range g.Nodes {
		switch {
		case n.Kind == KindNode && n.Namespace != "":
			t.Fatalf("node com namespace: %+v", n)
		case n.Kind != KindNode && n.Namespace != "loja":
			t.Fatalf("outro namespace: %+v", n)
		case slices.Contains([]string{"pod-f", "pod-n", "pod-e", "pod-z", "rs-other", "rs-ns", "hpa-2", "pdb-2", "svc-ns"}, n.UID):
			t.Fatalf("associado sem UID do dono: %+v", n)
		case n.Name == "node-9" || n.Name == "segredo-alheio":
			t.Fatalf("spec de pod alheio: %+v", n)
		}
	}
	if a := find(t, g, KindPod, "checkout-a"); a.UID != "pod-a" || a.Conflict() {
		t.Fatalf("pod de mesmo nome e UID diferente virou cópia: %+v", a)
	}
}

func TestReferencedObjectsResolveInsideTheNamespace(t *testing.T) {
	in := healthy()
	in.ConfigMaps = in.ConfigMaps[1:]
	g := build(t, in)
	cm := find(t, g, KindConfigMap, "checkout-config")
	if cm.State != appdiag.StateBroken || cm.Text != "não encontrado no namespace" || cm.UID != "" {
		t.Fatalf("ConfigMap de outro namespace não pode resolver a referência: %+v", cm)
	}
	if e, _ := edge(g, find(t, g, KindPod, "checkout-a").ID, cm.ID, EdgeMounts); e.State != appdiag.StateBroken {
		t.Fatalf("%+v", e)
	}
}

func TestCoverageStatesStayDistinct(t *testing.T) {
	cases := []struct {
		name  string
		edit  func(*Input)
		kind  Kind
		node  string
		state appdiag.State
		cov   appdiag.Coverage
	}{
		{"node negado", func(in *Input) { in.Network.Nodes = netpath.Set{State: netpath.SetDenied} }, KindNode, "node-1", appdiag.StateUnknown, appdiag.CoverageDenied},
		{"node desconhecido", func(in *Input) { in.Network.Nodes = netpath.Set{State: netpath.SetUnknown} }, KindNode, "node-1", appdiag.StateUnknown, appdiag.CoverageUnknown},
		{"node ausente da lista completa", func(in *Input) { in.Network.Nodes.Rows = in.Network.Nodes.Rows[1:] }, KindNode, "node-1", appdiag.StateBroken, appdiag.CoverageComplete},
		{"configmap negado", func(in *Input) {
			in.ConfigMaps, in.ConfigSource = nil, appdiag.Source{Coverage: appdiag.CoverageDenied}
		}, KindConfigMap, "checkout-config", appdiag.StateUnknown, appdiag.CoverageDenied},
		{"secret nao servido", func(in *Input) {
			in.Secrets, in.SecretSource = nil, appdiag.Source{Coverage: appdiag.CoverageNotServed}
		}, KindSecret, "checkout-db", appdiag.StateUnknown, appdiag.CoverageNotServed},
		{"pvc parcial presente", func(in *Input) { in.ClaimSource = appdiag.Source{Coverage: appdiag.CoveragePartial} }, KindPVC, "checkout-cache", appdiag.StateUnknown, appdiag.CoveragePartial},
		{"pods coletando", func(in *Input) { in.App.PodSource = appdiag.Source{Coverage: appdiag.CoverageCollecting} }, KindPod, "checkout-a", appdiag.StateUnknown, appdiag.CoverageCollecting},
		{"services parciais atuais", func(in *Input) {
			in.Network.Services = netpath.Set{State: netpath.SetUnknown, Current: true, Rows: in.Network.Services.Rows}
		}, KindService, "checkout", appdiag.StateUnknown, appdiag.CoverageUnknown},
		{"node truncado", func(in *Input) { in.Network.Nodes.Rows[0].Network.Truncated = true }, KindNode, "node-1", appdiag.StateUnknown, appdiag.CoveragePartial},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			in := healthy()
			c.edit(&in)
			g := build(t, in)
			n := find(t, g, c.kind, c.node)
			if n.State != c.state || n.Coverage != c.cov || g.Partial != (c.cov != appdiag.CoverageComplete) {
				t.Fatalf("%+v parcial=%v", n, g.Partial)
			}
		})
	}
}

func TestUnreadableSliceBecomesAGap(t *testing.T) {
	in := healthy()
	in.Network.Slices.Rows[0].Network.Truncated = true
	g := build(t, in)
	if !slices.Contains(g.Gaps, "EndpointSlice checkout-x1 fora da projeção") || !g.Partial || slices.ContainsFunc(g.Nodes, func(n Node) bool { return n.Kind == KindEndpointSlice }) {
		t.Fatalf("%v %v", g.Gaps, names(g))
	}
}

func TestSourcesDistinguishEmptyFromUnread(t *testing.T) {
	in := healthy()
	in.App.HPAs, in.App.PDBs = nil, nil
	in.App.PDBSource = appdiag.Source{Coverage: appdiag.CoverageDenied}
	g := build(t, in)
	src := map[Kind]SourceCoverage{}
	for _, s := range g.Sources {
		src[s.Kind] = s
	}
	if s := src[KindHPA]; !s.Empty() || s.Count != 0 {
		t.Fatalf("HPA lido e vazio: %+v", s)
	}
	if s := src[KindPDB]; s.Empty() || s.Coverage != appdiag.CoverageDenied {
		t.Fatalf("PDB negado não é vazio: %+v", s)
	}
	if s := src[KindPod]; s.Empty() || s.Count != 3 {
		t.Fatalf("%+v", s)
	}
	if !g.Partial {
		t.Fatal("fonte negada deixa o grafo parcial")
	}
	if !slices.IsSortedFunc(g.Sources, func(a, b SourceCoverage) int { return kindRank(a.Kind) - kindRank(b.Kind) }) {
		t.Fatalf("%+v", g.Sources)
	}
}

func TestConflictingCopiesAreNeverReady(t *testing.T) {
	cases := []struct {
		name string
		edit func(*Input)
		kind Kind
		node string
	}{
		{"pod", func(in *Input) {
			c := in.App.Pods[0]
			c.ResourceVersion = "8"
			in.App.Pods = append(in.App.Pods, c)
		}, KindPod, "checkout-a"},
		{"replicaset", func(in *Input) {
			c := in.App.ReplicaSets[0]
			c.Revision = "40"
			in.App.ReplicaSets = append(in.App.ReplicaSets, c)
		}, KindReplicaSet, "checkout-41"},
		{"service", func(in *Input) {
			c := serviceRow("checkout", "svc-1", appLabel)
			c.Ref.ResourceVersion = "2"
			in.Network.Services.Rows = append(in.Network.Services.Rows, c)
		}, KindService, "checkout"},
		{"node", func(in *Input) {
			c := nodeRow("node-1", "n-1", data.TriTrue)
			c.Ref.ResourceVersion = "9"
			in.Network.Nodes.Rows = append(in.Network.Nodes.Rows, c)
		}, KindNode, "node-1"},
		{"configmap", func(in *Input) {
			in.ConfigMaps = append(in.ConfigMaps, Object{Namespace: "loja", Name: "checkout-config", UID: "cm-2", ResourceVersion: "4"})
		}, KindConfigMap, "checkout-config"},
		{"hpa", func(in *Input) {
			c := in.App.HPAs[0]
			c.Current = appdiag.N(4)
			in.App.HPAs = append(in.App.HPAs, c)
		}, KindHPA, "checkout"},
		{"pdb", func(in *Input) {
			c := in.App.PDBs[0]
			c.CurrentHealthy = appdiag.N(2)
			in.App.PDBs = append(in.App.PDBs, c)
		}, KindPDB, "checkout"},
		{"spec do pod", func(in *Input) {
			c := in.Specs[0]
			c.Node = "node-2"
			in.Specs = append(in.Specs, c)
		}, KindPod, "checkout-a"},
		{"slice", func(in *Input) {
			c := sliceRow("checkout-x1", "es-1", "checkout", 2)
			in.Network.Slices.Rows = append(in.Network.Slices.Rows, c)
		}, KindEndpointSlice, "checkout-x1"},
		{"ingress", func(in *Input) {
			c := ingressRow("loja", "ing-1", "checkout")
			c.Ref.ResourceVersion = "5"
			in.Network.Ingresses.Rows = append(in.Network.Ingresses.Rows, c)
		}, KindIngress, "loja"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			in := healthy()
			c.edit(&in)
			g := build(t, in)
			n := find(t, g, c.kind, c.node)
			if !n.Conflict() || n.State == appdiag.StateReady || n.Coverage == appdiag.CoverageComplete || !strings.HasPrefix(n.Text, "2 cópias conflitantes") || !g.Partial {
				t.Fatalf("%+v", n)
			}
			for _, e := range g.Edges {
				if (e.From == n.ID || e.To == n.ID) && (!e.Conflict || e.State == appdiag.StateReady) {
					t.Fatalf("aresta de cópia conflitante pronta: %+v", e)
				}
			}
		})
	}
}

func TestIdenticalCopiesCountOnce(t *testing.T) {
	in := healthy()
	in.App.Pods = append(in.App.Pods, in.App.Pods...)
	in.App.ReplicaSets = append(in.App.ReplicaSets, in.App.ReplicaSets...)
	in.Network.Services.Rows = append(in.Network.Services.Rows, in.Network.Services.Rows...)
	in.Network.Nodes.Rows = append(in.Network.Nodes.Rows, in.Network.Nodes.Rows...)
	in.Specs = append(in.Specs, in.Specs...)
	in.ConfigMaps = append(in.ConfigMaps, in.ConfigMaps...)
	want := build(t, healthy())
	if got := build(t, in); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("cópias idênticas mudaram o grafo:\n%v\n%v", got, want)
	}
}

func TestPodTargetAndMissingController(t *testing.T) {
	in := healthy()
	in.App.Target = appdiag.Target{Kind: appdiag.KindPod, Namespace: "loja", Name: "checkout-b", UID: "pod-b"}
	in.Labels, in.LabelsKnown = nil, false
	g := build(t, in)
	pods := 0
	for _, n := range g.Nodes {
		if n.Kind == KindPod {
			pods++
		}
		if n.Kind == KindDeployment || n.Kind == KindReplicaSet {
			t.Fatalf("alvo pod não mostra donos: %+v", n)
		}
	}
	if pods != 1 || find(t, g, KindPod, "checkout-b").State != appdiag.StateReady {
		t.Fatalf("%v", names(g))
	}
	in = healthy()
	in.App.Controller = nil
	g = build(t, in)
	if dep := find(t, g, KindDeployment, "checkout"); dep.State != appdiag.StateUnknown || dep.UID != "dep-1" || dep.Text != "controlador não lido" || !slices.Contains(g.Gaps, "controlador não lido ou de outra identidade") {
		t.Fatalf("%+v %v", dep, g.Gaps)
	}
	in = healthy()
	c := *in.App.Controller
	c.UID = "dep-outro"
	in.App.Controller = &c
	if dep := find(t, build(t, in), KindDeployment, "checkout"); dep.UID != "dep-1" || dep.State != appdiag.StateUnknown {
		t.Fatalf("controlador de outra identidade: %+v", dep)
	}
}

func TestStatefulSetPodsHangFromTheController(t *testing.T) {
	in := healthy()
	c := *in.App.Controller
	c.Kind = appdiag.KindStatefulSet
	in.App.Controller, in.App.Target.Kind = &c, appdiag.KindStatefulSet
	in.App.HPAs[0].TargetKind = "StatefulSet"
	for i := range in.App.Pods {
		in.App.Pods[i].OwnerUID = "dep-1"
	}
	g := build(t, in)
	ss := find(t, g, KindStatefulSet, "checkout")
	if _, ok := edge(g, ss.ID, find(t, g, KindPod, "checkout-a").ID, EdgeControls); !ok {
		t.Fatalf("%v", g.Edges)
	}
	if slices.ContainsFunc(g.Nodes, func(n Node) bool { return n.Kind == KindReplicaSet }) || slices.ContainsFunc(g.Sources, func(s SourceCoverage) bool { return s.Kind == KindReplicaSet }) {
		t.Fatal("StatefulSet sem ReplicaSet")
	}
	if _, ok := edge(g, find(t, g, KindHPA, "checkout").ID, ss.ID, EdgeScales); !ok {
		t.Fatal("HPA escala o StatefulSet")
	}
}

func TestTextFromTheClusterIsSanitized(t *testing.T) {
	in := healthy()
	evil := "x\x1b[2J\u202e\nfim"
	in.App.Pods[0].Phase = evil
	in.App.Pods[0].Name = "checkout-a" + evil
	in.Network.Pods.Rows[0].Ref.Name = in.App.Pods[0].Name
	in.Specs[0].ConfigMaps = []string{"cm" + evil}
	in.Network.Services.Rows[0].Ref.Name = "svc" + evil
	g := build(t, in)
	check := func(s string) {
		if strings.ContainsAny(s, "\x1b\n\u202e") {
			t.Fatalf("texto não sanitizado: %q", s)
		}
	}
	for _, n := range g.Nodes {
		check(n.Name)
		check(n.Text)
		check(n.Namespace)
		check(n.UID)
		for _, r := range n.ID {
			if r > 0x7e || r < 0x20 {
				t.Fatalf("ID fora de ASCII imprimível: %q", n.ID)
			}
		}
	}
	for _, e := range g.Edges {
		check(e.Source)
	}
	for _, gap := range g.Gaps {
		check(gap)
	}
}

func TestSecretsCarryOnlyNames(t *testing.T) {
	g := build(t, healthy())
	s := find(t, g, KindSecret, "checkout-db")
	if s.Text != "presente" || s.UID != "sec-1" {
		t.Fatalf("%+v", s)
	}
}

func TestCanceledContextStops(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := Build(ctx, healthy(), now); !errors.Is(err, context.Canceled) {
		t.Fatalf("%v", err)
	}
}

func TestLayoutIsCompactAndFollowsParents(t *testing.T) {
	in := rollout(healthy())
	g := build(t, in)
	rows := map[Column][]int{}
	for _, n := range g.Nodes {
		rows[n.Position.Column] = append(rows[n.Position.Column], n.Position.Row)
	}
	for c, rs := range rows {
		for i, r := range rs {
			if r != i {
				t.Fatalf("coluna %v com linhas %v", c, rs)
			}
		}
	}
	for _, info := range g.Columns {
		if info.Rows != len(rows[info.Column]) || info.Label != info.Column.String() {
			t.Fatalf("%+v", info)
		}
	}
	if len(g.Columns) != int(ColumnConfig)+1 {
		t.Fatalf("%+v", g.Columns)
	}
	if find(t, g, KindPod, "checkout-x").Position.Row != 3 || find(t, g, KindReplicaSet, "checkout-42").Position.Row != 1 || find(t, g, KindEndpointSlice, "checkout-x1").Position.Row != 1 {
		t.Fatalf("%v", names(g))
	}
	in.App.ReplicaSets[0].Name, in.App.ReplicaSets[1].Name = "checkout-b", "checkout-a"
	g = build(t, in)
	if find(t, g, KindPod, "checkout-x").Position.Row != 0 {
		t.Fatalf("pods seguem a linha do ReplicaSet dono: %v", names(g))
	}
	if find(t, g, KindDeployment, "checkout").Position.Row != 0 || find(t, g, KindPDB, "checkout").Position.Row != 2 {
		t.Fatalf("%v", names(g))
	}
}

func TestOnlyTheTargetNamespaceCountsForCoverage(t *testing.T) {
	in := healthy()
	far := podRow("longe", "pod-longe", data.TriTrue)
	far.Ref.Namespace, far.Network.Truncated = "outro", true
	in.Network.Pods.Rows = append(in.Network.Pods.Rows, far)
	if g := build(t, in); g.Partial {
		t.Fatalf("linha truncada de outro namespace não afeta a aplicação: %v", g.Gaps)
	}
	near := podRow("perto", "pod-perto", data.TriTrue)
	near.Network.Truncated = true
	in.Network.Pods.Rows = append(in.Network.Pods.Rows, near)
	if g := build(t, in); !g.Partial {
		t.Fatal("linha truncada no namespace da aplicação deixa a rede parcial")
	}
}
