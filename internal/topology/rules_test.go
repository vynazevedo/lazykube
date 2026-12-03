package topology

import (
	"fmt"
	"slices"
	"testing"

	"github.com/vynazevedo/lazykube/internal/appdiag"
	"github.com/vynazevedo/lazykube/internal/data"
	"github.com/vynazevedo/lazykube/internal/netpath"
)

func TestReplicaSetCountRule(t *testing.T) {
	n := appdiag.N
	cases := []struct {
		replicas, ready appdiag.Count
		want            appdiag.State
	}{
		{n(3), n(3), appdiag.StateReady},
		{n(3), n(4), appdiag.StateReady},
		{n(3), n(2), appdiag.StateAttention},
		{n(0), n(0), appdiag.StateNotApplicable},
		{n(-1), n(0), appdiag.StateUnknown},
		{n(1), n(-1), appdiag.StateUnknown},
		{appdiag.Count{}, n(1), appdiag.StateUnknown},
		{n(1), appdiag.Count{}, appdiag.StateUnknown},
	}
	for _, c := range cases {
		if got := countState(c.replicas, c.ready); got != c.want {
			t.Errorf("%v/%v: %v", c.ready, c.replicas, got)
		}
	}
}

func TestPodTargetUsesUIDAndPodRoute(t *testing.T) {
	in := healthy()
	twin := pod("checkout-b", "pod-b2", "rs-41", "False")
	in.App.Pods = append(in.App.Pods, twin)
	in.App.Target = appdiag.Target{Kind: appdiag.KindPod, Namespace: "loja", Name: "checkout-b", UID: "pod-b"}
	in.Labels, in.LabelsKnown = nil, false
	g := build(t, in)
	if b := find(t, g, KindPod, "checkout-b"); b.UID != "pod-b" || b.Conflict() || b.State != appdiag.StateReady {
		t.Fatalf("%+v", b)
	}
	if g.Columns[ColumnPods].Rows != 1 {
		t.Fatalf("pod de mesmo nome e outro UID não é o alvo: %v", names(g))
	}
	if svc := find(t, g, KindService, "checkout"); svc.State != appdiag.StateReady {
		t.Fatalf("alvo pod usa as labels do próprio pod no netpath: %+v", svc)
	}
}

func TestControllerWithoutUIDOwnsNothing(t *testing.T) {
	in := healthy()
	c := *in.App.Controller
	c.UID = ""
	in.App.Controller, in.App.Target.UID = &c, ""
	in.App.ReplicaSets[0].OwnerUID = ""
	for i := range in.App.Pods {
		in.App.Pods[i].OwnerUID = ""
	}
	g := build(t, in)
	if slices.ContainsFunc(g.Nodes, func(n Node) bool { return n.Kind == KindPod || n.Kind == KindReplicaSet }) {
		t.Fatalf("dono vazio não associa: %v", names(g))
	}
}

func TestCopiesOutsideTheNamespaceAreIgnored(t *testing.T) {
	in := healthy()
	c := in.App.Pods[0]
	c.Namespace = "outro"
	in.App.Pods = append(in.App.Pods, c)
	r := in.App.ReplicaSets[0]
	r.Namespace = "outro"
	in.App.ReplicaSets = append(in.App.ReplicaSets, r)
	s := in.Specs[0]
	s.Namespace, s.Node = "outro", "node-9"
	in.Specs = append(in.Specs, s)
	g := build(t, in)
	if find(t, g, KindPod, "checkout-a").Conflict() || find(t, g, KindReplicaSet, "checkout-41").Conflict() {
		t.Fatal("cópia em outro namespace não é a mesma identidade da aplicação")
	}
	if slices.ContainsFunc(g.Nodes, func(n Node) bool { return n.Name == "node-9" }) {
		t.Fatalf("%v", names(g))
	}
}

func TestAssociationLooksAtEveryCopy(t *testing.T) {
	in := healthy()
	a := in.App.Pods[0]
	a.OwnerUID, a.ResourceVersion = "rs-other", "1"
	b := in.App.Pods[0]
	b.ResourceVersion = "9"
	in.App.Pods = append(in.App.Pods[1:], a, b)
	n := find(t, build(t, in), KindPod, "checkout-a")
	if !n.Conflict() {
		t.Fatalf("%+v", n)
	}
}

func TestConflictTakesTheWorstCopyWhateverItsPosition(t *testing.T) {
	in := healthy()
	worse := nodeRow("node-1", "n-1", data.TriFalse)
	worse.Ref.ResourceVersion = "9"
	in.Network.Nodes.Rows = append(in.Network.Nodes.Rows, worse)
	if n := find(t, build(t, in), KindNode, "node-1"); n.State != appdiag.StateBroken || n.Text != "2 cópias conflitantes; não Ready" {
		t.Fatalf("%+v", n)
	}
}

func TestServiceWithoutRouteOrSelector(t *testing.T) {
	in := healthy()
	in.LabelsKnown = false
	g := build(t, in)
	svc := find(t, g, KindService, "checkout")
	if svc.State != appdiag.StateUnknown || svc.Text != "rota não avaliada" {
		t.Fatalf("%+v", svc)
	}
	if s := find(t, g, KindEndpointSlice, "checkout-x1"); s.State != appdiag.StateUnknown || s.Coverage != appdiag.CoverageUnknown {
		t.Fatalf("slice sem rota avaliada: %+v", s)
	}
	if e, _ := edge(g, find(t, g, KindIngress, "loja").ID, svc.ID, EdgeRoutes); e.State != appdiag.StateUnknown {
		t.Fatalf("aresta sem rota avaliada: %+v", e)
	}
	in = healthy()
	in.App.NetworkSource = appdiag.Source{Coverage: appdiag.CoveragePartial}
	if svc := find(t, build(t, in), KindService, "checkout"); svc.State != appdiag.StateUnknown || svc.Coverage != appdiag.CoveragePartial {
		t.Fatalf("%+v", svc)
	}
	in = healthy()
	in.Network.Services.Rows = append(in.Network.Services.Rows, data.ResourceRow{Ref: ref("loja", "sem-fatos", "svc-9")})
	if g := build(t, in); !slices.Contains(g.Gaps, "Service sem-fatos sem seletor legível na projeção") {
		t.Fatalf("%v", g.Gaps)
	}
	in = healthy()
	in.Network.Services.State = netpath.SetAbsent
	g = build(t, in)
	if kinds(g, KindService) != 0 || sourceOf(g, KindService).Coverage != appdiag.CoverageNotServed || !held(g) {
		t.Fatalf("Service de conjunto não servido: %v %+v", names(g), g.Sources)
	}
}

func TestSliceWithoutReadyEndpoints(t *testing.T) {
	in := healthy()
	in.Network.Slices.Rows[0] = sliceRow("checkout-x1", "es-1", "checkout", 0)
	g := build(t, in)
	if s := find(t, g, KindEndpointSlice, "checkout-x1"); s.State == appdiag.StateReady || s.State == appdiag.StateUnknown {
		t.Fatalf("%+v", s)
	}
}

func TestIngressBackends(t *testing.T) {
	in := healthy()
	ing := in.Network.Ingresses.Rows[0]
	facts := *ing.Network.Ingress
	facts.Default = &data.IngressBackend{Service: "checkout", PortNumber: 8080}
	facts.Rules = nil
	ing.Network = &data.NetworkFacts{Ingress: &facts}
	res := ingressRow("recurso", "ing-3", "checkout")
	res.Network.Ingress.Rules[0].Paths[0].Backend.Resource = "StorageBucket/static"
	in.Network.Ingresses.Rows = []data.ResourceRow{ing, res}
	g := build(t, in)
	e, ok := edge(g, find(t, g, KindIngress, "loja").ID, find(t, g, KindService, "checkout").ID, EdgeRoutes)
	if !ok || e.Source != "spec.defaultBackend" {
		t.Fatalf("%+v", e)
	}
	if slices.ContainsFunc(g.Nodes, func(n Node) bool { return n.Name == "recurso" }) {
		t.Fatal("backend por recurso não roteia para o Service")
	}
}

func TestHPAAndPDBWithoutCitation(t *testing.T) {
	in := healthy()
	in.App.HPAs[0].UID, in.App.PDBs[0].UID = "", ""
	g := build(t, in)
	if h := find(t, g, KindHPA, "checkout"); h.State != appdiag.StateUnknown {
		t.Fatalf("%+v", h)
	}
	if p := find(t, g, KindPDB, "checkout"); p.State != appdiag.StateUnknown {
		t.Fatalf("%+v", p)
	}
	in = healthy()
	in.App.PDBs[0].Selector = &appdiag.Selector{Expressions: []appdiag.Requirement{{Key: "app", Operator: "Gt", Values: []string{"1"}}}}
	g = build(t, in)
	p := find(t, g, KindPDB, "checkout")
	if e, ok := edge(g, p.ID, find(t, g, KindPod, "checkout-a").ID, EdgeSelects); !ok || e.State != appdiag.StateUnknown {
		t.Fatalf("seletor indeterminado mantém o PDB com aresta indeterminada: %+v %v", e, ok)
	}
}

func TestReferencesPerPodAreCapped(t *testing.T) {
	in := healthy()
	in.Specs = in.Specs[:1]
	for i := range maxReferences + 6 {
		in.Specs[0].ConfigMaps = append(in.Specs[0].ConfigMaps, fmt.Sprintf("cm-%03d", i))
	}
	g := build(t, in)
	count := 0
	for _, n := range g.Nodes {
		if n.Kind == KindConfigMap {
			count++
		}
	}
	if count != maxReferences || !slices.Contains(g.Gaps, "1 specs de pod com referências acima do limite") {
		t.Fatalf("%d ConfigMaps, %v", count, g.Gaps)
	}
}

func TestTruncatedNodeIsNotRead(t *testing.T) {
	in := healthy()
	in.Network.Nodes.Rows[0].Network.Truncated = true
	if n := find(t, build(t, in), KindNode, "node-1"); n.Text != "node fora da projeção" {
		t.Fatalf("%+v", n)
	}
}

func TestGapsAreCapped(t *testing.T) {
	in := healthy()
	for i := range MaxGaps + 5 {
		in.Network.Services.Rows = append(in.Network.Services.Rows, data.ResourceRow{Ref: ref("loja", fmt.Sprintf("s-%02d", i), fmt.Sprintf("u-%02d", i))})
	}
	g := build(t, in)
	if len(g.Gaps) != MaxGaps || !g.Truncated || !slices.IsSorted(g.Gaps) {
		t.Fatalf("%d lacunas", len(g.Gaps))
	}
}

func TestSlicesSitUnderTheirService(t *testing.T) {
	in := healthy()
	in.Network.Services.Rows = append(in.Network.Services.Rows, serviceRow("a-interno", "svc-a", appLabel))
	in.Network.Slices.Rows = append(in.Network.Slices.Rows, sliceRow("a-interno-x", "es-a", "a-interno", 3))
	g := build(t, in)
	var order []string
	for _, n := range g.Nodes {
		if n.Position.Column == ColumnService {
			order = append(order, n.Name)
		}
	}
	if !slices.Equal(order, []string{"a-interno", "a-interno-x", "checkout", "checkout-x1"}) {
		t.Fatalf("%v", order)
	}
}

func TestIngressEdgeStateIsPerBackend(t *testing.T) {
	in := healthy()
	in.Network.Services.Rows = append(in.Network.Services.Rows, serviceRow("a-interno", "svc-a", appLabel))
	in.Network.Slices.Rows = append(in.Network.Slices.Rows, sliceRow("a-interno-x", "es-a", "a-interno", 0))
	ing := in.Network.Ingresses.Rows[0]
	facts := *ing.Network.Ingress
	facts.Rules = []data.IngressRule{{Host: "loja.example.com", Paths: []data.IngressPath{
		{Path: "/checkout", Type: "Prefix", Backend: data.IngressBackend{Service: "checkout", PortNumber: 8080}},
		{Path: "/interno", Type: "Prefix", Backend: data.IngressBackend{Service: "a-interno", PortNumber: 8080}},
	}}}
	ing.Network = &data.NetworkFacts{Ingress: &facts}
	in.Network.Ingresses.Rows[0] = ing
	g := build(t, in)
	from := find(t, g, KindIngress, "loja").ID
	ok, _ := edge(g, from, find(t, g, KindService, "checkout").ID, EdgeRoutes)
	bad, _ := edge(g, from, find(t, g, KindService, "a-interno").ID, EdgeRoutes)
	if ok.State != appdiag.StateReady || bad.State == appdiag.StateReady || bad.State == appdiag.StateUnknown {
		t.Fatalf("%+v %+v", ok, bad)
	}
}

func TestUnreferencedDeniedSourceStillMarksPartial(t *testing.T) {
	in := healthy()
	for i := range in.Specs {
		in.Specs[i].ConfigMaps = nil
	}
	in.ConfigMaps, in.ConfigSource = nil, appdiag.Source{Coverage: appdiag.CoverageDenied}
	if g := build(t, in); !g.Partial {
		t.Fatal("fonte negada deixa o grafo parcial mesmo sem nós dela")
	}
}
