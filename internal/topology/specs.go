package topology

import (
	"slices"

	"github.com/vynazevedo/lazykube/internal/appdiag"
	"github.com/vynazevedo/lazykube/internal/data"
)

func clipRefs(refs []string) []string {
	out := slices.Clone(refs)
	slices.Sort(out)
	out = slices.Compact(out)
	out = slices.DeleteFunc(out, func(s string) bool { return s == "" })
	if len(out) > maxReferences {
		out = out[:maxReferences]
	}
	return out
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
	configs, secrets, claims := byName(b.ns, b.in.ConfigMaps, func(o Object) Object { return o }), byName(b.ns, b.in.Secrets, func(o Object) Object { return o }), byName(b.ns, b.in.Claims, func(c Claim) Object { return c.Object })
	for _, g := range groupBy(b.in.Specs, func(s PodSpec) string { return identity(s.UID, s.Namespace, s.Name) }) {
		key, ok := podByUID[g[0].UID]
		if !ok || g[0].UID == "" {
			continue
		}
		pod := b.podIDs[key]
		mine := slices.DeleteFunc(slices.Clone(g), func(s PodSpec) bool { return s.Namespace != b.ns })
		if len(mine) == 0 {
			continue
		}
		if len(mine) > 1 {
			b.nodes[pod].extra = max(b.nodes[pod].extra, len(mine))
			b.gap("spec do pod " + mine[0].Name + " com cópias conflitantes")
		}
		for _, s := range mine {
			if s.Node != "" {
				b.scheduled(pod, s.Node, nodes[s.Node])
			}
			for _, name := range clipRefs(s.ConfigMaps) {
				b.mount(pod, KindConfigMap, name, configs[name], nil, b.in.ConfigSource.Coverage, "spec.volumes ou env")
			}
			for _, name := range clipRefs(s.Secrets) {
				b.mount(pod, KindSecret, name, secrets[name], nil, b.in.SecretSource.Coverage, "spec.volumes ou env, somente o nome")
			}
			for _, name := range clipRefs(s.Claims) {
				b.mount(pod, KindPVC, name, nil, claims[name], b.in.ClaimSource.Coverage, "spec.volumes[].persistentVolumeClaim")
			}
			if len(s.ConfigMaps) > maxReferences || len(s.Secrets) > maxReferences || len(s.Claims) > maxReferences {
				b.gap("pod " + s.Name + " com referências acima do limite")
			}
		}
	}
	return nil
}

func byName[T any](namespace string, items []T, obj func(T) Object) map[string][]T {
	out := map[string][]T{}
	for _, it := range items {
		if o := obj(it); o.Namespace == namespace {
			out[o.Name] = append(out[o.Name], it)
		}
	}
	return out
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

func (b *builder) scheduled(pod, name string, rows []data.ResourceRow) {
	set := b.in.Network.Nodes
	src := setCoverage(set)
	var id string
	if len(rows) == 0 {
		v := version{src: "ausente", state: appdiag.StateUnknown, coverage: appdiag.WorstCoverage(src, appdiag.CoverageUnknown), text: "node não lido"}
		if src == appdiag.CoverageComplete {
			v.state, v.coverage, v.text = appdiag.StateBroken, src, "node não encontrado na lista lida"
		}
		id = b.add(KindNode, "", "", name, v)
	}
	for _, r := range groupBy(rows, func(r data.ResourceRow) string { return r.Ref.Name }) {
		for _, c := range r {
			st, text := nodeState(c)
			id = b.add(KindNode, "", "", name, version{src: c, uid: c.Ref.UID, rv: c.Ref.ResourceVersion, state: st, coverage: src, text: text})
		}
	}
	b.link(pod, id, EdgeSchedules, b.versionState(id), "spec.nodeName")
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

func (b *builder) mount(pod string, k Kind, name string, objs []Object, claims []Claim, src appdiag.Coverage, source string) {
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
		v := version{src: "ausente", state: appdiag.StateUnknown, coverage: appdiag.WorstCoverage(src, appdiag.CoverageUnknown), text: "não lido"}
		if src == appdiag.CoverageComplete {
			v.state, v.coverage, v.text = appdiag.StateBroken, src, "não encontrado no namespace"
		}
		id = b.add(k, b.ns, "", name, v)
	}
	for _, h := range hits {
		id = b.add(k, b.ns, "", name, version{src: h.src, uid: h.obj.UID, rv: h.obj.ResourceVersion, state: h.state, coverage: src, text: h.text})
	}
	b.link(pod, id, EdgeMounts, b.versionState(id), source)
}
