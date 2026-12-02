package appdiag

import (
	"cmp"
	"context"
	"slices"
	"time"

	"github.com/vynazevedo/lazykube/internal/netpath"
)

const batch = 256

type facts struct {
	in        Input
	ctl       *Controller
	ctlStale  string
	owners    map[string]bool
	pods      []Pod
	podCover  Coverage
	events    []Event
	evCover   Coverage
	truncated bool
	conflicts []conflict
	mixed     podSet
}

func Analyze(ctx context.Context, in Input, now time.Time) (Report, error) {
	in = normalize(in)
	if err := ctx.Err(); err != nil {
		return Report{}, err
	}
	f, err := relate(ctx, in)
	if err != nil {
		return Report{}, err
	}
	f.conflicts, f.mixed = detectConflicts(f)
	r := Report{Target: safeTarget(in.Target), Truncated: f.truncated}
	for _, step := range []func(facts) Link{admission, scheduling, podsLink, probes, rollout} {
		r.Path = append(r.Path, step(f))
		if err := ctx.Err(); err != nil {
			return Report{}, err
		}
	}
	network, routes, cut := networkLink(f)
	r.Path = append(r.Path, network)
	r.Routes = routes
	r.Truncated = r.Truncated || cut
	r.Conditions = []Link{hpaLink(f), pdbLink(f)}
	for i := range r.Path {
		qualify(&r.Path[i], f.conflicts)
	}
	for i := range r.Conditions {
		qualify(&r.Conditions[i], f.conflicts)
	}
	r.Timeline, cut = timeline(f, now)
	shown := capEvidence(&r) || cut
	r.Truncated = r.Truncated || shown
	conclude(&r, shown)
	if err := ctx.Err(); err != nil {
		return Report{}, err
	}
	return r, nil
}

func byName[T any](name func(T) string, uid func(T) string, key func(T) string) func(a, b T) int {
	return func(a, b T) int {
		if c := cmp.Or(cmp.Compare(name(a), name(b)), cmp.Compare(uid(a), uid(b))); c != 0 {
			return c
		}
		return cmp.Compare(key(a), key(b))
	}
}

func sortConditions(cs []Condition) []Condition {
	cs = slices.Clone(cs)
	slices.SortFunc(cs, func(a, b Condition) int {
		return cmp.Or(cmp.Compare(a.Type, b.Type), cmp.Compare(a.Status, b.Status), cmp.Compare(a.Reason, b.Reason), cmp.Compare(a.Message, b.Message), a.At.Compare(b.At))
	})
	return compact(cs, func(c Condition) string { return c.Type + "/" + c.Status })
}

func sortImages(is []Image) []Image {
	is = slices.Clone(is)
	slices.SortFunc(is, func(a, b Image) int {
		return cmp.Or(cmp.Compare(a.Container, b.Container), cmp.Compare(a.Image, b.Image))
	})
	return compact(is, func(i Image) string { return i.Container })
}

func valid(c Count) Count {
	if c.Known && c.Value < 0 {
		return Count{}
	}
	return c
}

func validAll(cs ...*Count) {
	for _, c := range cs {
		*c = valid(*c)
	}
}

func normalController(c *Controller) *Controller {
	if c == nil {
		return nil
	}
	out := *c
	out.Images, out.Conditions = sortImages(c.Images), sortConditions(c.Conditions)
	validAll(&out.Desired, &out.Updated, &out.Ready, &out.Available, &out.Partition, &out.Active, &out.Succeeded, &out.Failed)
	return &out
}

func validContainer(c Container) Container {
	c.RestartsAtStart = valid(c.RestartsAtStart)
	if c.Restarts < 0 {
		c.Restarts, c.RestartsAtStart = 0, Count{}
	}
	return c
}

func normalize(in Input) Input {
	in.Controller = normalController(in.Controller)
	in.Previous = normalController(in.Previous)
	in.Pods = slices.Clone(in.Pods)
	for i := range in.Pods {
		cs := slices.Clone(in.Pods[i].Containers)
		for k := range cs {
			cs[k] = validContainer(cs[k])
		}
		slices.SortFunc(cs, func(a, b Container) int {
			if c := cmp.Compare(a.Name, b.Name); c != 0 {
				return c
			}
			return cmp.Compare(dumpOf(a), dumpOf(b))
		})
		in.Pods[i].Containers = compact(cs, func(c Container) string { return c.Name })
	}
	slices.SortFunc(in.Pods, func(a, b Pod) int {
		if c := cmp.Or(cmp.Compare(a.Namespace, b.Namespace), cmp.Compare(a.Name, b.Name), cmp.Compare(a.UID, b.UID)); c != 0 {
			return c
		}
		return cmp.Compare(dumpOf(a), dumpOf(b))
	})
	in.Pods = compact(in.Pods, podIdentity)
	in.Events = slices.Clone(in.Events)
	slices.SortFunc(in.Events, func(a, b Event) int {
		if c := cmp.Or(b.Last.Compare(a.Last), cmp.Compare(a.UID, b.UID), cmp.Compare(a.InvolvedUID, b.InvolvedUID), cmp.Compare(a.Reason, b.Reason), cmp.Compare(a.Message, b.Message), cmp.Compare(a.FieldPath, b.FieldPath)); c != 0 {
			return c
		}
		return cmp.Compare(dumpOf(a), dumpOf(b))
	})
	in.Events = compact(in.Events, func(e Event) string { return e.UID })
	in.ReplicaSets = slices.Clone(in.ReplicaSets)
	for i := range in.ReplicaSets {
		validAll(&in.ReplicaSets[i].Replicas, &in.ReplicaSets[i].Ready)
	}
	slices.SortFunc(in.ReplicaSets, byName(func(x ReplicaSet) string { return x.Name }, func(x ReplicaSet) string { return x.UID }, dumpOf[ReplicaSet]))
	in.ReplicaSets = compact(in.ReplicaSets, func(r ReplicaSet) string { return r.Name + "/" + r.UID })
	in.Jobs = slices.Clone(in.Jobs)
	for i := range in.Jobs {
		in.Jobs[i] = *normalController(&in.Jobs[i])
	}
	slices.SortFunc(in.Jobs, byName(func(x Controller) string { return x.Name }, func(x Controller) string { return x.UID }, dumpOf[Controller]))
	in.Jobs = compact(in.Jobs, func(j Controller) string { return j.Name + "/" + j.UID })
	in.HPAs = slices.Clone(in.HPAs)
	for i := range in.HPAs {
		h := &in.HPAs[i]
		h.Conditions = sortConditions(h.Conditions)
		validAll(&h.Min, &h.Max, &h.Current, &h.Desired)
	}
	slices.SortFunc(in.HPAs, byName(func(x HPA) string { return x.Name }, func(x HPA) string { return x.UID }, dumpOf[HPA]))
	in.HPAs = compact(in.HPAs, func(h HPA) string { return h.Name + "/" + h.UID })
	in.PDBs = slices.Clone(in.PDBs)
	for i := range in.PDBs {
		b := &in.PDBs[i]
		validAll(&b.DisruptionsAllowed, &b.CurrentHealthy, &b.DesiredHealthy, &b.Expected)
	}
	slices.SortFunc(in.PDBs, byName(func(x PDB) string { return x.Name }, func(x PDB) string { return x.UID }, dumpOf[PDB]))
	in.PDBs = compact(in.PDBs, func(b PDB) string { return b.Name + "/" + b.UID })
	in.Quotas = slices.Clone(in.Quotas)
	slices.SortFunc(in.Quotas, byName(func(x Quota) string { return x.Name }, func(x Quota) string { return x.UID }, dumpOf[Quota]))
	in.Quotas = compact(in.Quotas, func(q Quota) string { return q.Name + "/" + q.UID })
	in.Limits = slices.Clone(in.Limits)
	slices.SortFunc(in.Limits, byName(func(x LimitRange) string { return x.Name }, func(x LimitRange) string { return x.UID }, dumpOf[LimitRange]))
	in.Limits = compact(in.Limits, func(l LimitRange) string { return l.Name + "/" + l.UID })
	if in.Network != nil {
		net := *in.Network
		net.Routes = slices.Clone(net.Routes)
		slices.SortFunc(net.Routes, func(a, b netpath.Route) int {
			return cmp.Or(cmp.Compare(a.Title, b.Title), cmp.Compare(routeKey(a), routeKey(b)))
		})
		net.Routes = compact(net.Routes, func(r netpath.Route) string { return r.Title })
		in.Network = &net
	}
	return in
}

func relate(ctx context.Context, in Input) (facts, error) {
	f := facts{in: in, owners: map[string]bool{}, podCover: in.PodSource.Coverage, evCover: in.EventSource.Coverage}
	t := in.Target
	switch {
	case t.Kind == KindPod:
	case in.Controller == nil:
		f.ctlStale = "controlador não lido"
	case in.Controller.UID != t.UID || in.Controller.Kind != t.Kind || in.Controller.Namespace != t.Namespace:
		f.ctlStale = "o objeto lido tem outro UID; alvo recriado ou trocado"
	default:
		f.ctl = in.Controller
	}
	if t.UID != "" {
		f.owners[t.UID] = true
	}
	switch t.Kind {
	case KindDeployment:
		for _, rs := range in.ReplicaSets {
			if rs.OwnerUID != "" && rs.OwnerUID == t.UID && rs.Namespace == t.Namespace {
				f.owners[rs.UID] = true
			}
		}
	case KindCronJob:
		for _, j := range in.Jobs {
			if j.Kind == KindJob && j.OwnerUID != "" && j.OwnerUID == t.UID && j.Namespace == t.Namespace {
				f.owners[j.UID] = true
			}
		}
	}
	for i, p := range in.Pods {
		if i%batch == 0 && ctx.Err() != nil {
			return facts{}, ctx.Err()
		}
		mine := t.Kind == KindPod && p.UID != "" && p.UID == t.UID && p.Namespace == t.Namespace
		if t.Kind != KindPod {
			mine = p.OwnerUID != "" && f.owners[p.OwnerUID] && p.Namespace == t.Namespace
		}
		if !mine {
			continue
		}
		if len(f.pods) == MaxPods {
			f.truncated = true
			f.podCover = worst(f.podCover, CoveragePartial)
			break
		}
		f.pods = append(f.pods, p)
	}
	involved := map[string]bool{}
	for uid := range f.owners {
		involved[uid] = true
	}
	for _, p := range f.pods {
		involved[p.UID] = true
	}
	for i, e := range in.Events {
		if i%batch == 0 && ctx.Err() != nil {
			return facts{}, ctx.Err()
		}
		if e.InvolvedUID == "" || !involved[e.InvolvedUID] {
			continue
		}
		if len(f.events) == MaxEvents {
			f.truncated = true
			f.evCover = worst(f.evCover, CoveragePartial)
			break
		}
		f.events = append(f.events, e)
	}
	return f, nil
}

var coverageRank = map[Coverage]int{CoverageComplete: 0, CoveragePartial: 1, CoverageCollecting: 2, CoverageStale: 3, CoverageUnknown: 4, CoverageNotServed: 5, CoverageDenied: 6}

func worst(cs ...Coverage) Coverage {
	out := CoverageComplete
	for _, c := range cs {
		if coverageRank[c] > coverageRank[out] {
			out = c
		}
	}
	return out
}

func settle(l Link, label string) Link {
	if l.State == StateReady && l.Coverage != CoverageComplete {
		l.State = StateUnknown
		l.Text = label + ": indeterminado, cobertura " + l.Coverage.String() + "."
		l.head, l.tail = l.Text, ""
	}
	return l
}

var statePriority = []State{StateBroken, StateDraining, StateAttention, StateUnknown}

func firstOf(ls []Link) int {
	for _, want := range statePriority {
		for i, l := range ls {
			if l.State == want {
				return i
			}
		}
	}
	return -1
}

func unknownVerdict(l Link) string {
	return "Indeterminado: fonte " + l.ID.Label() + " não foi avaliada."
}

func conclude(r *Report, shown bool) {
	r.Partial = shown
	for _, l := range append(slices.Clone(r.Path), r.Conditions...) {
		if l.State != StateNotApplicable && l.Coverage != CoverageComplete {
			r.Partial = true
		}
	}
	first := firstOf(r.Path)
	if first < 0 {
		for _, l := range r.Conditions {
			if l.State == StateUnknown || l.State != StateNotApplicable && l.Coverage != CoverageComplete {
				r.Gaps = append(r.Gaps, l.ID)
			}
		}
		if len(r.Gaps) > 0 {
			c, _ := r.Link(r.Gaps[0])
			r.Verdict = unknownVerdict(c)
			if c.State != StateUnknown {
				r.Verdict = "Indeterminado: fonte " + c.ID.Label() + " com cobertura " + c.Coverage.String() + "."
			}
			return
		}
		r.Verdict = "Pronto nos objetos observados; tráfego não testado."
		if shown {
			r.Verdict = "Sem falha confirmada nos objetos lidos; relatório cortado nos tetos de evidência ou timeline, cobertura parcial; tráfego não testado."
		}
		return
	}
	l := r.Path[first]
	r.First = l.ID
	for _, before := range r.Path[:first] {
		if before.State == StateUnknown {
			r.Gaps = append(r.Gaps, before.ID)
		}
	}
	if l.State == StateUnknown {
		r.Verdict = unknownVerdict(l)
		return
	}
	r.Verdict = l.Text
	if r.Partial {
		r.Verdict = withTail(l.head, l.tail+" Cobertura parcial; pode haver outros bloqueios.")
	}
}

func capEvidence(r *Report) bool {
	left, cut := MaxEvidence, false
	trim := func(ls []Link) {
		for i := range ls {
			if len(ls[i].Evidence) > left {
				ls[i].Evidence, cut = ls[i].Evidence[:left], true
			}
			left -= len(ls[i].Evidence)
		}
	}
	trim(r.Path)
	trim(r.Conditions)
	return cut
}
