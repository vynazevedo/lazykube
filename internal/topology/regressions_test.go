package topology

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"math/rand/v2"
	"reflect"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/vynazevedo/lazykube/internal/appdiag"
	"github.com/vynazevedo/lazykube/internal/data"
	"github.com/vynazevedo/lazykube/internal/netpath"
)

func TestTargetWithoutMatchingIdentityAssociatesNothing(t *testing.T) {
	cases := map[string]func(*Input){
		"alvo sem UID com controlador de outro nome": func(in *Input) {
			in.App.Target.UID = ""
			c := *in.App.Controller
			c.Name, c.UID = "outro", "dep-outro"
			in.App.Controller = &c
			in.App.Pods[0].OwnerUID = "dep-outro"
		},
		"alvo sem UID com controlador de mesmo nome": func(in *Input) { in.App.Target.UID = "" },
		"controlador sem UID":                        func(in *Input) { c := *in.App.Controller; c.UID = ""; in.App.Controller = &c },
		"nome divergente":                            func(in *Input) { c := *in.App.Controller; c.Name = "outro"; in.App.Controller = &c },
		"tipo divergente":                            func(in *Input) { c := *in.App.Controller; c.Kind = appdiag.KindStatefulSet; in.App.Controller = &c },
		"namespace divergente":                       func(in *Input) { c := *in.App.Controller; c.Namespace = "outro"; in.App.Controller = &c },
		"UID trocado":                                func(in *Input) { c := *in.App.Controller; c.UID = "dep-2"; in.App.Controller = &c },
		"controlador ausente":                        func(in *Input) { in.App.Controller = nil },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			in := healthy()
			mutate(&in)
			g := build(t, in)
			for _, n := range g.Nodes {
				if n.Kind != KindDeployment && n.Kind != KindIngress && n.Kind != KindService && n.Kind != KindEndpointSlice {
					t.Fatalf("%s %s associado sem identidade do alvo: %v", n.Kind, n.Name, names(g))
				}
				if n.Kind == KindDeployment && (n.Name != "checkout" || n.State != appdiag.StateUnknown || n.UID != in.App.Target.UID) {
					t.Fatalf("placeholder errado: %+v", n)
				}
			}
			if !g.Partial || len(g.Gaps) == 0 {
				t.Fatalf("sem parcial ou lacuna: %+v", g.Gaps)
			}
		})
	}
}

func TestPodTargetNeedsUID(t *testing.T) {
	in := healthy()
	in.App.Target = appdiag.Target{Kind: appdiag.KindPod, Namespace: "loja", Name: "checkout-a"}
	g := build(t, in)
	p := find(t, g, KindPod, "checkout-a")
	if p.UID != "" || p.State != appdiag.StateUnknown || len(g.Nodes) != 1 || !slices.Contains(g.Gaps, "alvo sem UID; nenhum objeto é associado") || !g.Partial {
		t.Fatalf("%+v %v", p, g.Gaps)
	}
	in.App.Target.UID = "pod-inexistente"
	g = build(t, in)
	if p := find(t, g, KindPod, "checkout-a"); p.UID != "pod-inexistente" || p.State != appdiag.StateUnknown || len(g.Nodes) != 1 || !slices.Contains(g.Gaps, "pod alvo não lido") {
		t.Fatalf("%+v %v", p, g.Gaps)
	}
}

func TestNodeIDIsInjective(t *testing.T) {
	long := strings.Repeat("a", 520)
	pairs := [][2]string{
		{"id\nx", "id x"},
		{long + "1", long + "2"},
		{"a|b", "a\"|\"b"},
		{"\u202e", ""},
		{"x\x1b[2J", "x"},
		{"é", "é"},
		{"\xff", "�"},
	}
	for _, p := range pairs {
		a, b := nodeID(KindPod, "ns", identity(p[0], "ns", "a")), nodeID(KindPod, "ns", identity(p[1], "ns", "a"))
		if a == b {
			t.Fatalf("UIDs %q e %q colidem em %q", p[0], p[1], a)
		}
	}
	if nodeID(KindPod, "a|b", "c") == nodeID(KindPod, "a", "b|c") || nodeID(Kind("grupo"), "", "Pod") == groupID(KindPod) || strings.HasPrefix(nodeID(Kind("grupo"), "", ""), "grupo|") {
		t.Fatal("delimitador ou grupo colidem")
	}
	for _, p := range pairs {
		k, ns, ident := Kind("Pod|"+p[0]), p[1], identity(p[0], p[1], "n")
		parts := splitID(t, nodeID(k, ns, ident))
		if parts[0] != string(k) || parts[1] != ns || parts[2] != ident {
			t.Fatalf("ID não reversível: %q", parts)
		}
	}
}

func splitID(t *testing.T, id string) []string {
	t.Helper()
	var out []string
	for len(id) > 0 {
		q, err := strconv.QuotedPrefix(id)
		if err != nil {
			t.Fatalf("%q: %v", id, err)
		}
		v, _ := strconv.Unquote(q)
		out = append(out, v)
		id = strings.TrimPrefix(id[len(q):], "|")
	}
	return out
}

func TestIdentityOutsideContractIsRejectedAndMarked(t *testing.T) {
	for name, mutate := range map[string]func(*Input){
		"UID com quebra":        func(in *Input) { in.App.Pods[0].UID = "pod-a\nx" },
		"UID longo":             func(in *Input) { in.App.Pods[0].UID = strings.Repeat("u", maxUID+1) },
		"nome com barra":        func(in *Input) { in.App.Pods[0].Name = "a/b" },
		"versão de linha":       func(in *Input) { in.Network.Services.Rows[0].Ref.ResourceVersion = "1\n2" },
		"nome vazio":            func(in *Input) { in.App.Pods[0].Name = "" },
		"node de spec com bidi": func(in *Input) { in.Specs[0].Node = "node\u202e1" },
		"nome longo":            func(in *Input) { in.App.Pods[0].Name = strings.Repeat("n", maxName+1) },
		"node com namespace":    func(in *Input) { in.Network.Nodes.Rows[0].Ref.Namespace = "loja" },
		"service com dois pontos": func(in *Input) {
			in.Network.Services.Rows = append(in.Network.Services.Rows, serviceRow("checkout:8080", "svc-9", appLabel))
		},
		"nome com bidi":     func(in *Input) { in.Network.Services.Rows[0].Ref.Name = "check\u202eout" },
		"dono com controle": func(in *Input) { in.App.Pods[0].OwnerUID = "rs-41\x00" },
		"secret com espaço": func(in *Input) { in.Secrets[0].Name = "checkout db" },
		"node com bidi":     func(in *Input) { in.Network.Nodes.Rows[0].Ref.Name = "node\u202e1" },
		"ref de pod":        func(in *Input) { in.Specs[0].Secrets = append(in.Specs[0].Secrets, "x\ny") },
	} {
		t.Run(name, func(t *testing.T) {
			in := healthy()
			mutate(&in)
			g := build(t, in)
			if !g.Partial {
				t.Fatalf("entrada fora do contrato sem parcial: %v", g.Gaps)
			}
			for _, n := range g.Nodes {
				if strings.ContainsAny(n.UID+n.Name, "\n\x00\u202e") || n.UID == strings.Repeat("u", maxUID+1) {
					t.Fatalf("identidade rejeitada virou nó: %+v", n)
				}
			}
		})
	}
	in := healthy()
	in.App.Pods[0].UID = "pod-a\nx"
	g := build(t, in)
	if !slices.Contains(g.Gaps, "1 pods fora do contrato de identidade ou tamanho ignorados") {
		t.Fatal(g.Gaps)
	}
}

func TestLongValidUIDsStayDistinct(t *testing.T) {
	in := healthy()
	a, b := strings.Repeat("u", maxUID-1)+"1", strings.Repeat("u", maxUID-1)+"2"
	in.App.Pods[0].UID, in.App.Pods[1].UID = a, b
	in.Specs[0].UID, in.Specs[1].UID = a, b
	g := build(t, in)
	if x, y := find(t, g, KindPod, "checkout-a"), find(t, g, KindPod, "checkout-b"); x.ID == y.ID || x.UID != a || y.UID != b || x.Conflict() || y.Conflict() {
		t.Fatalf("%+v %+v", x, y)
	}
}

func TestGroupedConflictKeepsConflictOnEdges(t *testing.T) {
	full := appdiag.CoverageComplete
	nodes := []Node{{ID: "svc", Kind: KindService, Name: "svc", State: appdiag.StateReady, Coverage: full}, {ID: "pod", Kind: KindPod, Name: "pod", Copies: 2, State: appdiag.StateUnknown, Coverage: full}, {ID: "pod2", Kind: KindPod, Name: "pod2", State: appdiag.StateReady, Coverage: full}}
	kept, moved := capNodes(slices.Clone(nodes), 2)
	idx := map[string]Node{}
	for _, n := range kept {
		idx[n.ID] = n
	}
	if g := idx[groupID(KindPod)]; !g.Conflict() || g.Conflicts != 1 || g.State == appdiag.StateReady || g.Coverage == appdiag.CoverageComplete {
		t.Fatalf("grupo perdeu o conflito: %+v", g)
	}
	b := &builder{ctx: context.Background(), edges: map[edgeKey]*edgeAcc{
		{from: "svc", to: "pod", kind: EdgeSelects}:  {state: appdiag.StateReady, sources: []string{"spec.selector"}},
		{from: "svc", to: "pod2", kind: EdgeSelects}: {state: appdiag.StateReady, sources: []string{"spec.selector"}},
	}}
	edges, _ := b.finalEdges(idx, moved)
	if len(edges) != 1 || !edges[0].Conflict || edges[0].State == appdiag.StateReady {
		t.Fatalf("aresta para grupo com conflito: %+v", edges)
	}
}

func TestConflictSurvivesEveryLimit(t *testing.T) {
	in := large(60)
	dup := in.App.Pods[10]
	dup.ResourceVersion = "99"
	in.App.Pods = append(in.App.Pods, dup)
	for limit := 1; limit <= 90; limit++ {
		in.MaxNodes = limit
		g := build(t, in)
		byID := map[string]Node{}
		conflicts := 0
		for _, n := range g.Nodes {
			byID[n.ID] = n
			if n.Conflict() {
				conflicts++
			}
		}
		if conflicts == 0 {
			t.Fatalf("limite %d: conflito sumiu: %v", limit, names(g))
		}
		for _, e := range g.Edges {
			touches := byID[e.From].Conflict() || byID[e.To].Conflict()
			if touches != e.Conflict || e.Conflict && e.State == appdiag.StateReady {
				t.Fatalf("limite %d: aresta %+v", limit, e)
			}
		}
	}
}

func TestSpecSourceCoverageMarksGraph(t *testing.T) {
	for _, cov := range []appdiag.Coverage{appdiag.CoverageDenied, appdiag.CoverageNotServed, appdiag.CoverageUnknown, appdiag.CoveragePartial, appdiag.CoverageStale, appdiag.CoverageCollecting} {
		in := healthy()
		in.Specs = nil
		in.SpecSource.Coverage = cov
		g := build(t, in)
		if !g.Partial || len(g.Gaps) == 0 {
			t.Fatalf("%s: parcial=%v lacunas=%v", cov, g.Partial, g.Gaps)
		}
		for _, s := range g.Sources {
			switch s.Kind {
			case KindNode, KindConfigMap, KindSecret, KindPVC:
				if s.Coverage == appdiag.CoverageComplete || s.Empty() {
					t.Fatalf("%s: fonte %s exibida completa", cov, s.Kind)
				}
			}
		}
	}
	in := healthy()
	in.Specs = nil
	g := build(t, in)
	if !g.Partial || !slices.Contains(g.Gaps, "3 pods sem spec lida") {
		t.Fatalf("specs ausentes de fonte completa: %v", g.Gaps)
	}
}

func TestCutReferencesMarkPartialAndTruncated(t *testing.T) {
	in := healthy()
	in.Specs[0].Secrets = nil
	for i := range maxReferences + 1 {
		in.Specs[0].Secrets = append(in.Specs[0].Secrets, fmt.Sprintf("secret-%03d", i))
	}
	g := build(t, in)
	if !g.Partial || !g.Truncated {
		t.Fatalf("referências cortadas: parcial=%v truncado=%v %v", g.Partial, g.Truncated, g.Gaps)
	}
	in = healthy()
	for range 3 * maxReferences {
		in.Specs[0].Secrets = append(in.Specs[0].Secrets, "checkout-db")
	}
	g = build(t, in)
	if g.Partial || g.Truncated {
		t.Fatalf("duplicatas não são corte: %v", g.Gaps)
	}
	in = healthy()
	for range maxRefsPerKind {
		in.Specs[0].Secrets = append(in.Specs[0].Secrets, "checkout-db")
	}
	in.Specs[0].Secrets = append(in.Specs[0].Secrets, "secret-extra")
	g = build(t, in)
	if !g.Truncated || !g.Partial {
		t.Fatal("nome distinto perdido no corte bruto sem marcar")
	}
	in = healthy()
	for i := range maxRefsPerKind + 10 {
		in.Specs[0].ConfigMaps = append(in.Specs[0].ConfigMaps, fmt.Sprintf("cm-%04d", maxRefsPerKind+10-i))
	}
	g = build(t, in)
	if !g.Truncated || !g.Partial {
		t.Fatal("corte antes de ordenar não marcou")
	}
}

func TestMoreThanDiagnosedPodsKeepsPartial(t *testing.T) {
	in := large(appdiag.MaxPods + 1)
	g := build(t, in)
	if !g.Partial || !g.Truncated {
		t.Fatal("aplicação acima do teto do appdiag sem parcial")
	}
	for _, n := range g.Nodes {
		if n.Kind == KindPod && (n.State == appdiag.StateReady || n.Coverage == appdiag.CoverageComplete) {
			t.Fatalf("pod pronto sem diagnóstico completo: %+v", n)
		}
	}
	if !slices.ContainsFunc(g.Gaps, func(s string) bool { return strings.Contains(s, "o diagnóstico avalia só 500") }) {
		t.Fatal(g.Gaps)
	}
}

func TestOutOfScopeKindsAndEdges(t *testing.T) {
	in := healthy()
	in.App.Jobs = []appdiag.Controller{{Kind: "Job", Namespace: "loja", Name: "checkout-migra", UID: "job-1"}}
	in.App.Pods = append(in.App.Pods, appdiag.Pod{Namespace: "loja", Name: "checkout-migra-x", UID: "pod-job", OwnerUID: "job-1", Labels: map[string]string{"app": "checkout"}, Phase: "Succeeded"})
	g := build(t, in)
	for _, n := range g.Nodes {
		if n.UID == "job-1" || n.UID == "pod-job" || n.Kind == "Job" || n.Kind == "ControllerRevision" {
			t.Fatalf("fora do escopo virou nó: %+v", n)
		}
	}
	for _, e := range g.Edges {
		f, _ := g.Node(e.From)
		to, _ := g.Node(e.To)
		if f.Kind == KindEndpointSlice && to.Kind == KindPod {
			t.Fatalf("aresta slice para pod sem UID: %+v", e)
		}
	}
	if s := find(t, g, KindEndpointSlice, "checkout-x1"); !strings.Contains(s.Text, "targetRef sem UID") {
		t.Fatalf("ausência não comunicada: %q", s.Text)
	}
}

func TestOtherNamespacesNeverEnterTheGraph(t *testing.T) {
	in := healthy()
	bad := serviceRow("checkout", "svc-x", appLabel)
	bad.Ref.Namespace, bad.Network.Truncated = "outro", true
	in.Network.Services.Rows = append(in.Network.Services.Rows, bad)
	in.Network.Pods.Rows = append(in.Network.Pods.Rows, data.ResourceRow{Ref: ref("outro", "x", "pod-x"), Truncated: true})
	in.ConfigMaps = append(in.ConfigMaps, Object{Namespace: "outro", Name: "checkout-config", UID: "cm-y"})
	in.Specs = append(in.Specs, PodSpec{Namespace: "outro", Name: "checkout-a", UID: "pod-a", Secrets: []string{"alheio"}})
	g := build(t, in)
	want := build(t, healthy())
	if !reflect.DeepEqual(g, want) {
		t.Fatalf("linhas de outro namespace mudaram o grafo:\n%v\n%v", names(g), g.Gaps)
	}
}

func TestInputOverRowBudgetIsUnknownAndTruncated(t *testing.T) {
	in := healthy()
	for i := range MaxInputRows + 1 {
		in.ConfigMaps = append(in.ConfigMaps, Object{Namespace: "loja", Name: fmt.Sprintf("cm-%05d", i), UID: fmt.Sprintf("cm-%05d", i)})
	}
	g := build(t, in)
	if !g.Partial || !g.Truncated || find(t, g, KindConfigMap, "checkout-config").State == appdiag.StateBroken {
		t.Fatalf("lista acima do orçamento: %v", g.Gaps)
	}
	for _, s := range g.Sources {
		if s.Kind == KindConfigMap && s.Coverage != appdiag.CoverageUnknown {
			t.Fatalf("%+v", s)
		}
	}
}

func dense(services int) Input {
	in := large(196)
	for i := range services {
		in.Network.Services.Rows = append(in.Network.Services.Rows, serviceRow(fmt.Sprintf("svc-%04d", i), fmt.Sprintf("uid-svc-%04d", i), appLabel))
	}
	return in
}

func allocated(t *testing.T, in Input) (Graph, uint64) {
	t.Helper()
	runtime.GC()
	var a, b runtime.MemStats
	runtime.ReadMemStats(&a)
	g := build(t, in)
	runtime.ReadMemStats(&b)
	return g, b.TotalAlloc - a.TotalAlloc
}

func TestDenseInputStaysWithinCeiling(t *testing.T) {
	g, bytes := allocated(t, dense(200))
	if bytes > 16<<20 {
		t.Fatalf("200 pods e 202 Services alocaram %d bytes", bytes)
	}
	if allocs := testing.AllocsPerRun(2, func() { _, _ = Build(context.Background(), dense(200), now) }); allocs > 150000 {
		t.Fatalf("%v alocações", allocs)
	}
	if len(g.Nodes) > MaxNodes || len(g.Edges) > MaxEdges {
		t.Fatal("limites de saída")
	}
	g, bytes = allocated(t, dense(3000))
	if bytes > 32<<20 {
		t.Fatalf("3000 Services alocaram %d bytes", bytes)
	}
	if !g.Partial || !g.Truncated || !slices.Contains(g.Gaps, "orçamento de trabalho esgotado em seletores de Service") {
		t.Fatalf("orçamento esgotado sem marcar: %v", g.Gaps)
	}
}

type countdown struct {
	context.Context
	left atomic.Int64
}

func (c *countdown) Err() error {
	if c.left.Add(-1) < 0 {
		return context.Canceled
	}
	return nil
}

func TestCancellationAtEveryCheckpoint(t *testing.T) {
	in := dense(40)
	in.App.PDBs = append(in.App.PDBs, appdiag.PDB{Name: "outro", UID: "pdb-2", Selector: &appdiag.Selector{MatchLabels: map[string]string{"app": "checkout"}}})
	want := build(t, in)
	for n := int64(0); ; n++ {
		ctx := &countdown{Context: context.Background()}
		ctx.left.Store(n)
		g, err := Build(ctx, in, now)
		if err == nil {
			if !reflect.DeepEqual(g, want) {
				t.Fatalf("checkpoint %d: grafo diferente sem erro", n)
			}
			if n < 150 {
				t.Fatalf("só %d checkpoints de cancelamento", n)
			}
			return
		}
		if !errors.Is(err, context.Canceled) || len(g.Nodes) != 0 {
			t.Fatalf("checkpoint %d: %v %d nós", n, err, len(g.Nodes))
		}
		if n > 100000 {
			t.Fatal("cancelamento sem fim")
		}
	}
}

func TestCancellationIsPrompt(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	in := dense(3000)
	done := make(chan error, 1)
	go func() {
		_, err := Build(ctx, in, now)
		done <- err
	}()
	cancel()
	select {
	case err := <-done:
		if err != nil && !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("cancelamento não interrompeu")
	}
}

func TestInvalidTargetNamespaceAssociatesNothing(t *testing.T) {
	in := healthy()
	in.App.Target.Namespace, in.App.Controller.Namespace, in.App.ReplicaSets[0].Namespace = "lo ja", "lo ja", "lo ja"
	for i := range in.App.Pods {
		in.App.Pods[i].Namespace = "lo ja"
	}
	g := build(t, in)
	for _, n := range g.Nodes {
		if n.Kind == KindPod {
			t.Fatalf("namespace fora do contrato associou %+v", n)
		}
	}
	if !g.Partial {
		t.Fatal(g.Gaps)
	}
}

func exhausted(g Graph, what string) bool {
	return g.Partial && g.Truncated && slices.Contains(g.Gaps, "orçamento de trabalho esgotado em "+what)
}

func TestEveryBudgetMarksTheGraph(t *testing.T) {
	in := large(60)
	for i := range in.Specs {
		for j := range maxReferences {
			in.Specs[i].Secrets = append(in.Specs[i].Secrets, fmt.Sprintf("s-%03d-%02d", i, j))
		}
	}
	if g := build(t, in); !exhausted(g, "nós intermediários") || len(g.Nodes) > MaxNodes {
		t.Fatalf("nós intermediários: %v", g.Gaps)
	}
	if g := build(t, dense(40)); !exhausted(g, "arestas intermediárias") {
		t.Fatalf("arestas intermediárias: %v", g.Gaps)
	}
	in = large(196)
	for i := range 3000 {
		in.App.PDBs = append(in.App.PDBs, appdiag.PDB{Name: fmt.Sprintf("pdb-%04d", i), UID: fmt.Sprintf("pdb-u%04d", i), Selector: &appdiag.Selector{MatchLabels: map[string]string{"app": "checkout"}}})
	}
	if g := build(t, in); !exhausted(g, "seletores de PDB") {
		t.Fatalf("PDB: %v", g.Gaps)
	}
	in = large(196)
	wide := &appdiag.Selector{MatchLabels: map[string]string{"app": "checkout"}}
	for i := range 12 {
		wide.Expressions = append(wide.Expressions, appdiag.Requirement{Key: fmt.Sprintf("k%d", i), Operator: "DoesNotExist"})
	}
	for i := range 400 {
		in.App.PDBs = append(in.App.PDBs, appdiag.PDB{Name: fmt.Sprintf("pdb-%04d", i), UID: fmt.Sprintf("pdb-u%04d", i), Selector: wide})
	}
	if g := build(t, in); !exhausted(g, "seletores de PDB") {
		t.Fatalf("PDB com seletor largo: %v", g.Gaps)
	}
	in = large(300)
	for i := range in.Specs {
		for j := range maxRefsPerKind - 1 {
			name := fmt.Sprintf("r-%03d", j)
			in.Specs[i].Secrets = append(in.Specs[i].Secrets, name)
			in.Specs[i].ConfigMaps = append(in.Specs[i].ConfigMaps, name)
			in.Specs[i].Claims = append(in.Specs[i].Claims, name)
		}
	}
	if g := build(t, in); !exhausted(g, "referências de pod") {
		t.Fatalf("referências: %v", g.Gaps)
	}
	in = healthy()
	for i := range maxDumpBytes/(2*60000) + 1 {
		r := podRow(fmt.Sprintf("x-%04d", i), fmt.Sprintf("x-%04d", i), data.TriTrue)
		r.Network.Pod.Phase = strings.Repeat("P", 60000)
		in.Network.Pods.Rows = append(in.Network.Pods.Rows, r, r)
	}
	if g := build(t, in); !exhausted(g, "pods de rede") {
		t.Fatalf("serializações: %v", g.Gaps)
	}
}

func TestCopiesOverCapAreConflictingNeverDeduplicated(t *testing.T) {
	in := healthy()
	for range maxCopies {
		in.App.Pods = append(in.App.Pods, in.App.Pods[0])
	}
	g := build(t, in)
	if p := find(t, g, KindPod, "checkout-a"); !p.Conflict() || p.Copies != maxCopies+1 || !exhausted(g, "cópias da mesma identidade") {
		t.Fatalf("%+v %v", p, g.Gaps)
	}
	in = healthy()
	for range maxCopies - 1 {
		in.App.Pods = append(in.App.Pods, in.App.Pods[0])
	}
	if p := find(t, build(t, in), KindPod, "checkout-a"); p.Conflict() {
		t.Fatalf("cópias idênticas dentro do teto: %+v", p)
	}
}

func TestManyPodsMountingOneObjectAreOneVersion(t *testing.T) {
	g := build(t, large(30))
	if c := find(t, g, KindConfigMap, "checkout-config"); c.Conflict() || c.State != appdiag.StateReady {
		t.Fatalf("%+v", c)
	}
}

func TestCopiesOverCapKeepAStableFace(t *testing.T) {
	in := healthy()
	for i := range maxCopies + 2 {
		p := in.App.Pods[0]
		p.Name, p.ResourceVersion = fmt.Sprintf("checkout-a%02d", i), fmt.Sprint(i)
		in.App.Pods = append(in.App.Pods, p)
	}
	want := build(t, in)
	for i := range 8 {
		slices.Reverse(in.App.Pods)
		if i%2 == 0 {
			in.App.Pods[0], in.App.Pods[len(in.App.Pods)/2] = in.App.Pods[len(in.App.Pods)/2], in.App.Pods[0]
		}
		if g := build(t, in); !reflect.DeepEqual(g, want) {
			t.Fatalf("cópias acima do teto dependem da ordem:\n%v\n%v", names(g), names(want))
		}
	}
}

func TestIdenticalNetworkRowsCountOnce(t *testing.T) {
	in := healthy()
	for _, set := range []*[]data.ResourceRow{&in.Network.Services.Rows, &in.Network.Slices.Rows, &in.Network.Ingresses.Rows, &in.Network.Pods.Rows, &in.Network.Nodes.Rows} {
		*set = append(*set, *set...)
	}
	if g, want := build(t, in), build(t, healthy()); !reflect.DeepEqual(g, want) {
		t.Fatalf("linhas idênticas mudaram o grafo:\n%v\n%v", names(g), g.Gaps)
	}
}

func TestInvalidTargetIsAnIsolatedPlaceholder(t *testing.T) {
	cases := map[string]func(*appdiag.Target){
		"UID com quebra":       func(x *appdiag.Target) { x.UID = "dep\nuid" },
		"UID longo":            func(x *appdiag.Target) { x.UID = strings.Repeat("u", maxUID+1) },
		"UID com bidi":         func(x *appdiag.Target) { x.UID = "dep\u202e1" },
		"nome vazio":           func(x *appdiag.Target) { x.Name = "" },
		"nome longo":           func(x *appdiag.Target) { x.Name = strings.Repeat("n", maxName+1) },
		"nome com controle":    func(x *appdiag.Target) { x.Name = "check\x1bout" },
		"namespace vazio":      func(x *appdiag.Target) { x.Namespace = "" },
		"namespace longo":      func(x *appdiag.Target) { x.Namespace = strings.Repeat("n", maxNamespace+1) },
		"namespace com espaço": func(x *appdiag.Target) { x.Namespace = "lo ja" },
		"tipo Job":             func(x *appdiag.Target) { x.Kind = appdiag.KindJob },
		"tipo vazio":           func(x *appdiag.Target) { x.Kind = "" },
		"versão hostil":        func(x *appdiag.Target) { x.ResourceVersion = "4\n1" },
		"pod com UID hostil":   func(x *appdiag.Target) { x.Kind, x.Name, x.UID = appdiag.KindPod, "checkout-a", "pod\na" },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			in := healthy()
			mutate(&in.App.Target)
			if in.App.Target.UID == "dep\nuid" {
				in.App.Controller.UID = in.App.Target.UID
			}
			g := build(t, in)
			if len(g.Nodes) != 1 || len(g.Edges) != 0 || !g.Partial || g.State != appdiag.StateUnknown || !slices.Contains(g.Gaps, "alvo fora do contrato de identidade") {
				t.Fatalf("%v %+v %v", names(g), g.Edges, g.Gaps)
			}
			n := g.Nodes[0]
			if n.UID != "" || n.State != appdiag.StateUnknown || n.Coverage != appdiag.CoverageUnknown || n.Group() || n.Conflict() || g.Target.UID != "" || g.Target.Session != in.App.Target.Session {
				t.Fatalf("%+v %+v", n, g.Target)
			}
			if appdiag.Sanitize(n.Name) != n.Name || appdiag.Sanitize(n.ID) != n.ID {
				t.Fatalf("texto hostil no placeholder: %+v", n)
			}
		})
	}
}

func TestInvalidControllerFallsBackToPlaceholder(t *testing.T) {
	for name, mutate := range map[string]func(*appdiag.Controller){
		"UID hostil igual ao alvo": func(c *appdiag.Controller) { c.UID = "dep\nuid" },
		"mensagem enorme": func(c *appdiag.Controller) {
			c.Conditions = append(c.Conditions, appdiag.Condition{Type: "Progressing", Message: strings.Repeat("m", MaxItemBytes)})
		},
		"tipo Pod":      func(c *appdiag.Controller) { c.Kind = appdiag.KindPod },
		"versão longa":  func(c *appdiag.Controller) { c.ResourceVersion = strings.Repeat("9", maxVersion+1) },
		"nome com bidi": func(c *appdiag.Controller) { c.Name = "check\u202eout" },
	} {
		t.Run(name, func(t *testing.T) {
			in := healthy()
			c := *in.App.Controller
			mutate(&c)
			in.App.Controller = &c
			g := build(t, in)
			dep := find(t, g, KindDeployment, "checkout")
			if dep.State != appdiag.StateUnknown || dep.UID != "dep-1" || !g.Partial || !slices.Contains(g.Gaps, "1 controladores fora do contrato de identidade ou tamanho ignorados") {
				t.Fatalf("%+v %v", dep, g.Gaps)
			}
			for _, n := range g.Nodes {
				if n.Kind == KindPod || n.Kind == KindReplicaSet {
					t.Fatalf("controlador inválido associou %+v", n)
				}
			}
		})
	}
}

func TestReferenceOrderNeverChangesTheGraph(t *testing.T) {
	for _, size := range []int{maxReferences + 1, maxRefsPerKind - 1, maxRefsPerKind, maxRefsPerKind + 1, 3 * maxRefsPerKind} {
		var refs []string
		for i := range size {
			refs = append(refs, fmt.Sprintf("s-%03d", i%(maxRefsPerKind-3)))
		}
		r := rand.New(rand.NewPCG(uint64(size), 3))
		var want Graph
		for k := range 6 {
			in := healthy()
			in.Specs[0].Secrets = slices.Clone(refs)
			r.Shuffle(len(in.Specs[0].Secrets), func(i, j int) {
				in.Specs[0].Secrets[i], in.Specs[0].Secrets[j] = in.Specs[0].Secrets[j], in.Specs[0].Secrets[i]
			})
			g := build(t, in)
			if !g.Partial || !g.Truncated {
				t.Fatalf("%d referências sem corte marcado", size)
			}
			if k == 0 {
				want = g
				continue
			}
			if !reflect.DeepEqual(g, want) {
				t.Fatalf("%d referências: ordem mudou o grafo:\n%v\n%v", size, names(g), names(want))
			}
		}
		if size > maxRefsPerKind {
			for _, s := range want.Sources {
				if s.Kind == KindSecret && s.Coverage != appdiag.CoverageUnknown {
					t.Fatalf("lista recusada sem fonte desconhecida: %+v", s)
				}
			}
			for _, n := range want.Nodes {
				if n.Kind == KindSecret && n.Name != "checkout-db" {
					t.Fatalf("lista recusada desenhou %+v", n)
				}
			}
		}
	}
}

func TestLargeFieldsAreRejectedBeforeSerializing(t *testing.T) {
	a := newAdmission(context.Background())
	r := data.ResourceRow{Ref: data.ResourceMetadataRef{Namespace: "ns", Name: "pod", UID: "uid"}, Network: &data.NetworkFacts{Pod: &data.PodFacts{Phase: strings.Repeat("X", 8<<20)}}}
	runtime.GC()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	out := a.canonical("pods", []data.ResourceRow{r, r})
	runtime.ReadMemStats(&after)
	if used := after.TotalAlloc - before.TotalAlloc; used > 1<<20 || out != nil || a.over["pods"] != 2 {
		t.Fatalf("duas cópias de 8 MiB alocaram %d bytes; saída %d", used, len(out))
	}
	big := strings.Repeat("x", MaxItemBytes)
	wide := map[string]string{}
	for i := range MaxItemBytes / 8 {
		wide[fmt.Sprint(i)] = "v"
	}
	for name, mutate := range map[string]func(*Input){
		"fase de rede":       func(in *Input) { in.Network.Pods.Rows[0].Network.Pod.Phase = big },
		"mensagem de evento": func(in *Input) { in.App.Events = []appdiag.Event{{Message: big}} },
		"labels do pod":      func(in *Input) { in.App.Pods[0].Labels = wide },
		"containers":         func(in *Input) { in.App.Pods[0].Containers = make([]appdiag.Container, MaxItemBytes/64) },
		"labels do template": func(in *Input) { in.Labels = make(data.Labels, MaxItemBytes/16) },
		"quota":              func(in *Input) { in.App.Quotas = []appdiag.Quota{{Name: big}} },
		"limitrange":         func(in *Input) { in.App.Limits = []appdiag.LimitRange{{Name: big}} },
		"job": func(in *Input) {
			in.App.Jobs = []appdiag.Controller{{Kind: "Job", Namespace: "loja", Name: "j", Conditions: []appdiag.Condition{{Message: big}}}}
		},
		"controlador anterior": func(in *Input) {
			p := *in.App.Controller
			p.Images = []appdiag.Image{{Image: big}}
			in.App.Previous = &p
		},
		"service duplicado": func(in *Input) {
			r := in.Network.Services.Rows[0]
			r.Network = &data.NetworkFacts{Service: &data.ServiceFacts{Type: big}}
			in.Network.Services.Rows = append(in.Network.Services.Rows, r)
		},
	} {
		t.Run(name, func(t *testing.T) {
			in := healthy()
			mutate(&in)
			g, bytes := allocated(t, in)
			rejected := slices.ContainsFunc(g.Gaps, func(s string) bool { return strings.Contains(s, "fora do contrato de identidade ou tamanho") })
			if !g.Partial || !rejected || bytes > 4<<20 {
				t.Fatalf("parcial=%v bytes=%d %v", g.Partial, bytes, g.Gaps)
			}
		})
	}
}

func TestInputByteBudgetFailsClosed(t *testing.T) {
	in := healthy()
	phase := strings.Repeat("P", MaxItemBytes-8192)
	for i := range MaxInputBytes/(MaxItemBytes-8192) + 2 {
		r := podRow(fmt.Sprintf("x-%05d", i), fmt.Sprintf("x-%05d", i), data.TriTrue)
		r.Network.Pod.Phase = phase
		in.Network.Pods.Rows = append(in.Network.Pods.Rows, r)
	}
	g := build(t, in)
	if !g.Partial || !g.Truncated || !slices.ContainsFunc(g.Gaps, func(s string) bool { return strings.HasPrefix(s, "pods de rede: ") }) {
		t.Fatalf("orçamento de bytes: %v", g.Gaps)
	}
}

func TestAdmissionObservesTheContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	in := healthy()
	for i := range 4 * cancelStride {
		in.ConfigMaps = append(in.ConfigMaps, Object{Namespace: "outro", Name: fmt.Sprintf("cm-%04d", i)})
	}
	a := newAdmission(ctx)
	a.input(in)
	if !errors.Is(a.err, context.Canceled) {
		t.Fatalf("admissão não viu o cancelamento: %v", a.err)
	}
	a = newAdmission(ctx)
	r := data.ResourceRow{Ref: ref("loja", "x", "x")}
	if a.canonical("x", slices.Repeat([]data.ResourceRow{r}, 2*cancelStride)) != nil || !errors.Is(a.err, context.Canceled) {
		t.Fatal("serialização não viu o cancelamento")
	}
	countdown := &countdown{Context: context.Background()}
	countdown.left.Store(2)
	if _, err := Build(countdown, in, now); !errors.Is(err, context.Canceled) {
		t.Fatalf("Build seguiu depois de cancelado na admissão: %v", err)
	}
}

func TestCopyBudgetIgnoresInputOrder(t *testing.T) {
	in := large(80)
	for i := range in.App.Pods {
		in.App.Pods[i].Containers = []appdiag.Container{{Name: strings.Repeat("c", 60000)}}
		in.App.Pods = append(in.App.Pods, in.App.Pods[i])
	}
	want := build(t, in)
	if !exhausted(want, "cópias da mesma identidade") {
		t.Fatalf("orçamento de cópias não esgotou: %v", want.Gaps)
	}
	r := rand.New(rand.NewPCG(5, 5))
	for range 4 {
		r.Shuffle(len(in.App.Pods), func(i, j int) { in.App.Pods[i], in.App.Pods[j] = in.App.Pods[j], in.App.Pods[i] })
		if g := build(t, in); !reflect.DeepEqual(g, want) {
			t.Fatal("corte de cópias depende da ordem")
		}
	}
}

func TestOutOfRangeEnumsAreUnknown(t *testing.T) {
	in := healthy()
	in.SecretSource.Coverage = appdiag.Coverage(99)
	in.ConfigSource.Revision = "r\n1"
	in.App.PodSource.Coverage = appdiag.Coverage(-1)
	in.Network.Nodes.State = netpath.SetState(42)
	g := build(t, in)
	if !g.Partial {
		t.Fatal(g.Gaps)
	}
	for _, s := range g.Sources {
		switch s.Kind {
		case KindSecret, KindConfigMap, KindPod, KindNode:
			if s.Coverage != appdiag.CoverageUnknown {
				t.Fatalf("%+v", s)
			}
		}
	}
	for _, want := range []string{"1 fontes de Secrets fora do contrato de identidade ou tamanho ignorados", "1 estados de lista de Nodes fora do contrato de identidade ou tamanho ignorados"} {
		if !slices.Contains(g.Gaps, want) {
			t.Fatalf("%q ausente em %v", want, g.Gaps)
		}
	}
}

func TestRejectedItemNeverProvesAbsence(t *testing.T) {
	big := strings.Repeat("x", MaxItemBytes)
	cases := []struct {
		name   string
		kind   Kind
		node   string
		mutate func(*Input)
	}{
		{"Secret com UID inválido", KindSecret, "checkout-db", func(in *Input) { in.Secrets[0].UID = "sec\n1" }},
		{"Secret com versão inválida", KindSecret, "checkout-db", func(in *Input) { in.Secrets[0].ResourceVersion = "1\u202e" }},
		{"ConfigMap com UID inválido", KindConfigMap, "checkout-config", func(in *Input) { in.ConfigMaps[0].UID = "cm\x00" }},
		{"PVC grande", KindPVC, "checkout-cache", func(in *Input) { in.Claims[0].Phase = big }},
		{"node de rede inválido", KindNode, "node-1", func(in *Input) { in.Network.Nodes.Rows[0].Ref.UID = "n\n1" }},
		{"node de rede grande", KindNode, "node-1", func(in *Input) { in.Network.Nodes.Rows[0].Network.Node.Internal = []string{big} }},
		{"spec rejeitada", KindSecret, "", func(in *Input) { in.Specs[0].UID = "pod\na" }},
		{"pod rejeitado", KindPod, "", func(in *Input) { in.App.Pods[0].UID = "pod\na" }},
		{"service rejeitado", KindService, "", func(in *Input) { in.Network.Services.Rows[1].Ref.UID = "svc\n2" }},
		{"slice rejeitada", KindEndpointSlice, "", func(in *Input) { in.Network.Slices.Rows[1].Ref.UID = "es\n2" }},
		{"ingress rejeitado", KindIngress, "", func(in *Input) { in.Network.Ingresses.Rows[1].Ref.UID = "ing\n2" }},
		{"hpa rejeitado", KindHPA, "", func(in *Input) { in.App.HPAs = append(in.App.HPAs, appdiag.HPA{Name: "x\ny"}) }},
		{"pdb rejeitado", KindPDB, "", func(in *Input) { in.App.PDBs = append(in.App.PDBs, appdiag.PDB{Name: "x\ny"}) }},
		{"replicaset rejeitado", KindReplicaSet, "", func(in *Input) { in.App.ReplicaSets[0].OwnerUID = "dep\n1" }},
		{"referência inválida", KindSecret, "", func(in *Input) { in.Specs[0].Secrets = append(in.Specs[0].Secrets, "x\ny") }},
	}
	for _, c := range cases {
		for _, src := range []appdiag.Coverage{appdiag.CoverageComplete, appdiag.CoverageDenied, appdiag.CoverageNotServed} {
			t.Run(c.name+" "+src.String(), func(t *testing.T) {
				in := healthy()
				in.SecretSource.Coverage, in.ConfigSource.Coverage, in.ClaimSource.Coverage = src, src, src
				c.mutate(&in)
				g := build(t, in)
				if !g.Partial || slices.ContainsFunc(g.Gaps, func(s string) bool { return strings.Contains(s, rejectedRow) }) {
					t.Fatal(g.Gaps)
				}
				for _, s := range g.Sources {
					if s.Kind == c.kind && (s.Coverage == appdiag.CoverageComplete || s.Empty()) {
						t.Fatalf("fonte %s completa com item rejeitado: %+v", c.kind, s)
					}
				}
				for _, n := range g.Nodes {
					if n.Text == "não encontrado no namespace" || n.Text == "node não encontrado na lista lida" || n.State == appdiag.StateBroken && n.Coverage == appdiag.CoverageComplete && n.Kind != KindPod {
						t.Fatalf("ausência afirmada depois de rejeitar: %+v", n)
					}
				}
				if c.node != "" {
					if n := find(t, g, c.kind, c.node); n.State == appdiag.StateBroken || n.Coverage == appdiag.CoverageComplete {
						t.Fatalf("%+v", n)
					}
				}
			})
		}
	}
}

func TestSizeBoundsTheActualJSON(t *testing.T) {
	cases := map[string]string{
		"controles": strings.Repeat("\x01", 60000),
		"html":      strings.Repeat("<&>", 20000),
		"aspas":     strings.Repeat("\"\\", 30000),
		"separador": strings.Repeat("\u2028\u2029", 10000),
		"inválido":  strings.Repeat("\xff", 60000),
		"unicode":   strings.Repeat("ção😀", 10000),
		"misturado": strings.Repeat("a\x00<é\"\xfe\u2028", 8000),
	}
	for name, text := range cases {
		t.Run(name, func(t *testing.T) {
			values := []any{
				data.ResourceRow{Ref: ref("loja", "x", "x"), Network: &data.NetworkFacts{Pod: &data.PodFacts{Phase: text, Labels: data.Labels{{Key: text[:100], Value: text[:100]}}}}},
				appdiag.Pod{Name: "x", Labels: map[string]string{text[:50]: text[:50]}, Containers: []appdiag.Container{{Name: text}}, ObservedSince: now},
				Object{Name: text},
				[]byte(text),
			}
			for _, v := range values {
				b, err := json.Marshal(v)
				if err != nil {
					t.Fatal(err)
				}
				if got := sizeOf(v, 1<<30); got < len(b) {
					t.Fatalf("%T: cobrado %d, JSON real %d", v, got, len(b))
				}
			}
		})
	}
}

func TestDumpBudgetHoldsAgainstEscapes(t *testing.T) {
	a := newAdmission(context.Background())
	var rows []data.ResourceRow
	for i := range 200 {
		r := podRow(fmt.Sprintf("x-%03d", i), fmt.Sprintf("x-%03d", i), data.TriTrue)
		r.Network.Pod.Phase = strings.Repeat("\x01", 10000)
		rows = append(rows, r, r)
	}
	runtime.GC()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	out := a.canonical("pods de rede", rows)
	runtime.ReadMemStats(&after)
	if out != nil || a.over["pods de rede"] == 0 || !a.budget.cut["pods de rede"] {
		t.Fatalf("400 cópias escapadas de 60 KB passaram no orçamento de %d", maxDumpBytes)
	}
	if used := after.TotalAlloc - before.TotalAlloc; used > 1<<20 {
		t.Fatalf("recusa alocou %d bytes", used)
	}
	a = newAdmission(context.Background())
	small := rows[:40]
	if a.canonical("pods de rede", small) == nil {
		t.Fatal("cópias dentro do orçamento recusadas")
	}
	if spent := maxDumpBytes - a.budget.dumps; spent < 40*60000 {
		t.Fatalf("cobrado %d para 40 cópias de 60 KB escapados", spent)
	}
}

func TestDegradeKeepsTheWorstCoverage(t *testing.T) {
	in := healthy()
	for i := range maxRefsPerKind + 1 {
		in.Specs[0].Secrets = append(in.Specs[0].Secrets, fmt.Sprintf("s-%03d", i))
	}
	in.Specs[1].Secrets = append(in.Specs[1].Secrets, "x\ny")
	in.Specs[2].Secrets = append(in.Specs[2].Secrets, "x\nz")
	for _, s := range build(t, in).Sources {
		if s.Kind == KindSecret && s.Coverage != appdiag.CoverageUnknown {
			t.Fatalf("recusa seguida de rejeição perdeu a pior cobertura: %+v", s)
		}
	}
}

func TestSizeBoundsScalarsAndTime(t *testing.T) {
	type mixed struct {
		At    time.Time
		F     float64
		I     int64
		U     uint64
		B     bool
		P     *int
		S     []string
		M     map[string]int
		N     map[int]string
		Inner struct{ X string }
	}
	far := time.Date(9999, 12, 31, 23, 59, 59, 999999999, time.FixedZone("x", -(23*3600+59*60)))
	for _, v := range []any{now, far, time.Time{}, mixed{At: far, F: -1.7976931348623157e308, I: -9223372036854775808, U: 18446744073709551615, B: false, N: map[int]string{-9223372036854775808: "\x00"}}, mixed{}, []time.Time{far, far}} {
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		if got := sizeOf(v, 1<<30); got < len(b) {
			t.Fatalf("%T: cobrado %d, JSON real %d: %s", v, got, len(b), b)
		}
	}
}

func TestVigiaSizerStopsOnASCII(t *testing.T) {
	s := sizer{limit: 64}
	ok := s.text(strings.Repeat("x", 1<<20))
	if ok || s.n > 70 {
		t.Fatalf("continued scanning after budget: ok=%v count=%d", ok, s.n)
	}
}

type cycle struct{ Next any }

func TestSizerWorkStopsNearTheLimit(t *testing.T) {
	huge := strings.Repeat("x", 1<<20)
	loop := &cycle{}
	loop.Next = loop
	deep := any(nil)
	for range 4 * maxSizeDepth {
		deep = &cycle{Next: deep}
	}
	for name, v := range map[string]any{
		"ascii":       huge,
		"controle":    strings.Repeat("\x01", 1<<20),
		"escapes":     strings.Repeat(`"\`, 1<<19),
		"multibyte":   strings.Repeat("é", 1<<19),
		"separadores": strings.Repeat(" ", 1<<18),
		"misturado":   strings.Repeat("a\x01é< \"", 1<<16),
		"inválido":    strings.Repeat("\xff", 1<<20),
		"slice":       []string{"a", huge, huge},
		"mapa":        map[string]string{"k": huge},
		"chave":       map[string]int{huge: 1},
		"struct":      Object{Namespace: "loja", Name: huge},
		"ciclo":       loop,
	} {
		s := sizer{limit: 64}
		if s.walk(reflect.ValueOf(v)) || s.n > s.limit+64 {
			t.Fatalf("%s: caminhada seguiu além do teto: contador %d", name, s.n)
		}
	}
	s := sizer{limit: 1 << 30}
	if s.walk(reflect.ValueOf(deep)) || s.depth != 0 {
		t.Fatalf("aninhamento além de %d aceito: profundidade %d", maxSizeDepth, s.depth)
	}
	if sizeOf(deep, 1<<30) != math.MaxInt {
		t.Fatal("aninhamento profundo sem teto")
	}
}

func TestRejectedItemsSpendTheByteBudget(t *testing.T) {
	huge := strings.Repeat("x", 1<<20)
	items := slices.Repeat([]Object{{Namespace: "loja", Name: huge}}, MaxInputBytes/MaxItemBytes+2)
	a := newAdmission(context.Background())
	out, c := admit(a, "configmaps", items, "loja", func(o Object) string { return o.Namespace }, func(Object) bool { return true })
	if out != nil || c != appdiag.CoverageUnknown || a.over["configmaps"] == 0 {
		t.Fatalf("itens recusados não gastaram o orçamento: %d %v %v", len(out), c, a.over)
	}
	a = newAdmission(context.Background())
	out, c = admit(a, "configmaps", items[:3], "loja", func(o Object) string { return o.Namespace }, func(Object) bool { return true })
	if len(out) != 0 || c != appdiag.CoveragePartial || a.bytes != MaxInputBytes-3*(MaxItemBytes+1) {
		t.Fatalf("recusa sem custo limitado: %d %v %d", len(out), c, a.bytes)
	}
}

func TestCancellationDuringHugeStrings(t *testing.T) {
	huge := strings.Repeat("x", 64<<20)
	items := slices.Repeat([]Object{{Namespace: "loja", Name: huge}}, 4*cancelStride)
	ctx := &countdown{Context: context.Background()}
	ctx.left.Store(4)
	a := newAdmission(ctx)
	start := time.Now()
	out, c := admit(a, "configmaps", items, "loja", func(o Object) string { return o.Namespace }, func(Object) bool { return true })
	if out != nil || c != appdiag.CoverageUnknown || !errors.Is(a.err, context.Canceled) {
		t.Fatalf("cancelamento não visto: %d %v %v", len(out), c, a.err)
	}
	if a.bytes != MaxInputBytes || len(a.over) != 0 {
		t.Fatalf("cancelamento virou estouro: %d %v", a.bytes, a.over)
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Fatalf("cancelamento esperou a varredura das strings: %v", d)
	}
}

func TestVigiaRejectedRefDoesNotProveAbsence(t *testing.T) {
	for _, at := range []int{0, 1, 2} {
		in := healthy()
		in.Specs[0].Secrets = []string{"ausente"}
		in.Specs[at].Secrets = append(in.Specs[at].Secrets, "x\ny")
		g := build(t, in)
		n := find(t, g, KindSecret, "ausente")
		if n.State == appdiag.StateBroken && n.Coverage == appdiag.CoverageComplete {
			t.Fatalf("spec %d: referência recusada não rebaixou a ausência: %+v", at, n)
		}
	}
	for _, at := range []int{0, 2} {
		in := healthy()
		in.Specs[0].ConfigMaps = []string{"ausente"}
		in.Specs[at].ConfigMaps = append(in.Specs[at].ConfigMaps, slices.Repeat([]string{"cm"}, maxRefsPerKind+1)...)
		if at == 0 {
			in.Specs[1].ConfigMaps = []string{"ausente"}
		}
		g := build(t, in)
		n := find(t, g, KindConfigMap, "ausente")
		if n.State == appdiag.StateBroken || n.Coverage == appdiag.CoverageComplete {
			t.Fatalf("spec %d: lista recusada não rebaixou a ausência: %+v", at, n)
		}
	}
}

func TestRejectedClaimRefDoesNotProveAbsence(t *testing.T) {
	in := healthy()
	in.Specs[0].Claims = append(in.Specs[0].Claims, "ausente")
	in.Specs[2].Claims = append(in.Specs[2].Claims, "x\ny")
	if n := find(t, build(t, in), KindPVC, "ausente"); n.State == appdiag.StateBroken || n.Coverage == appdiag.CoverageComplete {
		t.Fatalf("referência recusada não rebaixou a ausência do PVC: %+v", n)
	}
}

func TestDegradedMountKeepsTheWorseDeclaredCoverage(t *testing.T) {
	in := healthy()
	in.SecretSource.Coverage = appdiag.CoverageUnknown
	in.Specs[2].Secrets = append(in.Specs[2].Secrets, "x\ny")
	if n := find(t, build(t, in), KindSecret, "checkout-db"); n.Coverage != appdiag.CoverageUnknown {
		t.Fatalf("rebaixamento parcial melhorou a fonte desconhecida: %+v", n)
	}
}

func TestLynxNetworkPodConflict(t *testing.T) {
	in := healthy()
	r := podRow("checkout-a", "pod-a", data.TriTrue)
	r.Ref.ResourceVersion = "2"
	r.Network.Pod.Labels = data.Labels{{Key: "app", Value: "outro"}}
	in.Network.Pods.Rows = append(in.Network.Pods.Rows, r)
	g := build(t, in)
	p := find(t, g, KindPod, "checkout-a")
	if !p.Conflict() || p.State == appdiag.StateReady {
		t.Errorf("conflito de Pod perdido: %+v", p)
	}
	svc := find(t, g, KindService, "checkout")
	if e, ok := edge(g, svc.ID, p.ID, EdgeSelects); !ok || !e.Conflict {
		t.Errorf("associação de uma cópia perdida: exists=%v edge=%+v", ok, e)
	}
}

func TestLynxManyHPACopiesStableGeneration(t *testing.T) {
	in := healthy()
	h := in.App.HPAs[0]
	in.App.HPAs = nil
	for i := range 9 {
		h.Generation = int64(i + 1)
		in.App.HPAs = append(in.App.HPAs, h)
	}
	a := build(t, in)
	slices.Reverse(in.App.HPAs)
	b := build(t, in)
	if !reflect.DeepEqual(a, b) {
		t.Fatalf("ordem muda HPA: antes=%+v depois=%+v", find(t, a, KindHPA, "checkout"), find(t, b, KindHPA, "checkout"))
	}
}

func TestNetworkPodCopiesUnionTheirAssociations(t *testing.T) {
	for _, swap := range []bool{false, true} {
		in := healthy()
		other := podRow("checkout-a", "pod-a", data.TriTrue)
		other.Ref.ResourceVersion = "2"
		other.Network.Pod.Labels = data.Labels{{Key: "app", Value: "outro"}}
		rows := in.Network.Pods.Rows
		for i := range rows {
			if rows[i].Ref.UID == "pod-a" {
				rows[i].Network.Pod.Labels = data.Labels{{Key: "app", Value: "outro"}}
				other.Network.Pod.Labels = data.Labels{{Key: "app", Value: "checkout"}}
			}
		}
		if swap {
			in.Network.Pods.Rows = append([]data.ResourceRow{other}, rows...)
		} else {
			in.Network.Pods.Rows = append(rows, other)
		}
		g := build(t, in)
		p := find(t, g, KindPod, "checkout-a")
		svc := find(t, g, KindService, "checkout")
		e, ok := edge(g, svc.ID, p.ID, EdgeSelects)
		if !ok || !e.Conflict || e.State == appdiag.StateReady || !p.Conflict() || p.Copies < 2 {
			t.Fatalf("troca=%v: seleção de uma só cópia perdida: %v %+v %+v", swap, ok, e, p)
		}
	}
}

func TestIdenticalNetworkPodRowsAreOneCopy(t *testing.T) {
	in := healthy()
	for _, r := range slices.Clone(in.Network.Pods.Rows) {
		c := r
		facts := *r.Network.Pod
		c.Network = &data.NetworkFacts{Pod: &facts}
		in.Network.Pods.Rows = append(in.Network.Pods.Rows, c)
	}
	want := build(t, healthy())
	if g := build(t, in); !reflect.DeepEqual(g, want) {
		t.Fatalf("linha de rede repetida virou conflito: %v", names(g))
	}
}

func TestNetworkPodCopyReadinessReachesTheEdge(t *testing.T) {
	in := healthy()
	draining := podRow("checkout-a", "pod-a", data.TriTrue)
	draining.Ref.ResourceVersion = "2"
	draining.Network.Pod.Terminating = true
	in.Network.Pods.Rows = append(in.Network.Pods.Rows, draining)
	g := build(t, in)
	p := find(t, g, KindPod, "checkout-a")
	svc := find(t, g, KindService, "checkout")
	if e, ok := edge(g, svc.ID, p.ID, EdgeSelects); !ok || e.State < appdiag.StateDraining || p.State < appdiag.StateDraining {
		t.Fatalf("cópia drenando não chegou ao nó e à aresta: %+v %+v", e, p)
	}
}

func TestNetworkPodCopiesAboveTheCeilingAreCounted(t *testing.T) {
	in := healthy()
	for i := range maxCopies + 3 {
		c := podRow("checkout-a", "pod-a", data.TriTrue)
		c.Ref.ResourceVersion = strconv.Itoa(10 + i)
		in.Network.Pods.Rows = append(in.Network.Pods.Rows, c)
	}
	g := build(t, in)
	p := find(t, g, KindPod, "checkout-a")
	if !p.Conflict() || p.Copies < maxCopies+3 || p.State == appdiag.StateReady || !g.Partial || !g.Truncated {
		t.Fatalf("cópias de rede acima do teto: %+v %v %v", p, g.Partial, g.Truncated)
	}
	shuffledIn := in
	shuffledIn.Network.Pods.Rows = slices.Clone(in.Network.Pods.Rows)
	slices.Reverse(shuffledIn.Network.Pods.Rows)
	if !reflect.DeepEqual(build(t, shuffledIn), g) {
		t.Fatal("cópias de rede acima do teto dependem da ordem")
	}
}

func TestCheapOrderComparesEveryShownField(t *testing.T) {
	base := version{name: "a", uid: "u", rv: "1", generation: appdiag.N(1), state: appdiag.StateReady, coverage: appdiag.CoverageComplete, text: "t"}
	for name, change := range map[string]func(*version){
		"nome":         func(v *version) { v.name = "b" },
		"uid":          func(v *version) { v.uid = "v" },
		"rv":           func(v *version) { v.rv = "2" },
		"geração":      func(v *version) { v.generation = appdiag.N(2) },
		"geração lida": func(v *version) { v.generation = appdiag.Count{Value: 1} },
		"estado":       func(v *version) { v.state = appdiag.StateBroken },
		"cobertura":    func(v *version) { v.coverage = appdiag.CoveragePartial },
		"texto":        func(v *version) { v.text = "u" },
	} {
		other := base
		change(&other)
		if cheapOrder(base, other) == 0 || cheapOrder(base, other) != -cheapOrder(other, base) {
			t.Fatalf("%s não desempata", name)
		}
	}
}
