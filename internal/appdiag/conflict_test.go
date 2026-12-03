package appdiag

import (
	"math/rand/v2"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/vynazevedo/lazykube/internal/netpath"
)

type copyCase struct {
	name  string
	link  LinkID
	base  func() Input
	add   func(in *Input, conflicting bool)
	kind  string
	field string
}

func withoutPods() Input {
	in := healthy()
	in.Pods = nil
	return in
}

func withPDB() Input {
	in := healthy()
	in.PDBs = []PDB{{Name: "api", UID: "pdb-1", Selector: &Selector{MatchLabels: map[string]string{"app": "api"}}, DisruptionsAllowed: N(1), Generation: 1, ObservedGeneration: 1}}
	return in
}

func withHPA() Input {
	in := healthy()
	in.HPAs = []HPA{{Name: "api", UID: "h", TargetKind: "Deployment", TargetName: "api", Min: N(1), Max: N(5), Current: N(3), Desired: N(3), Generation: 1, ObservedGeneration: 1}}
	return in
}

func withProbeEvent() Input {
	in := healthy()
	in.Events = []Event{warning("ev-p", "uid-api-a", "Unhealthy", "Liveness probe failed: x", at(9, 0))}
	return in
}

func cronWithJob() Input {
	in := healthy()
	cronTarget(&in)
	in.Jobs = []Controller{{Kind: KindJob, Namespace: "apps", Name: "rel-1", UID: "j-1", OwnerUID: "cron-1", Conditions: []Condition{{Type: "Complete", Status: condTrue, At: at(9, 0)}}}}
	return in
}

func jobWithCopy() Input {
	in := healthy()
	jobTarget(&in)
	in.Controller.Active = N(1)
	in.Controller.Failed = N(0)
	return in
}

func reverseAll(in *Input) {
	in.Pods = slices.Clone(in.Pods)
	slices.Reverse(in.Pods)
	for i := range in.Pods {
		in.Pods[i].Containers = slices.Clone(in.Pods[i].Containers)
		slices.Reverse(in.Pods[i].Containers)
	}
	for _, s := range []func(){
		func() { in.Events = slices.Clone(in.Events); slices.Reverse(in.Events) },
		func() { in.ReplicaSets = slices.Clone(in.ReplicaSets); slices.Reverse(in.ReplicaSets) },
		func() { in.Jobs = slices.Clone(in.Jobs); slices.Reverse(in.Jobs) },
		func() { in.HPAs = slices.Clone(in.HPAs); slices.Reverse(in.HPAs) },
		func() { in.PDBs = slices.Clone(in.PDBs); slices.Reverse(in.PDBs) },
		func() { in.Quotas = slices.Clone(in.Quotas); slices.Reverse(in.Quotas) },
		func() { in.Limits = slices.Clone(in.Limits); slices.Reverse(in.Limits) },
	} {
		s()
	}
	if in.Network != nil {
		net := *in.Network
		net.Routes = slices.Clone(net.Routes)
		slices.Reverse(net.Routes)
		in.Network = &net
	}
}

var copyCases = []copyCase{
	{name: "pod", link: LinkPods, base: healthy, kind: "Pod", field: "ResourceVersion=", add: func(in *Input, c bool) {
		p := in.Pods[0]
		if c {
			p.ResourceVersion = "40"
		}
		in.Pods = append(in.Pods, p)
	}},
	{name: "pod sem uid", link: LinkPods, base: healthy, kind: "Pod", field: "Phase=", add: func(in *Input, c bool) {
		for i := range in.Pods {
			in.Pods[i].UID = ""
		}
		p := in.Pods[0]
		if c {
			p.Phase = "Unknown"
		}
		in.Pods = append(in.Pods, p)
	}},
	{name: "container", link: LinkPods, base: healthy, kind: "Container", field: "Restarts=", add: func(in *Input, c bool) {
		ct := in.Pods[0].Containers[0]
		if c {
			ct.Restarts = 2
		}
		in.Pods[0].Containers = append(slices.Clone(in.Pods[0].Containers), ct)
	}},
	{name: "evento", link: LinkProbes, base: withProbeEvent, kind: "Event", field: "Count=", add: func(in *Input, c bool) {
		e := in.Events[0]
		if c {
			e.Count = 7
		}
		in.Events = append(in.Events, e)
	}},
	{name: "replicaset", link: LinkRollout, base: healthy, kind: "ReplicaSet", field: "Ready=", add: func(in *Input, c bool) {
		rs := in.ReplicaSets[0]
		if c {
			rs.Ready = N(1)
		}
		in.ReplicaSets = append(in.ReplicaSets, rs)
	}},
	{name: "job do cronjob", link: LinkRollout, base: cronWithJob, kind: "Job", field: "Conditions=", add: func(in *Input, c bool) {
		j := in.Jobs[0]
		if c {
			j.Conditions = []Condition{{Type: "Complete", Status: condTrue, At: at(8, 0)}}
		}
		in.Jobs = append(in.Jobs, j)
	}},
	{name: "controlador", link: LinkRollout, base: jobWithCopy, kind: "Job", field: "Active=", add: func(in *Input, c bool) {
		j := *in.Controller
		if c {
			j.Active = N(2)
		}
		in.Jobs = append(in.Jobs, j)
	}},
	{name: "hpa", link: LinkHPA, base: withHPA, kind: "HorizontalPodAutoscaler", field: "Current=", add: func(in *Input, c bool) {
		h := in.HPAs[0]
		if c {
			h.Current = N(4)
		}
		in.HPAs = append(in.HPAs, h)
	}},
	{name: "pdb", link: LinkPDB, base: withPDB, kind: "PodDisruptionBudget", field: "DisruptionsAllowed=", add: func(in *Input, c bool) {
		b := in.PDBs[0]
		if c {
			b.DisruptionsAllowed = N(2)
		}
		in.PDBs = append(in.PDBs, b)
	}},
	{name: "quota", link: LinkAdmission, base: withoutPods, kind: "ResourceQuota", field: "Used=", add: func(in *Input, c bool) {
		in.Quotas = []Quota{{Name: "q", UID: "q-1", Hard: map[string]string{"pods": "9"}, Used: map[string]string{"pods": "1"}}}
		q := in.Quotas[0]
		if c {
			q.Used = map[string]string{"pods": "2"}
		}
		in.Quotas = append(in.Quotas, q)
	}},
	{name: "limitrange", link: LinkAdmission, base: withoutPods, kind: "LimitRange", field: "Name=", add: func(in *Input, c bool) {
		in.Limits = []LimitRange{{Name: "a", UID: "lr-1"}}
		l := in.Limits[0]
		if c {
			l.Name = "b"
		}
		in.Limits = append(in.Limits, l)
	}},
	{name: "rota", link: LinkNetwork, base: healthy, kind: "Rota", field: "Steps=", add: func(in *Input, c bool) {
		r := in.Network.Routes[0]
		if c {
			r = okRoute(r.Title)
			r.Steps[1].Evidence = "2 prontos"
		}
		in.Network = &netpath.Report{Routes: append(slices.Clone(in.Network.Routes), r)}
	}},
}

var conflictTexts = map[string]string{
	"hpa": "HPA: cópias conflitantes de HorizontalPodAutoscaler api; 1 objetos indeterminados.",
	"pdb": "PDB: cópias conflitantes de PodDisruptionBudget api; 1 objetos indeterminados.",
}

func TestTiedCopiesOfOneJobAreOneJob(t *testing.T) {
	in := healthy()
	cronTarget(&in)
	j := Controller{Kind: KindJob, Namespace: "apps", Name: "rel-1", UID: "j-1", OwnerUID: "cron-1", Conditions: []Condition{{Type: "Failed", Status: condTrue, Reason: "BackoffLimitExceeded", Message: "a", At: at(9, 0)}}}
	other := j
	other.Conditions = []Condition{{Type: "Failed", Status: condTrue, Reason: "BackoffLimitExceeded", Message: "b", At: at(9, 0)}}
	in.Jobs = []Controller{j, other}
	l := link(t, analyze(t, in), LinkRollout)
	if l.State != StateBroken || l.Text != "Job falhou: BackoffLimitExceeded observado." || !hasEvidence(l, "cópia 2 de 2") {
		t.Fatalf("%+v", l)
	}
}

func TestIdenticalCopiesCountOnce(t *testing.T) {
	for _, c := range copyCases {
		t.Run(c.name, func(t *testing.T) {
			base := c.base()
			if c.name == "quota" || c.name == "limitrange" || c.name == "pod sem uid" {
				c.add(&base, false)
				base = c.base()
				c.add(&base, false)
				dedup := base
				switch c.name {
				case "quota":
					dedup.Quotas = dedup.Quotas[:1]
				case "limitrange":
					dedup.Limits = dedup.Limits[:1]
				default:
					dedup.Pods = dedup.Pods[:len(dedup.Pods)-1]
				}
				if !reflect.DeepEqual(analyze(t, base), analyze(t, dedup)) {
					t.Fatal("cópia idêntica mudou o relatório")
				}
				return
			}
			want := analyze(t, base)
			in := c.base()
			c.add(&in, false)
			if got := analyze(t, in); !reflect.DeepEqual(got, want) {
				t.Fatalf("cópia idêntica mudou o relatório:\n%+v\nquero\n%+v", link(t, got, c.link), link(t, want, c.link))
			}
		})
	}
}

func TestConflictingCopiesAreUnknownWithBothVersions(t *testing.T) {
	for _, c := range copyCases {
		t.Run(c.name, func(t *testing.T) {
			in := c.base()
			c.add(&in, true)
			r := analyze(t, in)
			l := link(t, r, c.link)
			if l.State == StateReady || l.Coverage == CoverageComplete {
				t.Fatalf("objeto conflitante não pode ficar pronto: %+v", l)
			}
			if strings.HasPrefix(r.Verdict, "Pronto") {
				t.Fatalf("veredito pronto com cópias conflitantes: %q", r.Verdict)
			}
			found := map[string]bool{}
			for _, e := range l.Evidence {
				if e.Source == "cópias conflitantes da mesma identidade" && e.Kind == c.kind && strings.Contains(e.Text, c.field) {
					found[e.Text[:len("cópia 1 de 2")]] = true
				}
			}
			if !found["cópia 1 de 2"] || !found["cópia 2 de 2"] {
				t.Fatalf("as duas versões devem ficar na evidência: %+v", l.Evidence)
			}
			if want, ok := conflictTexts[c.name]; ok && l.Text != want {
				t.Fatalf("texto %q, quero %q", l.Text, want)
			}
			rev := c.base()
			c.add(&rev, true)
			reverseAll(&rev)
			if !reflect.DeepEqual(r, analyze(t, rev)) {
				t.Fatal("ordem das cópias mudou o relatório")
			}
		})
	}
}

func TestLynxR4ConflictingHPACannotBeReady(t *testing.T) {
	in := healthy()
	h := HPA{Name: "same", UID: "h", TargetKind: "Deployment", TargetName: "api", Min: N(1), Max: N(5), Current: N(3), Desired: N(3), Generation: 1, ObservedGeneration: 1}
	failed := h
	failed.Conditions = []Condition{{Type: "ScalingActive", Status: condFalse, Reason: "FailedGetResourceMetric", Message: "metrics API unavailable", At: at(9, 0)}}
	for _, hs := range [][]HPA{{h, failed}, {failed, h}} {
		in.HPAs = hs
		l := link(t, analyze(t, in), LinkHPA)
		if l.State == StateReady || !hasEvidence(l, "FailedGetResourceMetric") || !hasEvidence(l, "cópia 2 de 2") {
			t.Fatalf("%+v", l)
		}
	}
}

func TestLynxR4ConflictingPodCannotCountFullyReady(t *testing.T) {
	for _, rv := range []string{"40", "42"} {
		in := healthy()
		p := in.Pods[0]
		p.Ready = condFalse
		other := p
		other.Ready, other.ResourceVersion = condTrue, rv
		in.Events = []Event{warning("probe", p.UID, "Unhealthy", "Readiness probe failed: 503", at(9, 0))}
		for _, pods := range [][]Pod{{p, other}, {other, p}} {
			in.Pods = pods
			r := analyze(t, in)
			l := link(t, r, LinkProbes)
			if l.Text != "Readiness falhou segundo evento em 1 pods; prontidão atual 0/1 Ready, 1 com Ready conflitante entre cópias." || l.Affected != N(1) || l.Observed != N(1) {
				t.Fatalf("%+v", l)
			}
			if pl := link(t, r, LinkPods); pl.State != StateAttention || pl.Text != "Pods: 1/1 não Ready, 1 com Ready conflitante entre cópias." {
				t.Fatalf("%+v", pl)
			}
		}
	}
}

func TestConflictingCopiesPropertyInBothOrders(t *testing.T) {
	bases := map[uintptr][]copyCase{}
	var keys []uintptr
	for _, c := range copyCases {
		k := reflect.ValueOf(c.base).Pointer()
		if _, ok := bases[k]; !ok {
			keys = append(keys, k)
		}
		bases[k] = append(bases[k], c)
	}
	rng := rand.New(rand.NewPCG(5, 8))
	for range 2000 {
		cases := bases[keys[rng.IntN(len(keys))]]
		in := cases[0].base()
		var conflicting []copyCase
		for _, c := range cases {
			switch rng.IntN(3) {
			case 0:
				c.add(&in, true)
				conflicting = append(conflicting, c)
			case 1:
				c.add(&in, false)
			}
		}
		r := analyze(t, in)
		rev := in
		reverseAll(&rev)
		if !reflect.DeepEqual(r, analyze(t, rev)) {
			t.Fatalf("ordem mudou o relatório com %d cópias conflitantes", len(conflicting))
		}
		for _, c := range conflicting {
			l := link(t, r, c.link)
			if l.State == StateReady || l.Coverage == CoverageComplete || strings.HasPrefix(r.Verdict, "Pronto") {
				t.Fatalf("%s: conflito ficou pronto: %+v", c.name, l)
			}
			versions := 0
			for _, e := range l.Evidence {
				if e.Source == "cópias conflitantes da mesma identidade" && e.Kind == c.kind {
					versions++
				}
			}
			if versions < 2 && !r.Truncated {
				t.Fatalf("%s: versões ausentes: %+v", c.name, l.Evidence)
			}
		}
		if len(conflicting) == 0 && strings.Contains(dumpOf(r), "cópias conflitantes") {
			t.Fatalf("cópias idênticas viraram conflito: %q", r.Verdict)
		}
	}
}

func TestIdenticalConditionsAndImagesCountOnce(t *testing.T) {
	in := healthy()
	jobTarget(&in)
	c := Condition{Type: "Failed", Status: condTrue, Reason: "BackoffLimitExceeded", At: at(9, 0)}
	in.Controller.Conditions = []Condition{c, c}
	l := link(t, analyze(t, in), LinkRollout)
	n := 0
	for _, e := range l.Evidence {
		if strings.Contains(e.Text, "BackoffLimitExceeded") {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("condição idêntica citada %d vezes: %+v", n, l.Evidence)
	}
	in = healthy()
	in.Controller.Images = append(in.Controller.Images, in.Controller.Images[0])
	if !reflect.DeepEqual(analyze(t, in), analyze(t, healthy())) {
		t.Fatal("imagem idêntica mudou o relatório")
	}
}

func TestLynxR5ConflictBeforeAssociation(t *testing.T) {
	cases := []struct {
		name string
		id   LinkID
		in   func() Input
	}{
		{"pod com outro dono", LinkPods, func() Input {
			in := healthy()
			p := in.Pods[0]
			p.OwnerUID = "other-owner"
			in.Pods = append(in.Pods, p)
			return in
		}},
		{"pod em outro namespace", LinkPods, func() Input {
			in := healthy()
			p := in.Pods[0]
			p.Namespace = "other"
			in.Pods = append(in.Pods, p)
			return in
		}},
		{"hpa com outro alvo", LinkHPA, func() Input {
			in := withHPA()
			h := in.HPAs[0]
			h.TargetName = "other-app"
			in.HPAs = append(in.HPAs, h)
			return in
		}},
		{"replicaset com outro dono", LinkRollout, func() Input {
			in := healthy()
			rs := in.ReplicaSets[0]
			rs.OwnerUID = "other-controller"
			in.ReplicaSets = append(in.ReplicaSets, rs)
			return in
		}},
		{"job com outro dono", LinkRollout, func() Input {
			in := cronWithJob()
			j := in.Jobs[0]
			j.OwnerUID = "other-cron"
			in.Jobs = append(in.Jobs, j)
			return in
		}},
		{"evento com outro envolvido", LinkProbes, func() Input {
			in := withProbeEvent()
			e := in.Events[0]
			e.InvolvedUID = "uid-other"
			in.Events = append(in.Events, e)
			return in
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			in := c.in()
			r := analyze(t, in)
			l := link(t, r, c.id)
			if l.State == StateReady || l.Coverage == CoverageComplete || !hasEvidence(l, "cópia 2 de 2") {
				t.Fatalf("associação divergente escondeu o conflito: %+v", l)
			}
			reverseAll(&in)
			if !reflect.DeepEqual(r, analyze(t, in)) {
				t.Fatal("ordem mudou o relatório")
			}
		})
	}
	in := healthy()
	foreign := in.Pods[0]
	foreign.UID, foreign.OwnerUID, foreign.Name = "uid-foreign", "other-owner", "foreign"
	other := foreign
	other.Ready = condFalse
	in.Pods = append(in.Pods, foreign, other)
	if r := analyze(t, in); strings.Contains(dumpOf(r), "foreign") {
		t.Fatalf("conflito de objeto sem nenhuma cópia associada entrou no relatório: %q", r.Verdict)
	}
}
