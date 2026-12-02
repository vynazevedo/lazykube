package appdiag

import (
	"cmp"
	"context"
	"slices"
	"time"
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
	r.Timeline, cut = timeline(f, now)
	shown := capEvidence(&r) || cut
	r.Truncated = r.Truncated || shown
	conclude(&r, shown)
	if err := ctx.Err(); err != nil {
		return Report{}, err
	}
	return r, nil
}

func byName[T any](name func(T) string, uid func(T) string) func(a, b T) int {
	return func(a, b T) int { return cmp.Or(cmp.Compare(name(a), name(b)), cmp.Compare(uid(a), uid(b))) }
}

func normalize(in Input) Input {
	if in.Controller != nil {
		c := *in.Controller
		c.Images = slices.Clone(c.Images)
		slices.SortFunc(c.Images, func(a, b Image) int { return cmp.Compare(a.Container, b.Container) })
		in.Controller = &c
	}
	in.Pods = slices.Clone(in.Pods)
	slices.SortFunc(in.Pods, func(a, b Pod) int {
		return cmp.Or(cmp.Compare(a.Namespace, b.Namespace), cmp.Compare(a.Name, b.Name), cmp.Compare(a.UID, b.UID))
	})
	for i := range in.Pods {
		in.Pods[i].Containers = slices.Clone(in.Pods[i].Containers)
		slices.SortFunc(in.Pods[i].Containers, func(a, b Container) int { return cmp.Compare(a.Name, b.Name) })
	}
	in.Events = slices.Clone(in.Events)
	slices.SortFunc(in.Events, func(a, b Event) int {
		return cmp.Or(b.Last.Compare(a.Last), cmp.Compare(a.UID, b.UID), cmp.Compare(a.InvolvedUID, b.InvolvedUID), cmp.Compare(a.Reason, b.Reason), cmp.Compare(a.Message, b.Message), cmp.Compare(a.FieldPath, b.FieldPath))
	})
	in.ReplicaSets = slices.Clone(in.ReplicaSets)
	slices.SortFunc(in.ReplicaSets, byName(func(x ReplicaSet) string { return x.Name }, func(x ReplicaSet) string { return x.UID }))
	in.Jobs = slices.Clone(in.Jobs)
	slices.SortFunc(in.Jobs, byName(func(x Controller) string { return x.Name }, func(x Controller) string { return x.UID }))
	in.HPAs = slices.Clone(in.HPAs)
	slices.SortFunc(in.HPAs, byName(func(x HPA) string { return x.Name }, func(x HPA) string { return x.UID }))
	in.PDBs = slices.Clone(in.PDBs)
	slices.SortFunc(in.PDBs, byName(func(x PDB) string { return x.Name }, func(x PDB) string { return x.UID }))
	in.Quotas = slices.Clone(in.Quotas)
	slices.SortFunc(in.Quotas, byName(func(x Quota) string { return x.Name }, func(x Quota) string { return x.UID }))
	in.Limits = slices.Clone(in.Limits)
	slices.SortFunc(in.Limits, byName(func(x LimitRange) string { return x.Name }, func(x LimitRange) string { return x.UID }))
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
