package appdiag

import (
	"fmt"
	"math/rand/v2"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/vynazevedo/lazykube/internal/netpath"
)

var incomplete = []Coverage{CoveragePartial, CoverageCollecting, CoverageStale, CoverageNotServed, CoverageDenied, CoverageUnknown, CoverageDisabled}

type noise struct {
	name  string
	apply func(rng *rand.Rand, in *Input)
}

func sources(in *Input) []*Source {
	return []*Source{&in.ControllerSource, &in.ReplicaSetSource, &in.JobSource, &in.PodSource, &in.EventSource, &in.HPASource, &in.PDBSource, &in.QuotaSource, &in.LimitSource, &in.NetworkSource}
}

func controllerCounts(c *Controller) []*Count {
	return []*Count{&c.Desired, &c.Updated, &c.Ready, &c.Available, &c.Partition, &c.Active, &c.Succeeded, &c.Failed}
}

var noises = []noise{
	{"fonte incompleta", func(rng *rand.Rand, in *Input) {
		ss := sources(in)
		*ss[rng.IntN(len(ss))] = Source{Coverage: incomplete[rng.IntN(len(incomplete))]}
	}},
	{"contador do controlador desconhecido", func(rng *rand.Rand, in *Input) {
		cs := controllerCounts(in.Controller)
		*cs[rng.IntN(len(cs))] = Count{}
	}},
	{"contador de replicaset desconhecido", func(rng *rand.Rand, in *Input) {
		if len(in.ReplicaSets) == 0 {
			return
		}
		rs := &in.ReplicaSets[rng.IntN(len(in.ReplicaSets))]
		if rng.IntN(2) == 0 {
			rs.Replicas = Count{}
		} else {
			rs.Ready = Count{}
		}
	}},
	{"hpa com campos desconhecidos", func(rng *rand.Rand, in *Input) {
		h := HPA{Name: "api", UID: "hpa-p", TargetKind: "Deployment", TargetName: "api", Min: N(1), Max: N(5), Current: N(3), Desired: N(3)}
		for _, c := range []*Count{&h.Min, &h.Max, &h.Current, &h.Desired} {
			if rng.IntN(2) == 0 {
				*c = Count{}
			}
		}
		in.HPAs = append(in.HPAs, h)
	}},
	{"pdb com margem desconhecida", func(rng *rand.Rand, in *Input) {
		in.PDBs = append(in.PDBs, PDB{Name: "p", UID: "pdb-p", Selector: &Selector{MatchLabels: map[string]string{"app": "api"}}, Generation: int64(rng.IntN(3)), ObservedGeneration: 1})
	}},
	{"pdb com operador desconhecido", func(_ *rand.Rand, in *Input) {
		in.PDBs = append(in.PDBs, PDB{Name: "op", UID: "pdb-op", Selector: &Selector{Expressions: []Requirement{{Key: "app", Operator: "Gt", Values: []string{"1"}}}}, DisruptionsAllowed: N(1)})
	}},
	{"replicaset de outro namespace", func(_ *rand.Rand, in *Input) {
		in.ReplicaSets = append(in.ReplicaSets, ReplicaSet{Namespace: "other", Name: "intruso", UID: "foreign-rs", OwnerUID: in.Target.UID, Revision: in.Controller.Revision, Replicas: N(2), Ready: N(0)})
		p := readyPod("intruso-a")
		p.Namespace, p.UID, p.OwnerUID, p.Containers[0].WaitingReason = "other", "foreign-pod", "foreign-rs", "ImagePullBackOff"
		in.Pods = append(in.Pods, p)
		in.Events = append(in.Events, Event{UID: "foreign-ev", Type: typeWarning, Reason: "FailedCreate", Message: `pods "x" is forbidden: exceeded quota: intrusa`, InvolvedUID: "foreign-rs", Last: at(6, 0)})
	}},
	{"pod com o mesmo dono em outro namespace", func(_ *rand.Rand, in *Input) {
		p := readyPod("intruso-b")
		p.Namespace, p.UID, p.Containers[0].WaitingReason = "other", "foreign-pod-b", "ErrImagePull"
		in.Pods = append(in.Pods, p)
	}},
	{"job de outro namespace", func(_ *rand.Rand, in *Input) {
		in.Jobs = append(in.Jobs, Controller{Kind: KindJob, Namespace: "other", Name: "intruso", UID: "foreign-job", OwnerUID: in.Target.UID, Conditions: []Condition{{Type: "Failed", Status: condTrue, Reason: "BackoffLimitExceeded"}}})
		in.Events = append(in.Events, Event{UID: "foreign-job-ev", Type: typeWarning, Reason: "FailedCreate", Message: `pods "x" is forbidden: exceeded quota: intrusa`, InvolvedUID: "foreign-job", Last: at(6, 0)})
	}},
	{"snapshot anterior conflitante", func(rng *rand.Rand, in *Input) {
		prev := *in.Controller
		prev.Images = []Image{{Container: "api", Image: "api:v0"}}
		if rng.IntN(2) == 0 {
			prev.UID = "dep-antigo"
		} else {
			prev.Namespace = "other"
		}
		in.Previous = &prev
	}},
	{"pods pendentes em maioria", func(rng *rand.Rand, in *Input) {
		for range 2 + rng.IntN(3) {
			p := readyPod(fmt.Sprintf("api-pend-%d", rng.IntN(1000)))
			p.Phase, p.Ready, p.Scheduled = podPending, condFalse, condFalse
			in.Pods = append(in.Pods, p)
		}
	}},
	{"condicoes de pod nao lidas", func(rng *rand.Rand, in *Input) {
		if len(in.Pods) < 2 {
			return
		}
		p := &in.Pods[1+rng.IntN(len(in.Pods)-1)]
		if rng.IntN(2) == 0 {
			p.Ready = ""
		} else {
			p.Scheduled = ""
		}
	}},
	{"evento de outro UID", func(_ *rand.Rand, in *Input) {
		in.Events = append(in.Events, warning("ev-alheio", "uid-alheio", "Unhealthy", "Readiness probe failed: 503", at(5, 0)))
	}},
	{"rota com lacuna interna", func(_ *rand.Rand, in *Input) {
		in.Network.Routes = append(in.Network.Routes, netpath.Route{Title: "lacuna", Steps: []netpath.Step{
			{Kind: netpath.StepClass, Status: netpath.StatusUnknown, Evidence: "IngressClasses negadas"},
			{Kind: netpath.StepService, Status: netpath.StatusOK, Evidence: "api"},
		}})
	}},
	{"rede sem relatorio", func(_ *rand.Rand, in *Input) {
		in.Network = nil
	}},
	{"geracao nao observada", func(_ *rand.Rand, in *Input) {
		in.Controller.ObservedGeneration = in.Controller.Generation - 1
	}},
}

func crashing() Input {
	in := healthy()
	in.Pods[0].Containers[0].WaitingReason = "CrashLoopBackOff"
	in.Pods[0].Ready = condFalse
	in.Pods[0].ObservedSince = at(3, 0)
	return in
}

func noisy(rng *rand.Rand, in Input) (Input, []string) {
	var applied []string
	if in.Network != nil {
		net := *in.Network
		net.Routes = append([]netpath.Route(nil), net.Routes...)
		in.Network = &net
	}
	c := *in.Controller
	in.Controller = &c
	in.Pods = append([]Pod(nil), in.Pods...)
	in.ReplicaSets = append([]ReplicaSet(nil), in.ReplicaSets...)
	for range 1 + rng.IntN(5) {
		n := noises[rng.IntN(len(noises))]
		if n.name == "rota com lacuna interna" && in.Network == nil {
			continue
		}
		n.apply(rng, &in)
		applied = append(applied, n.name)
	}
	return in, applied
}

func checkInvariants(t *testing.T, r Report, applied []string) {
	t.Helper()
	ready := r.Verdict == "Pronto nos objetos observados; tráfego não testado."
	if ready && r.Partial {
		t.Fatalf("%v: pronto com relatório parcial", applied)
	}
	for _, l := range append(append([]Link(nil), r.Path...), r.Conditions...) {
		if l.State == StateReady && l.Coverage != CoverageComplete {
			t.Fatalf("%v: %s pronto com cobertura %s", applied, l.ID, l.Coverage)
		}
		if l.State == StateReady && strings.Contains(l.Text, "?") {
			t.Fatalf("%v: %s pronto com contador desconhecido: %q", applied, l.ID, l.Text)
		}
		if ready && l.State != StateNotApplicable && (l.State != StateReady && l.State != StateAttention || l.Coverage != CoverageComplete) {
			t.Fatalf("%v: pronto com %s %s/%s", applied, l.ID, l.State, l.Coverage)
		}
		if l.Affected.Known && l.Observed.Known && l.Affected.Value > l.Observed.Value {
			t.Fatalf("%v: %s com %d afetados acima de %d observados", applied, l.ID, l.Affected.Value, l.Observed.Value)
		}
		for _, c := range []Count{l.Affected, l.Observed, l.Expected} {
			if c.Known && c.Value < 0 {
				t.Fatalf("%v: %s com contador negativo %+v", applied, l.ID, l)
			}
		}
		if l.State == StateReady && negative.MatchString(l.Text) {
			t.Fatalf("%v: %s pronto com número negativo: %q", applied, l.ID, l.Text)
		}
		for _, e := range l.Evidence {
			if e.Namespace == "other" || strings.HasPrefix(e.UID, "foreign") || strings.Contains(e.Text, "intrusa") || strings.Contains(e.Source, "foreign") {
				t.Fatalf("%v: evidência de outro namespace em %s: %+v", applied, l.ID, e)
			}
		}
	}
	for _, rv := range r.Routes {
		if rv.State == StateReady && (rv.Coverage != CoverageComplete || len(rv.Gaps) > 0) {
			t.Fatalf("%v: rota pronta com %s e lacunas %v", applied, rv.Coverage, rv.Gaps)
		}
	}
	for _, e := range r.Timeline {
		if strings.Contains(e.Text, "api:v0") {
			t.Fatalf("%v: baseline conflitante virou mudança: %+v", applied, e)
		}
	}
}

func TestNoNoiseMakesAnythingFalselyReady(t *testing.T) {
	rng := rand.New(rand.NewPCG(2026, 12))
	for range 3000 {
		in, applied := noisy(rng, healthy())
		checkInvariants(t, analyze(t, in), applied)
	}
}

func TestCronJobIgnoresNoiseFromForeignJobs(t *testing.T) {
	rng := rand.New(rand.NewPCG(5, 8))
	for range 500 {
		base := healthy()
		cronTarget(&base)
		base.Network = &netpath.Report{}
		base.Controller.Desired, base.Controller.Active = N(1), N(0)
		in, applied := noisy(rng, base)
		r := analyze(t, in)
		checkInvariants(t, r, applied)
	}
}

func TestConfirmedProblemsSurviveAnyNoise(t *testing.T) {
	rng := rand.New(rand.NewPCG(12, 2026))
	for range 3000 {
		in, applied := noisy(rng, crashing())
		r := analyze(t, in)
		checkInvariants(t, r, applied)
		l := link(t, r, LinkPods)
		if !Current(in.PodSource.Coverage) || !Current(ownersCoverage(in)) {
			if l.State != StateUnknown || !hasEvidence(l, "não autoritativa") {
				t.Fatalf("%v: pods de fonte sem leitura atual viraram causa: %s %q", applied, l.State, l.Text)
			}
			continue
		}
		if l.State != StateBroken || !strings.Contains(l.Text, "CrashLoopBackOff") {
			t.Fatalf("%v: CrashLoop confirmado sumiu: %s %q", applied, l.State, l.Text)
		}
		found := false
		for _, e := range l.Evidence {
			found = found || e.UID == "uid-api-a" && e.Text == "CrashLoopBackOff (container api)"
		}
		if !found {
			t.Fatalf("%v: evidência do CrashLoop sumiu: %+v", applied, l.Evidence)
		}
		if strings.HasPrefix(r.Verdict, "Pronto") || strings.HasPrefix(r.Verdict, "Sem falha") {
			t.Fatalf("%v: veredito positivo com falha confirmada: %q", applied, r.Verdict)
		}
	}
}

var containerReasons = []string{"", "CrashLoopBackOff", "ImagePullBackOff", "ErrImagePull", "CreateContainerConfigError", "ContainerCreating"}

var negative = regexp.MustCompile(`(^|[ (/])-[0-9]`)

var mixedNoises = []noise{
	{"pod duplicado", func(rng *rand.Rand, in *Input) {
		if len(in.Pods) == 0 {
			return
		}
		p := in.Pods[rng.IntN(len(in.Pods))]
		p.ResourceVersion = fmt.Sprintf("dup-%d", rng.IntN(9))
		p.Ready = []string{condTrue, condFalse, ""}[rng.IntN(3)]
		in.Pods = append(in.Pods, p)
	}},
	{"probes em varios containers", func(rng *rand.Rand, in *Input) {
		if len(in.Pods) == 0 {
			return
		}
		i := rng.IntN(len(in.Pods))
		p := &in.Pods[i]
		p.Containers = append([]Container(nil), p.Containers...)
		kinds := []string{"Readiness", "Liveness", "Startup", ""}
		for k := range 1 + rng.IntN(3) {
			name := fmt.Sprintf("p%d", k)
			p.Containers = append(p.Containers, Container{Name: name, Readiness: true, Liveness: true, Startup: true, RestartsAtStart: N(0)})
			e := warning(fmt.Sprintf("ev-probe-%d-%d", i, k), p.UID, "Unhealthy", kinds[rng.IntN(len(kinds))]+" probe failed: x", at(9, rng.IntN(3)))
			e.FieldPath = "spec.containers{" + name + "}"
			in.Events = append(in.Events, e)
		}
	}},
	{"contadores negativos", func(rng *rand.Rand, in *Input) {
		neg := N(-1 - int64(rng.IntN(5)))
		if in.Controller != nil {
			c := *in.Controller
			fields := []*Count{&c.Desired, &c.Updated, &c.Ready, &c.Available, &c.Active, &c.Partition}
			*fields[rng.IntN(len(fields))] = neg
			if rng.IntN(4) == 0 {
				c.Generation, c.ObservedGeneration = -1, -1
			}
			in.Controller = &c
		}
		in.HPAs = append(in.HPAs, HPA{Name: "neg", UID: "hpa-neg", TargetKind: "Deployment", TargetName: "api", Min: N(1), Max: neg, Current: neg, Desired: neg})
		in.PDBs = append(in.PDBs, PDB{Name: "neg", UID: "pdb-neg", Selector: &Selector{}, DisruptionsAllowed: neg})
		for i := range in.Pods {
			in.Pods[i].Containers = append([]Container(nil), in.Pods[i].Containers...)
			for k := range in.Pods[i].Containers {
				in.Pods[i].Containers[k].Restarts = neg.Value
			}
		}
	}},
	{"containers multiplos", func(rng *rand.Rand, in *Input) {
		if len(in.Pods) == 0 {
			return
		}
		p := &in.Pods[rng.IntN(len(in.Pods))]
		p.Containers = append([]Container(nil), p.Containers...)
		for range 1 + rng.IntN(3) {
			p.Containers = append(p.Containers, Container{Name: fmt.Sprintf("c%d", rng.IntN(4)), WaitingReason: containerReasons[rng.IntN(len(containerReasons))]})
		}
	}},
	{"rotas mistas", func(rng *rand.Rand, in *Input) {
		if in.Network == nil {
			return
		}
		statuses := []netpath.Status{netpath.StatusOK, netpath.StatusUnknown, netpath.StatusAttention, netpath.StatusDraining, netpath.StatusBroken}
		for range 1 + rng.IntN(3) {
			r := netpath.Route{Title: fmt.Sprintf("rota-%d", rng.IntN(3))}
			for k := range 1 + rng.IntN(4) {
				r.Steps = append(r.Steps, netpath.Step{Kind: netpath.StepKind(fmt.Sprintf("passo%d", k)), Status: statuses[rng.IntN(len(statuses))], Evidence: fmt.Sprintf("e%d", rng.IntN(3))})
			}
			in.Network.Routes = append(in.Network.Routes, r)
		}
	}},
}

func tiedJobs(rng *rand.Rand, in *Input) {
	for i := range 1 + rng.IntN(4) {
		kind := []string{"Complete", "Failed"}[rng.IntN(2)]
		in.Jobs = append(in.Jobs, Controller{Kind: KindJob, Namespace: "apps", Name: fmt.Sprintf("rel-%d", rng.IntN(3)), UID: fmt.Sprintf("job-%d", i), OwnerUID: "cron-1", Conditions: []Condition{{Type: kind, Status: condTrue, Reason: "R" + kind, At: at(8+rng.IntN(2), 0)}}})
	}
}

func expectedMotives(in Input) map[string]bool {
	owners := map[string]bool{}
	for _, rs := range in.ReplicaSets {
		if rs.OwnerUID == in.Target.UID && rs.Namespace == in.Target.Namespace {
			owners[rs.UID] = true
		}
	}
	want := map[string]bool{}
	for _, p := range in.Pods {
		if p.Namespace != in.Target.Namespace || !owners[p.OwnerUID] {
			continue
		}
		for _, c := range p.Containers {
			if slices.Contains(brokenPodReasons, c.WaitingReason) {
				want[p.UID+"|"+c.WaitingReason+" (container "+c.Name+")"] = true
			}
		}
	}
	return want
}

func reversed(in Input) Input {
	in.Pods = slices.Clone(in.Pods)
	slices.Reverse(in.Pods)
	for i := range in.Pods {
		in.Pods[i].Containers = slices.Clone(in.Pods[i].Containers)
		slices.Reverse(in.Pods[i].Containers)
	}
	in.Events = slices.Clone(in.Events)
	slices.Reverse(in.Events)
	in.Jobs = slices.Clone(in.Jobs)
	slices.Reverse(in.Jobs)
	if in.Network != nil {
		net := *in.Network
		net.Routes = slices.Clone(net.Routes)
		slices.Reverse(net.Routes)
		in.Network = &net
	}
	return in
}

func TestMixedNoiseKeepsEveryConfirmedFailureAndOrder(t *testing.T) {
	rng := rand.New(rand.NewPCG(77, 99))
	all := append(slices.Clone(noises), mixedNoises...)
	for range 3000 {
		in := crashing()
		in.Network = &netpath.Report{Routes: slices.Clone(in.Network.Routes)}
		var applied []string
		for range 1 + rng.IntN(5) {
			n := all[rng.IntN(len(all))]
			if in.Network == nil && n.name == "rota com lacuna interna" {
				continue
			}
			n.apply(rng, &in)
			applied = append(applied, n.name)
		}
		r := analyze(t, in)
		checkInvariants(t, r, applied)
		if !reflect.DeepEqual(r, analyze(t, reversed(in))) {
			t.Fatalf("%v: ordem da entrada mudou o relatório", applied)
		}
		pods := link(t, r, LinkPods)
		if !Current(in.PodSource.Coverage) || !Current(ownersCoverage(in)) {
			if pods.State != StateUnknown || !hasEvidence(pods, "não autoritativa") {
				t.Fatalf("%v: pods de fonte sem leitura atual viraram causa: %s %q", applied, pods.State, pods.Text)
			}
			continue
		}
		if pods.State != StateBroken {
			t.Fatalf("%v: falha confirmada sumiu do elo Pods: %s %q", applied, pods.State, pods.Text)
		}
		got := map[string]bool{}
		for _, e := range pods.Evidence {
			got[e.UID+"|"+e.Text] = true
		}
		for k := range expectedMotives(in) {
			if !got[k] && !r.Truncated {
				t.Fatalf("%v: motivo %s sumiu: %+v", applied, k, pods.Evidence)
			}
		}
		for _, rv := range r.Routes {
			if rv.Coverage == CoverageComplete && len(rv.Gaps) > 0 {
				t.Fatalf("%v: rota com lacuna e cobertura completa: %+v", applied, rv)
			}
		}
	}
}

func TestTiedJobsNeverHideAFailure(t *testing.T) {
	rng := rand.New(rand.NewPCG(4, 4))
	for range 2000 {
		in := healthy()
		cronTarget(&in)
		tiedJobs(rng, &in)
		r := analyze(t, in)
		if !reflect.DeepEqual(r, analyze(t, reversed(in))) {
			t.Fatal("ordem dos Jobs mudou o relatório")
		}
		var latest time.Time
		for _, j := range in.Jobs {
			if j.Conditions[0].At.After(latest) {
				latest = j.Conditions[0].At
			}
		}
		l := link(t, r, LinkRollout)
		for _, j := range in.Jobs {
			c := j.Conditions[0]
			if c.Type != "Failed" {
				continue
			}
			seen := false
			for _, e := range l.Evidence {
				seen = seen || e.UID == j.UID && strings.Contains(e.Text, "Failed=True")
			}
			if !seen {
				t.Fatalf("falha do Job %s sumiu: %+v", j.UID, l.Evidence)
			}
			if c.At.Equal(latest) && l.State != StateBroken {
				t.Fatalf("falha empatada no horário mais recente não quebrou o elo: %+v %+v", in.Jobs, l)
			}
		}
	}
}
