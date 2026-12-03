package topology

import (
	"fmt"
	"slices"
	"testing"

	"github.com/vynazevedo/lazykube/internal/appdiag"
	"github.com/vynazevedo/lazykube/internal/data"
)

func large(pods int) Input {
	in := rollout(healthy())
	in.App.ReplicaSets[0].Replicas, in.App.ReplicaSets[0].Ready = appdiag.N(int64(pods)), appdiag.N(int64(pods))
	for i := range pods {
		name, uid := fmt.Sprintf("checkout-%04d", i), fmt.Sprintf("pod-%04d", i)
		in.App.Pods = append(in.App.Pods, pod(name, uid, "rs-41", "True"))
		in.Network.Pods.Rows = append(in.Network.Pods.Rows, podRow(name, uid, data.TriTrue))
		in.Specs = append(in.Specs, spec(name, uid, fmt.Sprintf("node-%d", i%3+1)))
	}
	in.Network.Nodes.Rows = append(in.Network.Nodes.Rows, nodeRow("node-3", "n-3", data.TriTrue))
	return in
}

func TestNodeLimitGroupsTheExcessAndMarksPartial(t *testing.T) {
	for _, limit := range []int{0, 5, 12, 40, 200, 500} {
		t.Run(fmt.Sprint(limit), func(t *testing.T) {
			in := large(250)
			in.MaxNodes = limit
			g := build(t, in)
			want := limitOf(limit)
			if len(g.Nodes) > want || !g.Truncated || !g.Partial {
				t.Fatalf("%d nós para limite %d, truncado=%v", len(g.Nodes), want, g.Truncated)
			}
			hidden := 0
			for _, n := range g.Nodes {
				if n.Group() {
					hidden += n.Hidden
					if n.ID != groupID(n.Kind) || n.Name != fmt.Sprintf("mais %d", n.Hidden) {
						t.Fatalf("%+v", n)
					}
				}
			}
			if hidden == 0 || !slices.ContainsFunc(g.Gaps, func(s string) bool { return s == fmt.Sprintf("%d nós agrupados pelo limite de %d", hidden, want) }) {
				t.Fatalf("lacuna do agrupamento: %v (%d ocultos)", g.Gaps, hidden)
			}
			ids := map[string]bool{}
			last := map[Column]Node{}
			for _, n := range g.Nodes {
				ids[n.ID] = true
				if prev, ok := last[n.Position.Column]; ok && prev.Group() && !n.Group() {
					t.Fatalf("grupo antes de %+v", n)
				}
				last[n.Position.Column] = n
			}
			for _, s := range g.Sources {
				if s.Kind == KindPod && s.Count != 254 {
					t.Fatalf("a fonte conta os pods ocultos: %+v", s)
				}
			}
			for _, e := range g.Edges {
				if !ids[e.From] || !ids[e.To] {
					t.Fatalf("aresta para nó inexistente: %+v", e)
				}
			}
		})
	}
}

func TestGroupedNodeKeepsTheWorstHiddenState(t *testing.T) {
	in := large(250)
	for i := range 40 {
		in.App.Pods[4+i].Phase = "Failed"
	}
	in.MaxNodes = 20
	g := build(t, in)
	group, ok := g.Node(groupID(KindPod))
	if !ok || group.State != appdiag.StateBroken || group.Position.Column != ColumnPods {
		t.Fatalf("pod quebrado oculto aparece no estado do grupo: %+v %v", group, names(g))
	}
	for _, n := range g.Nodes {
		if n.Kind == KindPod && !n.Group() && n.State != appdiag.StateBroken {
			t.Fatalf("pod pronto mantido antes de quebrado: %+v", n)
		}
	}
	if _, ok := g.Node(nodeID(KindDeployment, "loja", "uid:dep-1")); !ok {
		t.Fatal("o workload tem prioridade sobre pods")
	}
}

func TestGroupKeepsTheWorstHiddenCoverage(t *testing.T) {
	in := large(30)
	in.App.PodSource = appdiag.Source{Coverage: appdiag.CoverageCollecting}
	in.MaxNodes = 20
	g := build(t, in)
	if group, ok := g.Node(groupID(KindPod)); !ok || group.Coverage != appdiag.CoverageCollecting {
		t.Fatalf("%+v", group)
	}
}

func TestTinyLimitMergesGroupsOfSeveralKinds(t *testing.T) {
	for _, limit := range []int{1, 2, 3} {
		in := large(20)
		in.MaxNodes = limit
		g := build(t, in)
		mixed, ok := g.Node(groupID(KindMixed))
		if len(g.Nodes) != limit || !ok || mixed.Kind != KindMixed || mixed.State != appdiag.StateBroken || mixed.Position.Column != ColumnConfig {
			t.Fatalf("limite %d: %v %+v", limit, names(g), mixed)
		}
	}
}

func TestEdgeLimitDropsBestEdgesFirst(t *testing.T) {
	in := large(190)
	g := build(t, in)
	if len(g.Edges) != MaxEdges || !g.Truncated || !g.Partial {
		t.Fatalf("%d arestas", len(g.Edges))
	}
	if !slices.ContainsFunc(g.Gaps, func(s string) bool {
		return len(s) > 0 && s[len(s)-len("arestas omitidas pelo limite de 400"):] == "arestas omitidas pelo limite de 400"
	}) {
		t.Fatalf("%v", g.Gaps)
	}
	x := find(t, g, KindPod, "checkout-x")
	if e, ok := edge(g, find(t, g, KindService, "checkout").ID, x.ID, EdgeSelects); !ok || e.State != appdiag.StateAttention {
		t.Fatal("arestas não prontas ficam antes do corte")
	}
	if !slices.IsSortedFunc(g.Edges, edgeOrder) {
		t.Fatal("ordem das arestas")
	}
}

func TestLimitOf(t *testing.T) {
	for in, want := range map[int]int{-1: MaxNodes, 0: MaxNodes, 1: 1, 150: 150, MaxNodes: MaxNodes, MaxNodes + 1: MaxNodes} {
		if got := limitOf(in); got != want {
			t.Fatalf("%d: %d", in, got)
		}
	}
}
