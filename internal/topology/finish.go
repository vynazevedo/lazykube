package topology

import (
	"cmp"
	"fmt"
	"math"
	"slices"
	"strings"

	"github.com/vynazevedo/lazykube/internal/appdiag"
)

func cheapOrder(a, b version) int {
	return cmp.Or(cmp.Compare(a.name, b.name), cmp.Compare(a.uid, b.uid), cmp.Compare(a.rv, b.rv), compareCount(a.generation, b.generation), cmp.Compare(a.state, b.state), cmp.Compare(a.coverage, b.coverage), cmp.Compare(a.text, b.text))
}

func compareCount(a, b appdiag.Count) int {
	known := func(c appdiag.Count) int {
		if c.Known {
			return 1
		}
		return 0
	}
	return cmp.Or(cmp.Compare(known(a), known(b)), cmp.Compare(a.Value, b.Value))
}

func versionCost(vs []version) int {
	n := 0
	for _, v := range vs {
		n = saturated(n, sizeOf(v.src, MaxItemBytes))
	}
	return n
}

func (n *nodeAcc) node(id string, bud *budget) Node {
	vs := slices.Clone(n.versions)
	switch {
	case len(vs) > 1 && len(vs) <= maxCopies && bud.dump(versionCost(vs), "cópias da mesma identidade"):
		for i := range vs {
			vs[i].key = dumpKey(vs[i].src)
		}
		slices.SortFunc(vs, func(a, b version) int { return cmp.Compare(a.key, b.key) })
		vs = slices.CompactFunc(vs, func(a, b version) bool { return a.key == b.key })
	case len(vs) > 1:
		bud.cut["cópias da mesma identidade"] = true
		slices.SortFunc(vs, cheapOrder)
	}
	worstAt := 0
	out := Node{ID: id, Kind: n.kind, Namespace: n.namespace, UID: n.uid, State: appdiag.StateNotApplicable, Coverage: appdiag.CoverageComplete, Copies: max(len(vs), n.extra)}
	for i, v := range vs {
		if v.state > out.State {
			out.State, worstAt = v.state, i
		}
		out.Coverage = appdiag.WorstCoverage(out.Coverage, v.coverage)
	}
	first := vs[0]
	out.Name, out.ResourceVersion, out.Generation, out.Text = first.name, first.rv, first.generation, vs[worstAt].text
	if out.UID == "" {
		out.UID = first.uid
	}
	if out.Conflict() {
		out.Coverage = appdiag.WorstCoverage(out.Coverage, appdiag.CoveragePartial)
		if out.State == appdiag.StateReady {
			out.State = appdiag.StateUnknown
		}
		out.Text = appdiag.Sanitize(fmt.Sprintf("%d cópias conflitantes; %s", out.Copies, out.Text))
	}
	for l := range n.links {
		out.Links = append(out.Links, l)
	}
	slices.Sort(out.Links)
	return out
}

func priority(a, b Node) int {
	return cmp.Or(cmp.Compare(kindRank(a.Kind), kindRank(b.Kind)), cmp.Compare(b.State, a.State), cmp.Compare(a.Name, b.Name), cmp.Compare(a.ID, b.ID))
}

func groupID(k Kind) string {
	return "grupo|" + string(k)
}

func capNodes(nodes []Node, limit int) ([]Node, map[string]string) {
	slices.SortFunc(nodes, priority)
	if len(nodes) <= limit {
		return nodes, nil
	}
	reserve := 0
	cut := limit
	for {
		cut = max(limit-reserve, 0)
		kinds := map[Kind]bool{}
		for _, n := range nodes[cut:] {
			kinds[n.Kind] = true
		}
		if len(kinds) <= reserve || cut == 0 {
			break
		}
		reserve = len(kinds)
	}
	kept := slices.Clone(nodes[:cut])
	moved := map[string]string{}
	groups := map[Kind]*Node{}
	var order []Kind
	for _, n := range nodes[cut:] {
		g := groups[n.Kind]
		if g == nil {
			g = &Node{ID: groupID(n.Kind), Kind: n.Kind, State: appdiag.StateNotApplicable, Coverage: appdiag.CoverageComplete}
			groups[n.Kind] = g
			order = append(order, n.Kind)
		}
		g.Hidden++
		if n.Conflict() {
			g.Conflicts++
		}
		g.State = max(g.State, n.State)
		g.Coverage = appdiag.WorstCoverage(g.Coverage, n.Coverage)
		moved[n.ID] = g.ID
	}
	room := limit - len(kept)
	if len(order) > room {
		mixed := &Node{ID: groupID(KindMixed), Kind: KindMixed, State: appdiag.StateNotApplicable, Coverage: appdiag.CoverageComplete}
		for _, k := range order[room-1:] {
			mixed.Hidden += groups[k].Hidden
			mixed.Conflicts += groups[k].Conflicts
			mixed.State = max(mixed.State, groups[k].State)
			mixed.Coverage = appdiag.WorstCoverage(mixed.Coverage, groups[k].Coverage)
			for id, to := range moved {
				if to == groupID(k) {
					moved[id] = mixed.ID
				}
			}
			delete(groups, k)
		}
		order = append(order[:room-1], KindMixed)
		groups[KindMixed] = mixed
	}
	for _, k := range order {
		g := groups[k]
		g.Name = fmt.Sprintf("mais %d", g.Hidden)
		g.Text = fmt.Sprintf("%d objetos %s agrupados pelo limite de nós", g.Hidden, k)
		if g.Conflict() {
			g.Coverage = appdiag.WorstCoverage(g.Coverage, appdiag.CoveragePartial)
			if g.State == appdiag.StateReady {
				g.State = appdiag.StateUnknown
			}
			g.Text = fmt.Sprintf("%s; %d com cópias conflitantes", g.Text, g.Conflicts)
		}
		kept = append(kept, *g)
	}
	return kept, moved
}

func edgeOrder(a, b Edge) int {
	return cmp.Or(cmp.Compare(a.From, b.From), cmp.Compare(a.To, b.To), cmp.Compare(a.Kind, b.Kind))
}

func (b *builder) finalEdges(nodes map[string]Node, moved map[string]string) ([]Edge, int) {
	merged := map[edgeKey]*Edge{}
	for key, e := range b.edges {
		from, to := key.from, key.to
		if m, ok := moved[from]; ok {
			from = m
		}
		if m, ok := moved[to]; ok {
			to = m
		}
		fn, tn := nodes[from], nodes[to]
		if from == to {
			continue
		}
		sources := slices.Clone(e.sources)
		slices.Sort(sources)
		k := edgeKey{from, to, key.kind}
		out := merged[k]
		if out == nil {
			out = &Edge{From: from, To: to, Kind: key.kind, State: e.state, Source: strings.Join(sources, "; ")}
			merged[k] = out
		} else {
			out.State = max(out.State, e.state)
			all := append(strings.Split(out.Source, "; "), sources...)
			slices.Sort(all)
			out.Source = strings.Join(slices.Compact(all), "; ")
		}
		if fn.Conflict() || tn.Conflict() {
			out.Conflict = true
		}
	}
	edges := make([]Edge, 0, len(merged))
	for _, e := range merged {
		if e.Conflict && e.State == appdiag.StateReady {
			e.State = appdiag.StateUnknown
		}
		e.Source = appdiag.Sanitize(e.Source)
		edges = append(edges, *e)
	}
	slices.SortFunc(edges, func(a, b Edge) int { return cmp.Or(cmp.Compare(b.State, a.State), edgeOrder(a, b)) })
	dropped := 0
	if len(edges) > MaxEdges {
		dropped = len(edges) - MaxEdges
		edges = edges[:MaxEdges]
	}
	slices.SortFunc(edges, edgeOrder)
	return edges, dropped
}

func (b *builder) sources(nodes []Node) []SourceCoverage {
	count := map[Kind]int{}
	for _, n := range nodes {
		count[n.Kind]++
	}
	ctlKind := workloadKind(b.in.App.Target.Kind)
	spec := b.in.SpecSource.Coverage
	out := []SourceCoverage{
		{Kind: KindIngress, Coverage: setCoverage(b.in.Network.Ingresses)},
		{Kind: KindService, Coverage: setCoverage(b.in.Network.Services)},
		{Kind: KindEndpointSlice, Coverage: setCoverage(b.in.Network.Slices)},
		{Kind: KindHPA, Coverage: b.in.App.HPASource.Coverage},
		{Kind: KindPDB, Coverage: b.in.App.PDBSource.Coverage},
		{Kind: KindPod, Coverage: b.in.App.PodSource.Coverage},
		{Kind: KindNode, Coverage: appdiag.WorstCoverage(spec, setCoverage(b.in.Network.Nodes))},
		{Kind: KindConfigMap, Coverage: appdiag.WorstCoverage(spec, b.in.ConfigSource.Coverage)},
		{Kind: KindSecret, Coverage: appdiag.WorstCoverage(spec, b.in.SecretSource.Coverage)},
		{Kind: KindPVC, Coverage: appdiag.WorstCoverage(spec, b.in.ClaimSource.Coverage)},
	}
	if b.in.App.Target.Kind != appdiag.KindPod {
		out = append(out, SourceCoverage{Kind: ctlKind, Coverage: b.in.App.ControllerSource.Coverage})
	}
	if ctlKind == KindDeployment {
		out = append(out, SourceCoverage{Kind: KindReplicaSet, Coverage: b.in.App.ReplicaSetSource.Coverage})
	}
	for i := range out {
		out[i].Count = count[out[i].Kind]
		if c, ok := b.degraded[out[i].Kind]; ok {
			out[i].Coverage = appdiag.WorstCoverage(out[i].Coverage, c)
		}
	}
	slices.SortFunc(out, func(a, c SourceCoverage) int { return cmp.Compare(kindRank(a.Kind), kindRank(c.Kind)) })
	return out
}

func (b *builder) finish(limit int) Graph {
	all := make([]Node, 0, len(b.nodes))
	for _, id := range sortedKeys(b.nodes) {
		all = append(all, b.nodes[id].node(id, b.budget))
	}
	kept, moved := capNodes(slices.Clone(all), limit)
	index := make(map[string]Node, len(kept))
	for _, n := range kept {
		index[n.ID] = n
	}
	edges, dropped := b.finalEdges(index, moved)
	admPartial, admTruncated := b.adm.gaps(b.gap)
	g := Graph{Target: b.diag.Target, Edges: edges, Truncated: len(moved) > 0 || dropped > 0 || b.diag.Truncated || b.rep.Truncated || b.truncated || admTruncated}
	if len(moved) > 0 {
		b.gap(fmt.Sprintf("%d nós agrupados pelo limite de %d", len(moved), limit))
	}
	if dropped > 0 {
		b.gap(fmt.Sprintf("%d arestas omitidas pelo limite de %d", dropped, MaxEdges))
	}
	for _, note := range b.rep.Notes {
		b.gap("rede: " + note)
	}
	g.Nodes = layout(kept, edges)
	g.Columns = columns(g.Nodes)
	g.Sources = b.sources(all)
	network := b.hiddenNetwork(g)
	if network != "" {
		b.gap(network)
	}
	g.State = appdiag.StateNotApplicable
	for _, n := range g.Nodes {
		g.State = max(g.State, n.State)
		if n.Conflict() || n.Coverage != appdiag.CoverageComplete {
			g.Partial = true
		}
	}
	for _, s := range g.Sources {
		if s.Coverage != appdiag.CoverageComplete {
			g.Partial = true
		}
	}
	g.Partial = g.Partial || g.Truncated || b.diag.Partial || admPartial || len(b.gaps) > 0
	g.Gaps = sortedKeys(b.gaps)
	if len(g.Gaps) > MaxGaps {
		g.Gaps, g.Truncated, g.Partial = g.Gaps[:MaxGaps], true, true
	}
	if g.Partial && g.State <= appdiag.StateUnknown {
		g.State, g.Reason = appdiag.StateUnknown, partialReason(g, network)
	}
	return g
}

var networkKinds = []Kind{KindIngress, KindService, KindEndpointSlice}

func (b *builder) hiddenNetwork(g Graph) string {
	l, ok := b.diag.Link(appdiag.LinkNetwork)
	if !ok || l.State == appdiag.StateReady || l.State == appdiag.StateNotApplicable {
		return ""
	}
	for _, n := range g.Nodes {
		if slices.Contains(n.Links, appdiag.LinkNetwork) {
			return ""
		}
	}
	for _, s := range g.Sources {
		if slices.Contains(networkKinds, s.Kind) && s.Coverage != appdiag.CoverageComplete {
			return fmt.Sprintf("elo de rede %s: %s com cobertura %s", l.State, s.Kind, s.Coverage)
		}
	}
	return fmt.Sprintf("elo de rede %s: cobertura %s", l.State, l.Coverage)
}

func partialReason(g Graph, network string) string {
	if network != "" {
		return network
	}
	for _, s := range g.Sources {
		if s.Coverage != appdiag.CoverageComplete {
			return fmt.Sprintf("%s com cobertura %s", s.Kind, s.Coverage)
		}
	}
	if len(g.Gaps) > 0 {
		return g.Gaps[0]
	}
	return "leitura parcial"
}

func columns(nodes []Node) []ColumnInfo {
	out := make([]ColumnInfo, ColumnConfig+1)
	for c := range out {
		out[c] = ColumnInfo{Column: Column(c), Label: Column(c).String()}
	}
	for _, n := range nodes {
		out[n.Position.Column].Rows++
	}
	return out
}

var placement = []Column{ColumnWorkload, ColumnRevisions, ColumnPods, ColumnNodes, ColumnConfig, ColumnService, ColumnEntry}

func layout(nodes []Node, edges []Edge) []Node {
	neighbors := map[string][]string{}
	for _, e := range edges {
		neighbors[e.From] = append(neighbors[e.From], e.To)
		neighbors[e.To] = append(neighbors[e.To], e.From)
	}
	byID := map[string]int{}
	for i, n := range nodes {
		byID[n.ID] = i
	}
	rank := map[string]float64{}
	anchor := func(id string) float64 {
		best := math.Inf(1)
		for _, other := range neighbors[id] {
			if r, ok := rank[other]; ok && r < best {
				best = r
			}
		}
		return best
	}
	out := make([]Node, 0, len(nodes))
	for _, col := range placement {
		var ids []int
		for i, n := range nodes {
			if columnOf(n.Kind) == col {
				ids = append(ids, i)
			}
		}
		keys := map[int]float64{}
		parents := map[int]string{}
		for _, i := range ids {
			keys[i] = anchor(nodes[i].ID)
			if nodes[i].Kind == KindService {
				parents[i] = nodes[i].Name
			}
		}
		for _, i := range ids {
			if nodes[i].Kind != KindEndpointSlice {
				continue
			}
			for _, other := range neighbors[nodes[i].ID] {
				j, ok := byID[other]
				if !ok || nodes[j].Kind != KindService {
					continue
				}
				if parents[i] == "" || keys[j] < keys[i] || keys[j] == keys[i] && nodes[j].Name < parents[i] {
					keys[i], parents[i] = keys[j], nodes[j].Name
				}
			}
		}
		slices.SortFunc(ids, func(a, c int) int {
			na, nc := nodes[a], nodes[c]
			return cmp.Or(cmp.Compare(boolRank(na.Group()), boolRank(nc.Group())), cmp.Compare(keys[a], keys[c]), cmp.Compare(parents[a], parents[c]), cmp.Compare(kindRank(na.Kind), kindRank(nc.Kind)), cmp.Compare(na.Name, nc.Name), cmp.Compare(na.ID, nc.ID))
		})
		for row, i := range ids {
			n := nodes[i]
			n.Position = Position{Column: col, Row: row}
			rank[n.ID] = float64(row)
			out = append(out, n)
		}
	}
	slices.SortFunc(out, func(a, c Node) int {
		return cmp.Or(cmp.Compare(a.Position.Column, c.Position.Column), cmp.Compare(a.Position.Row, c.Position.Row))
	})
	return out
}

func boolRank(v bool) int {
	if v {
		return 1
	}
	return 0
}
