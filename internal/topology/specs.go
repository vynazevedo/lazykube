package topology

import (
	"fmt"
	"slices"

	"github.com/vynazevedo/lazykube/internal/appdiag"
	"github.com/vynazevedo/lazykube/internal/data"
)

func (b *builder) clipRefs(k Kind, refs []string) ([]string, bool) {
	if len(refs) > maxRefsPerKind {
		b.degrade(k, appdiag.CoverageUnknown)
		return nil, true
	}
	if !b.budget.charge(len(refs), "referências de pod") {
		return nil, true
	}
	cut := false
	out := slices.Clone(refs)
	slices.Sort(out)
	out = slices.Compact(out)
	out = slices.DeleteFunc(out, func(s string) bool {
		if s != "" && !validName(s, maxName) {
			b.adm.rejected["referências de pod"]++
			b.degrade(k, appdiag.CoveragePartial)
			return true
		}
		return s == ""
	})
	if len(out) > maxReferences {
		out, cut = out[:maxReferences], true
	}
	return out, cut
}

func (b *builder) specs() error {
	podByUID := map[string]string{}
	for key, g := range b.pods {
		for _, p := range g {
			if p.UID != "" {
				podByUID[p.UID] = key
			}
		}
	}
	nodes := map[string][]data.ResourceRow{}
	for i, r := range b.in.Network.Nodes.Rows {
		if b.canceled(i) {
			return b.ctx.Err()
		}
		nodes[r.Ref.Name] = append(nodes[r.Ref.Name], r)
	}
	m := mounter{b: b, ids: map[string]string{}, configs: byName(b.in.ConfigMaps, func(o Object) Object { return o }), secrets: byName(b.in.Secrets, func(o Object) Object { return o }), claims: byName(b.in.Claims, func(c Claim) Object { return c.Object }), nodes: nodes}
	withSpec := map[string]bool{}
	clipped := 0
	type planned struct {
		pod, node       string
		cms, secs, pvcs []string
	}
	var plan []planned
	for _, g := range groupBy(b.budget, b.in.Specs, func(s PodSpec) string { return identity(s.UID, s.Namespace, s.Name) }) {
		if err := b.tick(); err != nil {
			return err
		}
		key, ok := podByUID[g[0].UID]
		if !ok || g[0].UID == "" {
			continue
		}
		withSpec[key] = true
		pod := b.podIDs[key]
		if pod == "" {
			continue
		}
		if len(g) > 1 {
			b.nodes[pod].extra = max(b.nodes[pod].extra, len(g))
			b.gap("spec do pod " + minName(g) + " com cópias conflitantes")
		}
		for _, s := range g {
			p := planned{pod: pod, node: s.Node}
			var cut1, cut2, cut3 bool
			p.cms, cut1 = b.clipRefs(KindConfigMap, s.ConfigMaps)
			p.secs, cut2 = b.clipRefs(KindSecret, s.Secrets)
			p.pvcs, cut3 = b.clipRefs(KindPVC, s.Claims)
			if cut1 || cut2 || cut3 {
				b.truncated = true
				clipped++
			}
			plan = append(plan, p)
		}
	}
	cmSrc, secSrc, pvcSrc := b.kindCoverage(KindConfigMap, b.in.ConfigSource.Coverage), b.kindCoverage(KindSecret, b.in.SecretSource.Coverage), b.kindCoverage(KindPVC, b.in.ClaimSource.Coverage)
	for _, p := range plan {
		if p.node != "" {
			m.scheduled(p.pod, p.node)
		}
		for _, name := range p.cms {
			m.mount(p.pod, KindConfigMap, name, cmSrc, "spec.volumes ou env")
		}
		for _, name := range p.secs {
			m.mount(p.pod, KindSecret, name, secSrc, "spec.volumes ou env, somente o nome")
		}
		for _, name := range p.pvcs {
			m.mount(p.pod, KindPVC, name, pvcSrc, "spec.volumes[].persistentVolumeClaim")
		}
	}
	if clipped > 0 {
		b.gap(fmt.Sprintf("%d specs de pod com referências acima do limite", clipped))
	}
	missing := 0
	for key := range b.pods {
		if !withSpec[key] {
			missing++
		}
	}
	if missing > 0 && b.in.SpecSource.Coverage == appdiag.CoverageComplete {
		b.gap(fmt.Sprintf("%d pods sem spec lida", missing))
	}
	if c := b.in.SpecSource.Coverage; c != appdiag.CoverageComplete {
		b.gap("specs de pod com cobertura " + c.String() + "; nodes e configuração podem faltar")
	}
	return nil
}

func (b *builder) kindCoverage(k Kind, declared appdiag.Coverage) appdiag.Coverage {
	if c, ok := b.degraded[k]; ok {
		return appdiag.WorstCoverage(declared, c)
	}
	return declared
}

func minName(g []PodSpec) string {
	name := g[0].Name
	for _, s := range g[1:] {
		name = min(name, s.Name)
	}
	return name
}

func byName[T any](items []T, obj func(T) Object) map[string][]T {
	out := map[string][]T{}
	for _, it := range items {
		o := obj(it)
		out[o.Name] = append(out[o.Name], it)
	}
	return out
}

type mounter struct {
	b       *builder
	ids     map[string]string
	configs map[string][]Object
	secrets map[string][]Object
	claims  map[string][]Claim
	nodes   map[string][]data.ResourceRow
}

func nodeState(r data.ResourceRow) (appdiag.State, string) {
	if r.Network == nil || r.Network.Node == nil || r.Network.Truncated {
		return appdiag.StateUnknown, "node fora da projeção"
	}
	switch r.Network.Node.Ready {
	case data.TriTrue:
		return appdiag.StateReady, "Ready"
	case data.TriFalse:
		return appdiag.StateBroken, "não Ready"
	}
	return appdiag.StateUnknown, "Ready não lido"
}

func (m mounter) scheduled(pod, name string) {
	key := string(KindNode) + "|" + name
	id, ok := m.ids[key]
	if !ok {
		id = m.b.addNode(name, m.nodes[name])
		m.ids[key] = id
	}
	m.b.link(pod, id, EdgeSchedules, m.b.versionState(id), "spec.nodeName")
}

func (b *builder) addNode(name string, rows []data.ResourceRow) string {
	set := b.in.Network.Nodes
	src := setCoverage(set)
	var id string
	if len(rows) == 0 {
		v := version{src: "ausente", state: appdiag.StateUnknown, coverage: unread(src), text: "node não lido"}
		if src == appdiag.CoverageComplete {
			v.state, v.coverage, v.text = appdiag.StateBroken, src, "node não encontrado na lista lida"
		}
		id = b.add(KindNode, "", "", name, v)
	}
	for _, r := range groupBy(b.budget, rows, func(r data.ResourceRow) string { return r.Ref.Name }) {
		for _, c := range r {
			st, text := nodeState(c)
			id = b.add(KindNode, "", "", name, version{src: c, uid: c.Ref.UID, rv: c.Ref.ResourceVersion, state: st, coverage: src, text: text})
		}
	}
	return id
}

func unread(src appdiag.Coverage) appdiag.Coverage {
	if appdiag.Current(src) {
		return appdiag.WorstCoverage(src, appdiag.CoverageUnknown)
	}
	return src
}

func claimState(phase string) (appdiag.State, string) {
	switch phase {
	case "Bound":
		return appdiag.StateReady, "Bound"
	case "Pending":
		return appdiag.StateAttention, "Pending"
	case "Lost":
		return appdiag.StateBroken, "Lost"
	}
	return appdiag.StateUnknown, "fase não lida"
}

func (m mounter) mount(pod string, k Kind, name string, src appdiag.Coverage, source string) {
	key := string(k) + "|" + name
	id, ok := m.ids[key]
	if !ok {
		var objs []Object
		var claims []Claim
		switch k {
		case KindConfigMap:
			objs = m.configs[name]
		case KindSecret:
			objs = m.secrets[name]
		default:
			claims = m.claims[name]
		}
		id = m.b.addObject(k, name, objs, claims, src)
		m.ids[key] = id
	}
	m.b.link(pod, id, EdgeMounts, m.b.versionState(id), source)
}

func (b *builder) addObject(k Kind, name string, objs []Object, claims []Claim, src appdiag.Coverage) string {
	type found struct {
		obj   Object
		src   any
		state appdiag.State
		text  string
	}
	var hits []found
	for _, o := range objs {
		hits = append(hits, found{o, o, appdiag.StateReady, "presente"})
	}
	for _, c := range claims {
		st, text := claimState(c.Phase)
		hits = append(hits, found{c.Object, c, st, text})
	}
	var id string
	if len(hits) == 0 {
		v := version{src: "ausente", state: appdiag.StateUnknown, coverage: unread(src), text: "não lido"}
		if src == appdiag.CoverageComplete {
			v.state, v.coverage, v.text = appdiag.StateBroken, src, "não encontrado no namespace"
		}
		id = b.add(k, b.ns, "", name, v)
	}
	for _, h := range hits {
		id = b.add(k, b.ns, "", name, version{src: h.src, uid: h.obj.UID, rv: h.obj.ResourceVersion, state: h.state, coverage: src, text: h.text})
	}
	return id
}
