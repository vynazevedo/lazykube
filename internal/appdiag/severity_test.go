package appdiag

import (
	"math/rand/v2"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/vynazevedo/lazykube/internal/netpath"
)

func TestLynxR5FailedControllerCopyKeepsFailure(t *testing.T) {
	active := *jobWithCopy().Controller
	failed := active
	failed.Conditions = []Condition{{Type: "Failed", Status: condTrue, Reason: "BackoffLimitExceeded", At: at(9, 0)}}
	var reports []Report
	for _, pair := range [][2]Controller{{active, failed}, {failed, active}} {
		in := jobWithCopy()
		c := pair[0]
		in.Controller, in.Jobs = &c, []Controller{pair[1]}
		r := analyze(t, in)
		l := link(t, r, LinkRollout)
		if l.State != StateBroken || l.Text != "Job falhou: BackoffLimitExceeded observado." || !hasEvidence(l, "cópia 2 de 2") {
			t.Fatalf("%+v", l)
		}
		reports = append(reports, r)
	}
	if !reflect.DeepEqual(reports[0], reports[1]) {
		t.Fatal("o campo onde cada cópia chegou mudou o relatório")
	}
}

func TestLynxR5ContainerProbeConflictDoesNotLoseFailure(t *testing.T) {
	for _, first := range []bool{true, false} {
		in := healthy()
		ct := in.Pods[0].Containers[0]
		other := ct
		other.Readiness = false
		in.Pods[0].Containers = []Container{ct, other}
		if !first {
			in.Pods[0].Containers = []Container{other, ct}
		}
		in.Pods[0].Ready = condFalse
		in.Events = []Event{warning("probe", in.Pods[0].UID, "Unhealthy", "Readiness probe failed: 503", at(9, 0))}
		l := link(t, analyze(t, in), LinkProbes)
		if l.State != StateBroken || !strings.HasPrefix(l.Text, "Readiness falhou") {
			t.Fatalf("%+v", l)
		}
	}
}

func TestEveryCopyContributesItsFailure(t *testing.T) {
	t.Run("crash numa copia do pod", func(t *testing.T) {
		in := healthy()
		p := in.Pods[0]
		p.ResourceVersion = "50"
		p.Ready = condFalse
		p.Containers = []Container{{Name: "api", WaitingReason: "CrashLoopBackOff"}}
		in.Pods = append(in.Pods, p)
		l := link(t, analyze(t, in), LinkPods)
		if l.State != StateBroken || !strings.Contains(l.Text, "CrashLoopBackOff") {
			t.Fatalf("%+v", l)
		}
	})
	t.Run("condicao de hpa numa copia", func(t *testing.T) {
		in := withHPA()
		h := in.HPAs[0]
		h.Conditions = []Condition{{Type: "AbleToScale", Status: condFalse, Reason: "FailedGetScale"}}
		in.HPAs = append(in.HPAs, h)
		l := link(t, analyze(t, in), LinkHPA)
		if l.State != StateAttention || !strings.Contains(l.Text, "FailedGetScale") {
			t.Fatalf("%+v", l)
		}
	})
	t.Run("rota quebrada numa copia", func(t *testing.T) {
		in := healthy()
		r := route(in.Network.Routes[0].Title, netpath.StatusBroken, netpath.StepEndpoints, "no endpoints")
		in.Network.Routes = append(in.Network.Routes, r)
		rep := analyze(t, in)
		if len(rep.Routes) != 1 || rep.Routes[0].State != StateBroken || link(t, rep, LinkNetwork).State != StateBroken {
			t.Fatalf("%+v", rep.Routes)
		}
	})
	t.Run("replicaset novo sem prontos numa copia", func(t *testing.T) {
		in := healthy()
		in.Controller.Revision = "6"
		rs := ReplicaSet{Namespace: "apps", Name: "api-6", UID: "rs-6", OwnerUID: "dep-1", Revision: "6", Replicas: N(2), Ready: N(2)}
		zero := rs
		zero.Ready = N(0)
		in.ReplicaSets = append(in.ReplicaSets, rs, zero)
		l := link(t, analyze(t, in), LinkRollout)
		if l.State != StateAttention || !hasEvidence(l, "0/2 prontas") {
			t.Fatalf("%+v", l)
		}
	})
}

type family struct {
	name string
	gen  func(rng *rand.Rand) (base func() Input, put func(in *Input, which []int), n int)
}

func pick[T any](rng *rand.Rand, template T, mutators []func(*T)) T {
	c := template
	for range 1 + rng.IntN(2) {
		mutators[rng.IntN(len(mutators))](&c)
	}
	return c
}

func copiesOf[T any](rng *rand.Rand, template T, mutators []func(*T)) []T {
	out := []T{template}
	for range 1 + rng.IntN(3) {
		out = append(out, pick(rng, template, mutators))
	}
	return out
}

func chosen[T any](all []T, which []int) []T {
	out := make([]T, 0, len(which))
	for _, i := range which {
		out = append(out, all[i])
	}
	return out
}

var families = []family{
	{"pod", func(rng *rand.Rand) (func() Input, func(*Input, []int), int) {
		cs := copiesOf(rng, healthy().Pods[0], []func(*Pod){
			func(p *Pod) { p.OwnerUID = "other-owner" },
			func(p *Pod) { p.Namespace = "other" },
			func(p *Pod) { p.Ready = condFalse },
			func(p *Pod) { p.Containers = []Container{{Name: "api", WaitingReason: "CrashLoopBackOff"}} },
			func(p *Pod) { p.Scheduled, p.Phase = condFalse, podPending },
			func(p *Pod) { p.ResourceVersion = "77" },
			func(p *Pod) {
				ct := p.Containers[0]
				ct.Readiness = !ct.Readiness
				p.Containers = append(slices.Clone(p.Containers), ct)
			},
		})
		base := func() Input {
			in := healthy()
			in.Events = []Event{warning("ev-r", "uid-api-a", "Unhealthy", "Readiness probe failed: 503", at(9, 0))}
			in.Pods = in.Pods[1:]
			return in
		}
		return base, func(in *Input, w []int) { in.Pods = append(in.Pods, chosen(cs, w)...) }, len(cs)
	}},
	{"evento", func(rng *rand.Rand) (func() Input, func(*Input, []int), int) {
		cs := copiesOf(rng, warning("ev-x", "uid-api-a", "Unhealthy", "Liveness probe failed: x", at(9, 0)), []func(*Event){
			func(e *Event) { e.InvolvedUID = "uid-other" },
			func(e *Event) { e.Message = "Readiness probe failed: 503" },
			func(e *Event) { e.Type = "Normal" },
			func(e *Event) { e.Count = 9 },
			func(e *Event) { e.Reason, e.Message = "FailedScheduling", "0/3 nodes: taint" },
		})
		return healthy, func(in *Input, w []int) { in.Events = append(in.Events, chosen(cs, w)...) }, len(cs)
	}},
	{"replicaset", func(rng *rand.Rand) (func() Input, func(*Input, []int), int) {
		cs := copiesOf(rng, healthy().ReplicaSets[0], []func(*ReplicaSet){
			func(r *ReplicaSet) { r.OwnerUID = "other-controller" },
			func(r *ReplicaSet) { r.Ready = N(0) },
			func(r *ReplicaSet) { r.Revision = "4" },
			func(r *ReplicaSet) { r.Namespace = "other" },
		})
		base := func() Input {
			in := healthy()
			in.ReplicaSets = nil
			return in
		}
		return base, func(in *Input, w []int) { in.ReplicaSets = append(in.ReplicaSets, chosen(cs, w)...) }, len(cs)
	}},
	{"job do cronjob", func(rng *rand.Rand) (func() Input, func(*Input, []int), int) {
		cs := copiesOf(rng, cronWithJob().Jobs[0], []func(*Controller){
			func(j *Controller) { j.OwnerUID = "other-cron" },
			func(j *Controller) {
				j.Conditions = []Condition{{Type: "Failed", Status: condTrue, Reason: "BackoffLimitExceeded", At: at(9, 0)}}
			},
			func(j *Controller) { j.Conditions = []Condition{{Type: "Complete", Status: condTrue, At: at(7, 0)}} },
			func(j *Controller) { j.Namespace = "other" },
		})
		base := func() Input {
			in := cronWithJob()
			in.Jobs = nil
			return in
		}
		return base, func(in *Input, w []int) { in.Jobs = append(in.Jobs, chosen(cs, w)...) }, len(cs)
	}},
	{"controlador", func(rng *rand.Rand) (func() Input, func(*Input, []int), int) {
		cs := copiesOf(rng, *jobWithCopy().Controller, []func(*Controller){
			func(c *Controller) { c.Active = N(0) },
			func(c *Controller) { c.Active = Count{} },
			func(c *Controller) {
				c.Conditions = []Condition{{Type: "Failed", Status: condTrue, Reason: "BackoffLimitExceeded", At: at(9, 0)}}
			},
			func(c *Controller) { c.Conditions = []Condition{{Type: "Complete", Status: condTrue, At: at(9, 0)}} },
			func(c *Controller) { c.Generation = 2 },
		})
		return jobWithCopy, func(in *Input, w []int) {
			sel := chosen(cs, w)
			c := sel[0]
			in.Controller, in.Jobs = &c, sel[1:]
		}, len(cs)
	}},
	{"hpa", func(rng *rand.Rand) (func() Input, func(*Input, []int), int) {
		cs := copiesOf(rng, withHPA().HPAs[0], []func(*HPA){
			func(h *HPA) { h.TargetName = "other-app" },
			func(h *HPA) {
				h.Conditions = []Condition{{Type: "AbleToScale", Status: condFalse, Reason: "FailedGetScale"}}
			},
			func(h *HPA) {
				h.Conditions = []Condition{{Type: "ScalingActive", Status: condFalse, Reason: "FailedGetResourceMetric"}}
			},
			func(h *HPA) { h.Current = N(5) },
		})
		return healthy, func(in *Input, w []int) { in.HPAs = append(in.HPAs, chosen(cs, w)...) }, len(cs)
	}},
	{"pdb", func(rng *rand.Rand) (func() Input, func(*Input, []int), int) {
		cs := copiesOf(rng, withPDB().PDBs[0], []func(*PDB){
			func(b *PDB) { b.DisruptionsAllowed = N(0) },
			func(b *PDB) { b.Selector = &Selector{MatchLabels: map[string]string{"app": "web"}} },
			func(b *PDB) { b.Generation = 2 },
		})
		return healthy, func(in *Input, w []int) { in.PDBs = append(in.PDBs, chosen(cs, w)...) }, len(cs)
	}},
	{"quota", func(rng *rand.Rand) (func() Input, func(*Input, []int), int) {
		cs := copiesOf(rng, Quota{Name: "q", UID: "q-1", Hard: map[string]string{"pods": "9"}, Used: map[string]string{"pods": "1"}}, []func(*Quota){
			func(q *Quota) { q.Used = map[string]string{"pods": "9"} },
			func(q *Quota) { q.Hard = map[string]string{"pods": "10"} },
		})
		return withoutPods, func(in *Input, w []int) { in.Quotas = append(in.Quotas, chosen(cs, w)...) }, len(cs)
	}},
	{"rota", func(rng *rand.Rand) (func() Input, func(*Input, []int), int) {
		title := healthy().Network.Routes[0].Title
		cs := copiesOf(rng, okRoute(title), []func(*netpath.Route){
			func(r *netpath.Route) { *r = route(title, netpath.StatusBroken, netpath.StepEndpoints, "no endpoints") },
			func(r *netpath.Route) { *r = route(title, netpath.StatusDraining, netpath.StepEndpoints, "drenando") },
			func(r *netpath.Route) { *r = route(title, netpath.StatusUnknown, netpath.StepEndpoints, "?") },
		})
		base := func() Input {
			in := healthy()
			in.Network = &netpath.Report{}
			return in
		}
		return base, func(in *Input, w []int) {
			in.Network = &netpath.Report{Routes: append(slices.Clone(in.Network.Routes), chosen(cs, w)...)}
		}, len(cs)
	}},
}

func severities(r Report) []Link {
	return append(slices.Clone(r.Path), r.Conditions...)
}

func TestConflictSeverityIsTheWorstCopy(t *testing.T) {
	rng := rand.New(rand.NewPCG(13, 21))
	for range 1500 {
		fam := families[rng.IntN(len(families))]
		base, put, n := fam.gen(rng)
		perm := rng.Perm(n)
		in := base()
		put(&in, perm)
		r := analyze(t, in)
		rev := base()
		put(&rev, reversedPerm(perm))
		if !reflect.DeepEqual(r, analyze(t, rev)) {
			t.Fatalf("%s: ordem ou campo das cópias mudou o relatório", fam.name)
		}
		singles := make([][]Link, n)
		for i := range n {
			s := base()
			put(&s, []int{i})
			singles[i] = severities(analyze(t, s))
		}
		for j, l := range severities(r) {
			want := StateNotApplicable
			for _, s := range singles {
				want = max(want, s[j].State)
			}
			conflicted := false
			for _, e := range l.Evidence {
				conflicted = conflicted || e.Source == "cópias conflitantes da mesma identidade"
			}
			if want == StateReady && conflicted {
				want = StateUnknown
			}
			if l.State != want {
				t.Fatalf("%s: elo %s com %s, quero o pior das cópias %s: %q", fam.name, l.ID, l.State, want, l.Text)
			}
			if conflicted && l.Coverage == CoverageComplete {
				t.Fatalf("%s: elo %s com conflito e cobertura completa", fam.name, l.ID)
			}
		}
	}
}

func reversedPerm(p []int) []int {
	out := slices.Clone(p)
	slices.Reverse(out)
	return out
}

func TestViewsHoldOneCopyPerIdentity(t *testing.T) {
	in := healthy()
	jobs := cronWithJob().Jobs[0]
	other := jobs
	other.OwnerUID = "x"
	in.Jobs = []Controller{jobs, other, jobs}
	p := in.Pods[0]
	p.Ready = condFalse
	q := p
	q.ResourceVersion = "9"
	in.Pods = append(in.Pods, p, q)
	in.HPAs = []HPA{withHPA().HPAs[0], withHPA().HPAs[0]}
	in.HPAs[1].Current = N(1)
	in = normalize(in)
	f, err := relate(t.Context(), in, nil)
	if err != nil {
		t.Fatal(err)
	}
	cs, _ := detectConflicts(f)
	vs := views(in, cs)
	if len(vs) != 3 {
		t.Fatalf("%d vistas", len(vs))
	}
	for _, v := range vs {
		for _, ids := range [][]string{ids(v.Pods, podIdentity), ids(v.Jobs, ctlIdentity), ids(v.HPAs, hpaIdentity)} {
			if len(ids) != len(slices.Compact(slices.Sorted(slices.Values(ids)))) {
				t.Fatalf("vista com duas cópias da mesma identidade: %v", ids)
			}
		}
	}
}

func ids[T any](items []T, id func(T) string) []string {
	out := make([]string, len(items))
	for i, it := range items {
		out[i] = id(it)
	}
	return out
}

func TestRulesCountIdentitiesEvenWithoutViews(t *testing.T) {
	in := healthy()
	p := in.Pods[0]
	p.Ready, p.Scheduled, p.Phase = condFalse, condFalse, podPending
	f := facts{in: in, pods: []Pod{p, p}, podCover: CoverageComplete, evCover: CoverageComplete, owners: map[string]bool{}}
	if l := podsLink(f); l.Observed != N(1) {
		t.Fatalf("pods: %+v", l)
	}
	if l := scheduling(f); l.Affected != N(1) || l.Observed != N(1) {
		t.Fatalf("agendamento: %+v", l)
	}
	h := withHPA().HPAs[0]
	in.HPAs = []HPA{h, h}
	if l := hpaLink(facts{in: in}); l.Rule == rule("hpa-multiplo") {
		t.Fatalf("hpa: %+v", l)
	}
	b := withPDB().PDBs[0]
	in.PDBs = []PDB{b, b}
	if l := pdbLink(facts{in: in, pods: in.Pods[:1], podCover: CoverageComplete}); l.Rule == rule("pdb-multiplo") {
		t.Fatalf("pdb: %+v", l)
	}
	cron := cronWithJob()
	j := cron.Jobs[0]
	j.Conditions = []Condition{{Type: "Failed", Status: condTrue, Reason: "R", At: at(9, 0)}}
	cron.Jobs = []Controller{j, j}
	var l Link
	cronJob(facts{in: cron, ctl: cron.Controller}, &l)
	if l.Text != "Job falhou: R observado." {
		t.Fatalf("cronjob: %+v", l)
	}
}

func TestMergeKeepsWorstCopyOfEveryOutput(t *testing.T) {
	t.Run("rota pior ordenada depois", func(t *testing.T) {
		in := healthy()
		title := in.Network.Routes[0].Title
		ok := okRoute(title)
		ok.Steps = append(ok.Steps, netpath.Step{Kind: netpath.StepPods, Status: netpath.StatusOK, Evidence: "ok"})
		broken := okRoute(title)
		broken.Steps[1].Status = netpath.StatusBroken
		gap := route(title, netpath.StatusUnknown, netpath.StepPods, "sem leitura")
		gap.Steps[0].Status = netpath.StatusDraining
		for _, rs := range [][]netpath.Route{{ok, broken}, {broken, ok}} {
			in.Network = &netpath.Report{Routes: rs}
			r := analyze(t, in)
			if len(r.Routes) != 1 || r.Routes[0].State != StateBroken || !slices.Contains(r.Routes[0].Gaps, "cópias conflitantes da mesma rota") {
				t.Fatalf("%+v", r.Routes)
			}
		}
		in.Network = &netpath.Report{Routes: []netpath.Route{ok, gap, broken}}
		r := analyze(t, in)
		if r.Routes[0].State != StateBroken || !slices.ContainsFunc(r.Routes[0].Gaps, func(g string) bool { return strings.Contains(g, "sem leitura") }) {
			t.Fatalf("lacuna de outra cópia sumiu: %+v", r.Routes)
		}
		ok2 := ok
		ok2.Steps = slices.Clone(ok.Steps)
		ok2.Steps[2].Evidence = "outro"
		in.Network = &netpath.Report{Routes: []netpath.Route{ok, ok2}}
		if r := analyze(t, in); r.Routes[0].State != StateUnknown || r.Routes[0].Verdict != "Rede: rota com cópias conflitantes; indeterminado." {
			t.Fatalf("%+v", r.Routes)
		}
	})
	t.Run("timeline de todas as copias", func(t *testing.T) {
		in := healthy()
		p := in.Pods[0]
		p.Containers = []Container{{Name: "api", WaitingReason: "CrashLoopBackOff"}}
		q := p
		q.Containers = []Container{{Name: "api", WaitingReason: "ImagePullBackOff"}}
		in.Pods = append(in.Pods[1:], p, q)
		r := analyze(t, in)
		found := map[string]bool{}
		for _, e := range r.Timeline {
			found[e.ID] = true
		}
		if !found["pod/CrashLoopBackOff/api"] || !found["pod/ImagePullBackOff/api"] {
			t.Fatalf("%+v", r.Timeline)
		}
	})
	t.Run("vista normalizada antes da avaliacao", func(t *testing.T) {
		in := healthy()
		in.Pods[0].Scheduled, in.Pods[0].Phase = condFalse, podPending
		uid := in.Pods[0].UID
		old := warning("ev-2", uid, "FailedScheduling", "0/3 nodes: Insufficient cpu.", at(5, 0))
		newer := old
		newer.Last = at(9, 30)
		in.Events = []Event{warning("ev-1", uid, "FailedScheduling", "0/3 nodes: untolerated taint.", at(9, 0)), old, newer}
		if l := link(t, analyze(t, in), LinkScheduling); l.State != StateBroken || !strings.Contains(l.Text, "taint") {
			t.Fatalf("a vista com a cópia antiga deve ver o evento mais novo primeiro: %+v", l)
		}
	})
	t.Run("ready conflitante empatado em quebrado", func(t *testing.T) {
		in := healthy()
		a := in.Pods[0]
		a.Ready, a.ResourceVersion = condTrue, "40"
		b := a
		b.Ready, b.ResourceVersion = condFalse, "41"
		c := in.Pods[1]
		c.Ready = condFalse
		in.Pods = []Pod{a, b, c}
		in.Events = []Event{warning("ev-a", a.UID, "Unhealthy", "Readiness probe failed: 503", at(9, 0)), warning("ev-c", c.UID, "Unhealthy", "Readiness probe failed: 503", at(9, 0))}
		l := link(t, analyze(t, in), LinkProbes)
		if l.Text != "Readiness falhou segundo evento em 2 pods; prontidão atual 0/2 Ready, 1 com Ready conflitante entre cópias." {
			t.Fatalf("%q", l.Text)
		}
	})
}

func TestMergeLinksTakesWorstStateCoverageAndAllEvidence(t *testing.T) {
	a := Link{ID: LinkPods, State: StateReady, Coverage: CoverageComplete, Evidence: []Evidence{{Text: "a"}}}
	b := Link{ID: LinkPods, State: StateReady, Coverage: CoveragePartial, Evidence: []Evidence{{Text: "b"}}}
	got := mergeLinks([]part{{path: []Link{a}}, {path: []Link{b}}}, func(p part) []Link { return p.path })[0]
	if got.State != StateUnknown || got.Coverage != CoveragePartial || len(got.Evidence) != 2 {
		t.Fatalf("%+v", got)
	}
}
