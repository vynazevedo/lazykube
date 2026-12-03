package topology

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/vynazevedo/lazykube/internal/appdiag"
	"github.com/vynazevedo/lazykube/internal/data"
	"github.com/vynazevedo/lazykube/internal/netpath"
)

const (
	cancelStride = 256
	tickStride   = 8
)

func Build(ctx context.Context, in Input, now time.Time) (Graph, error) {
	if err := ctx.Err(); err != nil {
		return Graph{}, err
	}
	if !validTarget(in.App.Target) {
		return invalidTarget(in.App.Target), nil
	}
	adm := newAdmission(ctx)
	in = adm.input(in)
	if adm.err != nil {
		return Graph{}, adm.err
	}
	rep, err := netpath.AccessContext(ctx, in.Network, netTarget(in))
	if err != nil {
		return Graph{}, err
	}
	app := in.App
	app.Network = &rep
	app.NetworkSource.Coverage = appdiag.WorstCoverage(app.NetworkSource.Coverage, networkCoverage(in.Network))
	diag, err := appdiag.Analyze(ctx, app, now)
	if err != nil {
		return Graph{}, err
	}
	b := newBuilder(ctx, in, rep, diag, adm)
	if err := b.run(); err != nil {
		return Graph{}, err
	}
	g := b.finish(limitOf(in.MaxNodes))
	if err := ctx.Err(); err != nil {
		return Graph{}, err
	}
	return g, nil
}

func limitOf(n int) int {
	if n <= 0 || n > MaxNodes {
		return MaxNodes
	}
	return n
}

func netTarget(in Input) netpath.Target {
	t := in.App.Target
	out := netpath.Target{Kind: netpath.TargetWorkload, Namespace: t.Namespace, Name: t.Name, UID: t.UID, Labels: in.Labels, LabelsKnown: in.LabelsKnown}
	if t.Kind == appdiag.KindPod {
		out.Kind = netpath.TargetPod
	}
	return out
}

func setCoverage(s netpath.Set) appdiag.Coverage {
	switch s.State {
	case netpath.SetDenied:
		return appdiag.CoverageDenied
	case netpath.SetAbsent:
		return appdiag.CoverageNotServed
	case netpath.SetUnknown:
		return appdiag.CoverageUnknown
	}
	for _, r := range s.Rows {
		if r.Network == nil || r.Network.Truncated {
			return appdiag.CoveragePartial
		}
	}
	return appdiag.CoverageComplete
}

func networkCoverage(g netpath.Graph) appdiag.Coverage {
	return appdiag.WorstCoverage(setCoverage(g.Services), setCoverage(g.Slices), setCoverage(g.Ingresses), setCoverage(g.Pods))
}

func dumpKey(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return fmt.Sprintf("%#v", v)
	}
	return string(b)
}

func rowIdentity(r data.ResourceRow) string {
	if placeholder(r) {
		return ""
	}
	return identity(r.Ref.UID, r.Ref.Namespace, r.Ref.Name)
}

func identity(uid, namespace, name string) string {
	if uid != "" {
		return "uid:" + uid
	}
	if name == "" {
		return ""
	}
	return "nome:" + namespace + "/" + name
}

func nodeID(k Kind, namespace, ident string) string {
	return strconv.QuoteToASCII(string(k)) + "|" + strconv.QuoteToASCII(namespace) + "|" + strconv.QuoteToASCII(ident)
}

type version struct {
	src        any
	key        string
	uid        string
	name       string
	rv         string
	generation appdiag.Count
	state      appdiag.State
	coverage   appdiag.Coverage
	text       string
}

type nodeAcc struct {
	kind      Kind
	namespace string
	uid       string
	versions  []version
	links     map[appdiag.LinkID]bool
	extra     int
}

type edgeKey struct {
	from, to string
	kind     EdgeKind
}

type edgeAcc struct {
	state   appdiag.State
	sources []string
}

type builder struct {
	ctx       context.Context
	in        Input
	rep       netpath.Report
	diag      appdiag.Report
	ns        string
	nodes     map[string]*nodeAcc
	edges     map[edgeKey]*edgeAcc
	gaps      map[string]bool
	cited     map[string]appdiag.State
	citedBy   map[string][]appdiag.LinkID
	podFacts  map[string][]*data.PodFacts
	podRows   map[string][]data.ResourceRow
	podExtra  map[string]int
	pods      map[string][]appdiag.Pod
	podIDs    map[string]string
	owners    map[string]string
	ctlID     string
	ctl       *appdiag.Controller
	svcByName map[string]string
	adm       *admission
	budget    *budget
	ticks     int
	truncated bool
	degraded  map[Kind]appdiag.Coverage
}

func newBuilder(ctx context.Context, in Input, rep netpath.Report, diag appdiag.Report, adm *admission) *builder {
	b := &builder{degraded: map[Kind]appdiag.Coverage{}, adm: adm, budget: adm.budget, ctx: ctx, in: in, rep: rep, diag: diag, ns: in.App.Target.Namespace, nodes: map[string]*nodeAcc{}, edges: map[edgeKey]*edgeAcc{}, gaps: map[string]bool{}, cited: map[string]appdiag.State{}, citedBy: map[string][]appdiag.LinkID{}, podFacts: map[string][]*data.PodFacts{}, podRows: map[string][]data.ResourceRow{}, podExtra: map[string]int{}, pods: map[string][]appdiag.Pod{}, podIDs: map[string]string{}, owners: map[string]string{}, svcByName: map[string]string{}}
	for _, l := range append(slices.Clone(diag.Path), diag.Conditions...) {
		for _, e := range l.Evidence {
			if e.UID == "" {
				continue
			}
			b.cited[e.UID] = max(b.cited[e.UID], l.State)
			if !slices.Contains(b.citedBy[e.UID], l.ID) {
				b.citedBy[e.UID] = append(b.citedBy[e.UID], l.ID)
			}
		}
	}
	return b
}

func (b *builder) gap(text string) {
	if text != "" {
		b.gaps[appdiag.Sanitize(text)] = true
	}
}

func (b *builder) add(k Kind, namespace, uid, name string, v version, links ...appdiag.LinkID) string {
	id := nodeID(k, namespace, identity(uid, namespace, name))
	n := b.nodes[id]
	if n == nil {
		if len(b.nodes) >= maxPendingNodes {
			b.budget.cut["nós intermediários"] = true
			return ""
		}
		n = &nodeAcc{kind: k, namespace: appdiag.Sanitize(namespace), uid: appdiag.Sanitize(uid), links: map[appdiag.LinkID]bool{}}
		b.nodes[id] = n
	}
	v.name, v.uid, v.rv, v.text = appdiag.Sanitize(name), appdiag.Sanitize(cmp.Or(v.uid, uid)), appdiag.Sanitize(v.rv), appdiag.Sanitize(v.text)
	if v.coverage != appdiag.CoverageComplete && v.state == appdiag.StateReady {
		v.state = appdiag.StateUnknown
	}
	n.versions = append(n.versions, v)
	for _, l := range links {
		n.links[l] = true
	}
	for _, l := range b.citedBy[uid] {
		if uid != "" {
			n.links[l] = true
		}
	}
	return id
}

func (b *builder) link(from, to string, k EdgeKind, st appdiag.State, source string) {
	if from == "" || to == "" || from == to {
		return
	}
	key := edgeKey{from, to, k}
	e := b.edges[key]
	if e == nil {
		if len(b.edges) >= maxPendingEdges {
			b.budget.cut["arestas intermediárias"] = true
			return
		}
		e = &edgeAcc{state: st}
		b.edges[key] = e
	}
	e.state = max(e.state, st)
	if !slices.Contains(e.sources, source) {
		e.sources = append(e.sources, source)
	}
}

func (b *builder) degrade(k Kind, c appdiag.Coverage) {
	if old, ok := b.degraded[k]; ok {
		c = appdiag.WorstCoverage(old, c)
	}
	b.degraded[k] = c
}

func (b *builder) citedState(uid string, own appdiag.State) appdiag.State {
	if uid == "" {
		return own
	}
	return max(own, b.cited[uid])
}

func (b *builder) canceled(i int) bool {
	return i%cancelStride == 0 && b.ctx.Err() != nil
}

func (b *builder) tick() error {
	b.ticks++
	if b.ticks%tickStride == 0 {
		return b.ctx.Err()
	}
	return nil
}

func (b *builder) run() error {
	steps := []func() error{b.controller, b.replicaSets, b.podsAndOwners, b.services, b.endpointSlices, b.ingresses, b.hpas, b.pdbs, b.specs}
	for _, step := range steps {
		if err := step(); err != nil {
			return err
		}
		if err := b.ctx.Err(); err != nil {
			return err
		}
	}
	return nil
}

func workloadKind(k appdiag.Kind) Kind {
	switch k {
	case appdiag.KindDeployment:
		return KindDeployment
	case appdiag.KindStatefulSet:
		return KindStatefulSet
	case appdiag.KindDaemonSet:
		return KindDaemonSet
	}
	return Kind(appdiag.Sanitize(string(k)))
}

func generation(g int64) appdiag.Count {
	if g <= 0 {
		return appdiag.Count{}
	}
	return appdiag.N(g)
}

func (b *builder) controller() error {
	t := b.in.App.Target
	if t.Kind == appdiag.KindPod {
		if t.UID == "" {
			b.gap("alvo sem UID; nenhum objeto é associado")
		}
		return nil
	}
	rollout, _ := b.diag.Link(appdiag.LinkRollout)
	c := b.in.App.Controller
	src := b.in.App.ControllerSource.Coverage
	if t.UID == "" || c == nil || c.UID != t.UID || c.Namespace != t.Namespace || c.Name != t.Name || c.Kind != t.Kind {
		if t.UID == "" {
			b.gap("alvo sem UID; nenhum objeto é associado")
		} else {
			b.gap("controlador não lido ou de outra identidade")
		}
		b.ctlID = b.add(workloadKind(t.Kind), t.Namespace, t.UID, t.Name, version{src: "alvo", rv: t.ResourceVersion, state: appdiag.StateUnknown, coverage: appdiag.WorstCoverage(src, appdiag.CoverageUnknown), text: "controlador não lido"}, appdiag.LinkRollout)
		return nil
	}
	b.ctl = c
	st := b.citedState(c.UID, rollout.State)
	text := fmt.Sprintf("%s/%s prontos", c.Ready, c.Desired)
	if rollout.State != appdiag.StateReady {
		text = rollout.Text
	}
	b.ctlID = b.add(workloadKind(c.Kind), c.Namespace, c.UID, c.Name, version{src: c, rv: c.ResourceVersion, generation: generation(c.Generation), state: st, coverage: appdiag.WorstCoverage(src, rollout.Coverage), text: text}, appdiag.LinkRollout)
	b.owners[c.UID] = b.ctlID
	return nil
}

func groupBy[T any](bud *budget, items []T, id func(T) string) [][]T {
	index := map[string]int{}
	var out [][]T
	for _, it := range items {
		k := id(it)
		if k == "" {
			continue
		}
		if j, ok := index[k]; ok {
			out[j] = append(out[j], it)
			continue
		}
		index[k] = len(out)
		out = append(out, []T{it})
	}
	slices.SortFunc(out, func(a, c []T) int { return cmp.Compare(id(a[0]), id(c[0])) })
	for i, g := range out {
		if len(g) == 1 {
			continue
		}
		if len(g) > maxCopies || !bud.dump(dumpCost(g), "cópias da mesma identidade") {
			bud.cut["cópias da mesma identidade"] = true
			continue
		}
		keys := make([]string, len(g))
		for k, it := range g {
			keys[k] = dumpKey(it)
		}
		idx := make([]int, len(g))
		for k := range idx {
			idx[k] = k
		}
		slices.SortFunc(idx, func(a, c int) int { return cmp.Compare(keys[a], keys[c]) })
		sorted := make([]T, 0, len(g))
		for k, j := range idx {
			if k > 0 && keys[j] == keys[idx[k-1]] {
				continue
			}
			sorted = append(sorted, g[j])
		}
		out[i] = sorted
	}
	return out
}

func countState(replicas, ready appdiag.Count) appdiag.State {
	switch {
	case !replicas.Known || !ready.Known || replicas.Value < 0 || ready.Value < 0:
		return appdiag.StateUnknown
	case replicas.Value == 0:
		return appdiag.StateNotApplicable
	case ready.Value >= replicas.Value:
		return appdiag.StateReady
	}
	return appdiag.StateAttention
}

func (b *builder) replicaSets() error {
	if b.ctl == nil || b.ctl.Kind != appdiag.KindDeployment {
		return nil
	}
	src := b.in.App.ReplicaSetSource.Coverage
	for _, g := range groupBy(b.budget, b.in.App.ReplicaSets, func(r appdiag.ReplicaSet) string { return identity(r.UID, r.Namespace, r.Name) }) {
		if !slices.ContainsFunc(g, func(r appdiag.ReplicaSet) bool { return b.owners[r.OwnerUID] == b.ctlID }) {
			continue
		}
		var id string
		for _, r := range g {
			st := b.citedState(r.UID, countState(r.Replicas, r.Ready))
			id = b.add(KindReplicaSet, r.Namespace, r.UID, r.Name, version{src: r, state: st, coverage: src, text: fmt.Sprintf("rev %s · %s/%s prontas", r.Revision, r.Ready, r.Replicas)}, appdiag.LinkRollout)
		}
		for _, r := range g {
			if r.UID != "" {
				b.owners[r.UID] = id
			}
			if b.owners[r.OwnerUID] == b.ctlID {
				b.link(b.ctlID, id, EdgeControls, appdiag.StateReady, "ownerReferences.uid")
			}
		}
	}
	return nil
}

func podOwn(p appdiag.Pod, facts *data.PodFacts) appdiag.State {
	switch {
	case p.Phase == "Succeeded":
		return appdiag.StateNotApplicable
	case p.Phase == "Failed":
		return appdiag.StateBroken
	case p.Ready == "True" && facts != nil && facts.Terminating:
		return appdiag.StateDraining
	case p.Ready == "True":
		return appdiag.StateReady
	case p.Ready == "False":
		return appdiag.StateAttention
	}
	return appdiag.StateUnknown
}

func podText(p appdiag.Pod) string {
	parts := []string{cmp.Or(p.Phase, "fase não lida")}
	switch p.Ready {
	case "True":
		parts = append(parts, "Ready")
	case "False":
		parts = append(parts, "não Ready")
	default:
		parts = append(parts, "Ready não lido")
	}
	for _, c := range p.Containers {
		if c.WaitingReason != "" {
			parts = append(parts, c.WaitingReason)
			break
		}
	}
	return strings.Join(parts, " · ")
}

func (b *builder) mine(p appdiag.Pod) bool {
	t := b.in.App.Target
	if t.Kind == appdiag.KindPod {
		return p.UID != "" && p.UID == t.UID
	}
	_, ok := b.owners[p.OwnerUID]
	return ok
}

func (b *builder) podsAndOwners() error {
	uids := map[string]bool{}
	src := b.in.App.PodSource.Coverage
	for _, g := range groupBy(b.budget, b.in.App.Pods, func(p appdiag.Pod) string { return identity(p.UID, p.Namespace, p.Name) }) {
		if !slices.ContainsFunc(g, b.mine) {
			continue
		}
		for _, p := range g {
			uids[p.UID] = true
		}
		b.pods[identity(g[0].UID, g[0].Namespace, g[0].Name)] = g
	}
	for i, r := range b.in.Network.Pods.Rows {
		if b.canceled(i) {
			return b.ctx.Err()
		}
		if uids[r.Ref.UID] && r.Ref.UID != "" && r.Network != nil && r.Network.Pod != nil && !r.Network.Truncated {
			if b.podExtra[r.Ref.UID]++; len(b.podFacts[r.Ref.UID]) < maxCopies {
				b.podFacts[r.Ref.UID] = append(b.podFacts[r.Ref.UID], r.Network.Pod)
				b.podRows[r.Ref.UID] = append(b.podRows[r.Ref.UID], r)
			}
		}
	}
	if len(b.pods) > appdiag.MaxPods {
		src = appdiag.WorstCoverage(src, appdiag.CoveragePartial)
		b.gap(fmt.Sprintf("%d pods associados; o diagnóstico avalia só %d, então nenhum pod fica pronto por ele", len(b.pods), appdiag.MaxPods))
	}
	if t := b.in.App.Target; t.Kind == appdiag.KindPod && len(b.pods) == 0 {
		b.gap("pod alvo não lido")
		b.add(KindPod, t.Namespace, t.UID, t.Name, version{src: "alvo", rv: t.ResourceVersion, state: appdiag.StateUnknown, coverage: appdiag.WorstCoverage(src, appdiag.CoverageUnknown), text: "pod alvo não lido"}, appdiag.LinkPods)
	}
	for _, key := range sortedKeys(b.pods) {
		if err := b.tick(); err != nil {
			return err
		}
		g := b.pods[key]
		var id string
		for _, p := range g {
			for i, facts := range b.factsOf(p.UID) {
				copied := podCopy{Pod: p}
				if facts != nil {
					copied.Network = &b.podRows[p.UID][i]
				}
				st := b.citedState(p.UID, podOwn(p, facts))
				id = b.add(KindPod, p.Namespace, p.UID, p.Name, version{src: copied, rv: p.ResourceVersion, state: st, coverage: src, text: podText(p)}, appdiag.LinkPods)
			}
			if n := b.nodes[id]; n != nil && b.podExtra[p.UID] > maxCopies {
				n.extra = max(n.extra, b.podExtra[p.UID])
				b.budget.cut["cópias da mesma identidade"] = true
			}
		}
		b.podIDs[key] = id
		for _, p := range g {
			if owner, ok := b.owners[p.OwnerUID]; ok {
				b.link(owner, id, EdgeControls, appdiag.StateReady, "ownerReferences.uid")
			}
		}
	}
	return nil
}

type podCopy struct {
	Pod     appdiag.Pod
	Network *data.ResourceRow
}

func (b *builder) factsOf(uid string) []*data.PodFacts {
	if facts := b.podFacts[uid]; len(facts) > 0 {
		return facts
	}
	return []*data.PodFacts{nil}
}

func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

func labelsOf(p appdiag.Pod, facts *data.PodFacts) data.Labels {
	if facts != nil {
		return facts.Labels
	}
	out := make(data.Labels, 0, len(p.Labels))
	for _, k := range sortedKeys(p.Labels) {
		out = append(out, data.Label{Key: k, Value: p.Labels[k]})
	}
	return out
}

func routeFor(routes []appdiag.RouteVerdict, title string) (appdiag.RouteVerdict, bool) {
	title = appdiag.Sanitize(title)
	for _, r := range routes {
		if r.Title == title {
			return r, true
		}
	}
	return appdiag.RouteVerdict{}, false
}

func (b *builder) routeGap() appdiag.Coverage {
	if b.rep.Truncated || len(b.rep.Routes) > appdiag.MaxRoutes {
		return appdiag.CoveragePartial
	}
	return appdiag.CoverageUnknown
}

func (b *builder) services() error {
	set := b.in.Network.Services
	src := setCoverage(set)
	keys := sortedKeys(b.pods)
	labels := make(map[string][]data.Labels, len(keys))
	for _, key := range keys {
		for _, p := range b.pods[key] {
			for _, facts := range b.factsOf(p.UID) {
				labels[key] = append(labels[key], labelsOf(p, facts))
			}
		}
	}
	for _, g := range groupBy(b.budget, set.Rows, rowIdentity) {
		var selected []string
		readable := true
		cost := 0
		for _, r := range g {
			if r.Network != nil && r.Network.Service != nil && !r.Network.Truncated {
				cost += len(keys) * (1 + len(r.Network.Service.Selector))
			}
		}
		if err := b.tick(); err != nil {
			return err
		}
		if !b.budget.charge(cost, "seletores de Service") {
			return nil
		}
		for _, r := range g {
			if r.Network == nil || r.Network.Service == nil || r.Network.Truncated {
				readable = false
				continue
			}
			for _, key := range keys {
				for _, l := range labels[key] {
					if netpath.Selects(r.Network.Service.Selector, l) {
						selected = append(selected, key)
						break
					}
				}
			}
		}
		if !readable {
			b.gap("Service " + g[0].Ref.Name + " sem seletor legível na projeção")
		}
		if len(selected) == 0 {
			continue
		}
		var id string
		for _, r := range g {
			title := "Service " + r.Ref.Namespace + "/" + r.Ref.Name
			v := version{src: r, rv: r.Ref.ResourceVersion, state: appdiag.StateUnknown, coverage: appdiag.WorstCoverage(src, b.routeGap()), text: "rota não avaliada"}
			if rv, ok := routeFor(b.diag.Routes, title); ok {
				v.state, v.coverage, v.text = rv.State, appdiag.WorstCoverage(src, rv.Coverage), rv.Verdict
			}
			id = b.add(KindService, r.Ref.Namespace, r.Ref.UID, r.Ref.Name, v, appdiag.LinkNetwork)
		}
		b.svcByName[g[0].Ref.Name] = id
		for _, key := range selected {
			for _, p := range b.pods[key] {
				for _, facts := range b.factsOf(p.UID) {
					b.link(id, b.podIDs[key], EdgeSelects, readiness(p, facts), "spec.selector")
				}
			}
		}
	}
	return nil
}

func selectorSize(s *appdiag.Selector) int {
	if s == nil {
		return 0
	}
	n := len(s.MatchLabels)
	for _, e := range s.Expressions {
		n += 1 + len(e.Values)
	}
	return n
}

func readiness(p appdiag.Pod, facts *data.PodFacts) appdiag.State {
	st := podOwn(p, facts)
	if st == appdiag.StateBroken || st == appdiag.StateNotApplicable {
		return appdiag.StateAttention
	}
	return st
}

func (b *builder) endpointState(service string) (appdiag.State, bool) {
	title := "Service " + b.ns + "/" + service
	for _, r := range b.rep.Routes {
		if r.Title != title {
			continue
		}
		st, found := appdiag.StateReady, false
		for _, s := range r.Steps {
			if s.Kind == netpath.StepEndpoints {
				st, found = max(st, appdiag.StepState(s.Status)), true
			}
		}
		return st, found
	}
	return appdiag.StateUnknown, false
}

func (b *builder) endpointSlices() error {
	set := b.in.Network.Slices
	src := setCoverage(set)
	for _, g := range groupBy(b.budget, set.Rows, rowIdentity) {
		var owners []string
		for _, r := range g {
			if r.Network == nil || r.Network.Slice == nil || r.Network.Truncated {
				b.gap("EndpointSlice " + r.Ref.Name + " fora da projeção")
				continue
			}
			if svc, ok := b.svcByName[r.Network.Slice.Service]; ok {
				owners = append(owners, svc)
			}
		}
		if len(owners) == 0 {
			continue
		}
		var id string
		for _, r := range g {
			v := version{src: r, rv: r.Ref.ResourceVersion, state: appdiag.StateUnknown, coverage: appdiag.WorstCoverage(src, appdiag.CoveragePartial), text: "slice fora da projeção"}
			if r.Network != nil && r.Network.Slice != nil && !r.Network.Truncated {
				s := r.Network.Slice
				st, found := b.endpointState(s.Service)
				v.state, v.coverage, v.text = st, src, fmt.Sprintf("%s · %d de %d endpoints prontos · pods dos endpoints não ligados: targetRef sem UID", cmp.Or(s.AddressType, "família não lida"), s.Ready, s.Total)
				if !found {
					v.state, v.coverage = appdiag.StateUnknown, appdiag.WorstCoverage(src, b.routeGap())
				}
			}
			id = b.add(KindEndpointSlice, r.Ref.Namespace, r.Ref.UID, r.Ref.Name, v, appdiag.LinkNetwork)
		}
		for _, svc := range owners {
			b.link(svc, id, EdgeRoutes, b.versionState(id), "label kubernetes.io/service-name")
		}
	}
	return nil
}

func (b *builder) versionState(id string) appdiag.State {
	if b.nodes[id] == nil {
		return appdiag.StateUnknown
	}
	st := appdiag.StateNotApplicable
	for _, v := range b.nodes[id].versions {
		st = max(st, v.state)
	}
	return st
}

func backendsOf(ing *data.IngressFacts) []struct {
	data.IngressBackend
	source string
} {
	var out []struct {
		data.IngressBackend
		source string
	}
	if ing.Default != nil {
		out = append(out, struct {
			data.IngressBackend
			source string
		}{*ing.Default, "spec.defaultBackend"})
	}
	for _, r := range ing.Rules {
		for _, p := range r.Paths {
			out = append(out, struct {
				data.IngressBackend
				source string
			}{p.Backend, "spec.rules[].backend"})
		}
	}
	return out
}

func ingressRoutes(routes []appdiag.RouteVerdict, namespace, name, service string) (appdiag.State, appdiag.Coverage, string, bool) {
	prefix := appdiag.Sanitize("Ingress " + namespace + "/" + name + " ")
	st, cov, text, found := appdiag.StateReady, appdiag.CoverageComplete, "", false
	for _, r := range routes {
		if !strings.HasPrefix(r.Title, prefix) {
			continue
		}
		if service != "" {
			i := strings.LastIndex(r.Title, " para ")
			if i < 0 {
				continue
			}
			target, _, _ := strings.Cut(r.Title[i+len(" para "):], ":")
			if target != appdiag.Sanitize(service) {
				continue
			}
		}
		if !found || r.State > st {
			text = r.Verdict
		}
		st, cov, found = max(st, r.State), appdiag.WorstCoverage(cov, r.Coverage), true
	}
	return st, cov, text, found
}

func (b *builder) ingresses() error {
	set := b.in.Network.Ingresses
	src := setCoverage(set)
	for _, g := range groupBy(b.budget, set.Rows, rowIdentity) {
		type hop struct{ service, source string }
		var hops []hop
		for _, r := range g {
			if r.Network == nil || r.Network.Ingress == nil || r.Network.Truncated {
				b.gap("Ingress " + r.Ref.Name + " fora da projeção")
				continue
			}
			for _, be := range backendsOf(r.Network.Ingress) {
				if _, ok := b.svcByName[be.Service]; ok && be.Resource == "" {
					hops = append(hops, hop{be.Service, be.source})
				}
			}
		}
		if len(hops) == 0 {
			continue
		}
		var id string
		for _, r := range g {
			v := version{src: r, rv: r.Ref.ResourceVersion, state: appdiag.StateUnknown, coverage: appdiag.WorstCoverage(src, b.routeGap()), text: "rota não avaliada"}
			if st, cov, text, ok := ingressRoutes(b.diag.Routes, r.Ref.Namespace, r.Ref.Name, ""); ok {
				v.state, v.coverage, v.text = st, appdiag.WorstCoverage(src, cov), text
			}
			id = b.add(KindIngress, r.Ref.Namespace, r.Ref.UID, r.Ref.Name, v, appdiag.LinkNetwork)
		}
		for _, h := range hops {
			st, _, _, ok := ingressRoutes(b.diag.Routes, g[0].Ref.Namespace, g[0].Ref.Name, h.service)
			if !ok {
				st = appdiag.StateUnknown
			}
			b.link(id, b.svcByName[h.service], EdgeRoutes, st, h.source)
		}
	}
	return nil
}

func (b *builder) hpas() error {
	if b.ctl == nil {
		return nil
	}
	src := b.in.App.HPASource.Coverage
	for _, g := range groupBy(b.budget, b.in.App.HPAs, func(h appdiag.HPA) string { return identity(h.UID, "", h.Name) }) {
		if !slices.ContainsFunc(g, func(h appdiag.HPA) bool {
			return h.TargetKind == string(b.ctl.Kind) && h.TargetName == b.ctl.Name
		}) {
			continue
		}
		var id string
		for _, h := range g {
			st := appdiag.StateUnknown
			if s, ok := b.cited[h.UID]; ok && h.UID != "" {
				st = s
			}
			id = b.add(KindHPA, b.ctl.Namespace, h.UID, h.Name, version{src: h, generation: generation(h.Generation), state: st, coverage: src, text: fmt.Sprintf("%s a %s · atual %s", h.Min, h.Max, h.Current)}, appdiag.LinkHPA)
		}
		b.link(id, b.ctlID, EdgeScales, b.versionState(id), "spec.scaleTargetRef")
	}
	return nil
}

func (b *builder) pdbs() error {
	src := b.in.App.PDBSource.Coverage
	keys := sortedKeys(b.pods)
	for _, g := range groupBy(b.budget, b.in.App.PDBs, func(p appdiag.PDB) string { return identity(p.UID, "", p.Name) }) {
		type hit struct {
			pod   string
			state appdiag.State
		}
		var hits []hit
		cost := 0
		for _, d := range g {
			cost += len(keys) * (1 + selectorSize(d.Selector))
		}
		if err := b.tick(); err != nil {
			return err
		}
		if !b.budget.charge(cost, "seletores de PDB") {
			return nil
		}
		for _, d := range g {
			for _, key := range keys {
				for _, p := range b.pods[key] {
					ok, known := d.Selector.Matches(p.Labels)
					switch {
					case !known:
						hits = append(hits, hit{key, appdiag.StateUnknown})
					case ok:
						hits = append(hits, hit{key, appdiag.StateReady})
					}
				}
			}
		}
		if len(hits) == 0 {
			continue
		}
		var id string
		for _, d := range g {
			st := appdiag.StateUnknown
			if s, ok := b.cited[d.UID]; ok && d.UID != "" {
				st = s
			}
			id = b.add(KindPDB, b.ns, d.UID, d.Name, version{src: d, generation: generation(d.Generation), state: st, coverage: src, text: fmt.Sprintf("disruptionsAllowed %s · saudáveis %s/%s", d.DisruptionsAllowed, d.CurrentHealthy, d.DesiredHealthy)}, appdiag.LinkPDB)
		}
		for _, h := range hits {
			b.link(id, b.podIDs[h.pod], EdgeSelects, h.state, "spec.selector")
		}
	}
	return nil
}
