package appdiag

import (
	"cmp"
	"context"
	"slices"
	"time"

	"github.com/vynazevedo/lazykube/internal/netpath"
)

type part struct {
	path      []Link
	conds     []Link
	routes    []RouteVerdict
	entries   []Entry
	truncated bool
}

func grouped[T any](items []T, id func(T) string) [][]T {
	index := map[string]int{}
	var gs [][]*keyed[T]
	for _, it := range items {
		k := id(it)
		if k != "" {
			if j, ok := index[k]; ok {
				gs[j] = append(gs[j], &keyed[T]{v: it})
				continue
			}
			index[k] = len(gs)
		}
		gs = append(gs, []*keyed[T]{{v: it}})
	}
	out := make([][]T, len(gs))
	for n, g := range gs {
		if len(g) > 1 {
			slices.SortFunc(g, func(a, b *keyed[T]) int { return cmp.Compare(a.key(), b.key()) })
			g = slices.CompactFunc(g, func(a, b *keyed[T]) bool { return a.key() == b.key() })
		}
		out[n] = make([]T, len(g))
		for k, e := range g {
			out[n][k] = e.v
		}
	}
	return out
}

func choose[T any](gs [][]T, i int) []T {
	out := make([]T, len(gs))
	for n, g := range gs {
		out[n] = g[i%len(g)]
	}
	return out
}

func widest[T any](gs [][]T) int {
	k := 1
	for _, g := range gs {
		k = max(k, len(g))
	}
	return k
}

type plan struct {
	ctl    [][]Controller
	jobs   [][]Controller
	pods   [][]Pod
	events [][]Event
	rs     [][]ReplicaSet
	hpas   [][]HPA
	pdbs   [][]PDB
	quotas [][]Quota
	limits [][]LimitRange
	routes [][]netpath.Route
}

func variants(pods []Pod) []Pod {
	var out []Pod
	for _, p := range pods {
		cs := grouped(p.Containers, containerIdentity)
		for m := range widest(cs) {
			q := p
			q.Containers = choose(cs, m)
			out = append(out, q)
		}
	}
	return out
}

func newPlan(in Input) plan {
	copies, others := controllerCopies(in)
	p := plan{
		jobs:   grouped(others, ctlIdentity),
		pods:   grouped(variants(in.Pods), podIdentity),
		events: grouped(in.Events, eventIdentity),
		rs:     grouped(in.ReplicaSets, rsIdentity),
		hpas:   grouped(in.HPAs, hpaIdentity),
		pdbs:   grouped(in.PDBs, pdbIdentity),
		quotas: grouped(in.Quotas, quotaIdentity),
		limits: grouped(in.Limits, limitIdentity),
	}
	if len(copies) > 0 {
		p.ctl = grouped(copies, func(Controller) string { return "controlador" })
	}
	if in.Network != nil {
		p.routes = grouped(in.Network.Routes, routeIdentity)
	}
	return p
}

func (p plan) width() int {
	return max(widest(p.ctl), widest(p.jobs), widest(p.pods), widest(p.events), widest(p.rs), widest(p.hpas), widest(p.pdbs), widest(p.quotas), widest(p.limits), widest(p.routes))
}

func (p plan) view(in Input, i int) Input {
	v := in
	if len(p.ctl) > 0 {
		c := choose(p.ctl, i)[0]
		v.Controller = &c
	}
	v.Jobs, v.Pods, v.Events = choose(p.jobs, i), choose(p.pods, i), choose(p.events, i)
	v.ReplicaSets, v.HPAs, v.PDBs = choose(p.rs, i), choose(p.hpas, i), choose(p.pdbs, i)
	v.Quotas, v.Limits = choose(p.quotas, i), choose(p.limits, i)
	if in.Network != nil {
		net := *in.Network
		net.Routes = choose(p.routes, i)
		v.Network = &net
	}
	return normalize(v)
}

func views(in Input, cs []conflict) []Input {
	if len(cs) == 0 {
		return []Input{in}
	}
	p := newPlan(in)
	k := p.width()
	out := make([]Input, k)
	for i := range k {
		out[i] = p.view(in, i)
	}
	return out
}

func evaluate(ctx context.Context, f facts) (part, error) {
	p := part{truncated: f.truncated}
	for _, step := range []func(facts) Link{admission, scheduling, podsLink, probes, rollout} {
		p.path = append(p.path, step(f))
		if err := ctx.Err(); err != nil {
			return part{}, err
		}
	}
	network, routes, cut := networkLink(f)
	p.path = append(p.path, network)
	p.routes, p.truncated = routes, p.truncated || cut
	p.conds = []Link{hpaLink(f), pdbLink(f)}
	p.entries = entries(f)
	return p, nil
}

func union[T any](lists ...[]T) []T {
	seen := map[string]bool{}
	var out []T
	for _, l := range lists {
		for _, it := range l {
			if d := dumpOf(it); !seen[d] {
				seen[d] = true
				out = append(out, it)
			}
		}
	}
	return out
}

func mergeLinks(parts []part, get func(part) []Link) []Link {
	out := slices.Clone(get(parts[0]))
	if len(parts) == 1 {
		return out
	}
	for j := range out {
		best := get(parts[0])[j]
		evidence := [][]Evidence{nil}
		cov := best.Coverage
		for _, p := range parts {
			l := get(p)[j]
			if l.State > best.State {
				best = l
			}
			cov = worst(cov, l.Coverage)
			evidence = append(evidence, l.Evidence)
		}
		evidence[0] = best.Evidence
		best.Evidence, best.Coverage = union(evidence...), cov
		if best.State == StateReady {
			best = settle(best, best.ID.Label())
		}
		out[j] = best
	}
	return out
}

func mergeRoutes(parts []part) []RouteVerdict {
	out := slices.Clone(parts[0].routes)
	if len(parts) == 1 {
		return out
	}
	for j := range out {
		best := parts[0].routes[j]
		gaps := [][]string{nil}
		cov := best.Coverage
		for _, p := range parts {
			r := p.routes[j]
			if r.State > best.State {
				best = r
			}
			cov = worst(cov, r.Coverage)
			gaps = append(gaps, r.Gaps)
		}
		gaps[0] = best.Gaps
		best.Gaps, best.Coverage = union(gaps...), cov
		out[j] = readyRoute(best)
	}
	return out
}

func readyRoute(rv RouteVerdict) RouteVerdict {
	if rv.State == StateReady && rv.Coverage != CoverageComplete {
		rv.State = StateUnknown
		rv.Verdict = "Rede: indeterminado, cobertura " + rv.Coverage.String() + "."
		rv.head, rv.tail = rv.Verdict, ""
	}
	return rv
}

func qualifyRoutes(routes []RouteVerdict, cs []conflict) {
	for i := range routes {
		rv := &routes[i]
		if !slices.ContainsFunc(cs, func(c conflict) bool { return c.kind == "Rota" && safe(c.name) == rv.Title }) {
			continue
		}
		rv.Gaps = append(rv.Gaps, "cópias conflitantes da mesma rota")
		rv.Coverage = worst(rv.Coverage, CoveragePartial)
		if rv.State == StateReady {
			rv.State, rv.Verdict = StateUnknown, "Rede: rota com cópias conflitantes; indeterminado."
			rv.head, rv.tail = rv.Verdict, ""
		}
	}
}

func assemble(ctx context.Context, in Input, f facts, now time.Time) (Report, error) {
	cs, mixed := detectConflicts(f)
	var parts []part
	for _, v := range views(in, cs) {
		fv, err := relate(ctx, v)
		if err != nil {
			return Report{}, err
		}
		fv.mixed = mixed
		p, err := evaluate(ctx, fv)
		if err != nil {
			return Report{}, err
		}
		parts = append(parts, p)
	}
	r := Report{Target: safeTarget(in.Target), Truncated: f.truncated}
	r.Path = mergeLinks(parts, func(p part) []Link { return p.path })
	r.Conditions = mergeLinks(parts, func(p part) []Link { return p.conds })
	r.Routes = mergeRoutes(parts)
	var all [][]Entry
	for _, p := range parts {
		r.Truncated = r.Truncated || p.truncated
		all = append(all, p.entries)
	}
	for i := range r.Path {
		qualify(&r.Path[i], cs)
	}
	for i := range r.Conditions {
		qualify(&r.Conditions[i], cs)
	}
	qualifyRoutes(r.Routes, cs)
	var cut bool
	timed := all[0]
	if len(all) > 1 {
		timed = union(all...)
	}
	r.Timeline, cut = window(timed, now)
	shown := capEvidence(&r) || cut
	r.Truncated = r.Truncated || shown
	conclude(&r, shown)
	return r, nil
}
