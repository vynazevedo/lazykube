package appdiag

import (
	"math/rand/v2"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/vynazevedo/lazykube/internal/netpath"
)

var notCurrent = []Coverage{CoverageDisabled, CoverageStale, CoverageUnknown, CoverageNotServed, CoverageDenied}

func TestLynxDisabledRetainedFacts(t *testing.T) {
	t.Run("pod", func(t *testing.T) {
		in := healthy()
		in.PodSource.Coverage = CoverageDisabled
		in.Pods[0].Ready = "False"
		in.Pods[0].Containers[0].WaitingReason = "CrashLoopBackOff"
		r := analyze(t, in)
		l := link(t, r, LinkPods)
		if l.State != StateUnknown || strings.Contains(r.Verdict, "CrashLoopBackOff") || !hasEvidence(l, "não autoritativa") {
			t.Fatalf("fonte desligada diagnosticada: %+v %q", l, r.Verdict)
		}
	})
	t.Run("network", func(t *testing.T) {
		in := healthy()
		in.NetworkSource.Coverage = CoverageDisabled
		in.Network.Routes[0].Steps[0].Status = netpath.StatusBroken
		r := analyze(t, in)
		l := link(t, r, LinkNetwork)
		if l.State != StateUnknown || len(r.Routes) != 0 || strings.Contains(r.Verdict, "quebrado") || !hasEvidence(l, "não autoritativa") {
			t.Fatalf("fonte desligada diagnosticada: %+v %q", l, r.Verdict)
		}
	})
}

func withoutHeld(r Report) Report {
	strip := func(ls []Link) []Link {
		out := make([]Link, len(ls))
		for i, l := range ls {
			l.Evidence = slicesFilter(l.Evidence, func(e Evidence) bool { return e.Rule != rule("fonte-nao-autoritativa") })
			out[i] = l
		}
		return out
	}
	r.Path, r.Conditions = strip(r.Path), strip(r.Conditions)
	return r
}

func slicesFilter(es []Evidence, keep func(Evidence) bool) []Evidence {
	var out []Evidence
	for _, e := range es {
		if keep(e) {
			out = append(out, e)
		}
	}
	return out
}

func clearSource(in *Input, i int) {
	switch i {
	case 0:
		in.Controller, in.Previous = nil, nil
	case 1:
		in.ReplicaSets = nil
	case 2:
		in.Jobs = nil
	case 3:
		in.Pods = nil
	case 4:
		in.Events = nil
	case 5:
		in.HPAs = nil
	case 6:
		in.PDBs = nil
	case 7:
		in.Quotas = nil
	case 8:
		in.Limits = nil
	case 9:
		in.Network = nil
	}
}

func TestFactsOfSourcesWithoutCurrentReadNeverMatter(t *testing.T) {
	rng := rand.New(rand.NewPCG(41, 2026))
	bases := []func() Input{healthy, crashing}
	for i := range 3000 {
		in, applied := noisy(rng, bases[i%len(bases)]())
		k := rng.IntN(10)
		cov := notCurrent[rng.IntN(len(notCurrent))]
		*sources(&in)[k] = Source{Coverage: cov}
		bare := in
		clearSource(&bare, k)
		r, empty := analyze(t, in), analyze(t, bare)
		if !reflect.DeepEqual(withoutHeld(r), withoutHeld(empty)) {
			t.Fatalf("%v, fonte %d %s: fatos retidos mudaram o relatório\n%q\n%q", applied, k, cov, r.Verdict, empty.Verdict)
		}
		checkInvariants(t, r, applied)
	}
}

func TestLinksFedOnlyByStaleSourcesAreNeverConclusive(t *testing.T) {
	only := map[LinkID][]int{LinkHPA: {5}, LinkNetwork: {9}, LinkPods: {3}}
	for id, srcs := range only {
		for _, cov := range notCurrent {
			for _, base := range []func() Input{healthy, crashing} {
				in := base()
				for _, k := range srcs {
					*sources(&in)[k] = Source{Coverage: cov}
				}
				l := link(t, analyze(t, in), id)
				if l.State != StateUnknown && l.State != StateNotApplicable {
					t.Fatalf("%s com %s: %+v", id, cov, l)
				}
				if l.State == StateNotApplicable && id != LinkHPA {
					t.Fatalf("%s com %s afirmou ausência: %+v", id, cov, l)
				}
			}
		}
	}
}

func TestOwnersWithoutCurrentReadNeverProveMissingPods(t *testing.T) {
	for _, cov := range notCurrent {
		in := healthy()
		in.ReplicaSetSource = Source{Coverage: cov}
		r := analyze(t, in)
		l := link(t, r, LinkPods)
		if l.State != StateUnknown || l.Coverage == CoverageComplete || !hasEvidence(l, "não autoritativa") {
			t.Fatalf("replicasets %s: pods ausentes concluídos %+v", cov, l)
		}
		for _, id := range []LinkID{LinkScheduling, LinkPDB} {
			if c := link(t, r, id); c.State != StateUnknown {
				t.Fatalf("replicasets %s: %s %+v", cov, id, c)
			}
		}
	}
}

func TestCurrentButIncompleteSourcesKeepObservedFailures(t *testing.T) {
	for _, cov := range []Coverage{CoveragePartial, CoverageCollecting} {
		in := crashing()
		in.PodSource = Source{Coverage: cov}
		r := analyze(t, in)
		l := link(t, r, LinkPods)
		if l.State != StateBroken || !strings.Contains(r.Verdict, "Cobertura parcial") || hasEvidence(l, "não autoritativa") {
			t.Fatalf("%s: falha observada perdida %+v %q", cov, l, r.Verdict)
		}
		healthyIn := healthy()
		healthyIn.PodSource = Source{Coverage: cov}
		if l := link(t, analyze(t, healthyIn), LinkPods); l.State == StateReady {
			t.Fatalf("%s: pronto com leitura incompleta %+v", cov, l)
		}
	}
}

func TestCoverageOutsideTheEnumIsUnknown(t *testing.T) {
	for _, c := range []Coverage{-1, CoverageDisabled + 1, 99} {
		in := crashing()
		in.PodSource = Source{Coverage: c}
		r := analyze(t, in)
		l := link(t, r, LinkPods)
		if l.State != StateUnknown || l.Coverage != CoverageUnknown {
			t.Fatalf("cobertura %d: %+v", c, l)
		}
	}
	if Current(CoverageDisabled+1) || known(CoverageDisabled+1) != CoverageUnknown || known(CoverageStale) != CoverageStale {
		t.Fatal("enum")
	}
}

func TestHeldEvidenceOnlyWhenFactsWereDropped(t *testing.T) {
	in := healthy()
	in.HPASource = Source{Coverage: CoverageDenied}
	if hasEvidence(link(t, analyze(t, in), LinkHPA), "não autoritativa") {
		t.Fatal("evidência sem fatos retidos")
	}
	in.HPAs = []HPA{{Name: "api", UID: "h", TargetKind: "Deployment", TargetName: "api"}, {Name: "b", UID: "h2"}}
	l := link(t, analyze(t, in), LinkHPA)
	if !hasEvidence(l, "2 fatos retidos de hpa ignorados: cobertura negada, não autoritativa.") || l.Evidence[0].Rule != rule("fonte-nao-autoritativa") {
		t.Fatalf("%+v", l.Evidence)
	}
}

func poison(in *Input, k int) {
	refusal := warning("ev-poison", "rs-5", "FailedCreate", `pods "api-5-x" is forbidden: exceeded quota: compute, requested: requests.cpu=1`, at(6, 0))
	switch k {
	case 2:
		cronTarget(in)
		in.Jobs = append(in.Jobs, Controller{Kind: KindJob, Namespace: "apps", Name: "rel-9", UID: "j-9", OwnerUID: "cron-1", Failed: N(1), Conditions: []Condition{{Type: "Failed", Status: condTrue, Reason: "BackoffLimitExceeded", At: at(9, 0)}}})
		for i := range in.Pods {
			in.Pods[i].OwnerUID = "j-9"
		}
	case 4:
		in.Events = append(in.Events, refusal, warning("ev-sched", "uid-api-a", "FailedScheduling", "0/3 nodes: Insufficient cpu", at(6, 0)))
	case 7:
		in.Events = append(in.Events, refusal)
		in.Quotas = append(in.Quotas, Quota{Name: "compute", UID: "q-1", Hard: map[string]string{"requests.cpu": "4"}, Used: map[string]string{"requests.cpu": "4"}})
	case 8:
		in.Limits = append(in.Limits, LimitRange{Name: "lr", UID: "lr-1"})
	case 9:
		if in.Network != nil && len(in.Network.Routes) > 0 {
			in.Network.Routes[0].Steps[0].Status = netpath.StatusBroken
		}
	}
}

func TestPoisonedFactsOfSourcesWithoutCurrentReadNeverMatter(t *testing.T) {
	for k := range 10 {
		for _, cov := range notCurrent {
			in := healthy()
			poison(&in, k)
			if k == 7 {
				in.QuotaSource = complete
			}
			*sources(&in)[k] = Source{Coverage: cov}
			bare := in
			clearSource(&bare, k)
			r, empty := analyze(t, in), analyze(t, bare)
			if !reflect.DeepEqual(withoutHeld(r), withoutHeld(empty)) {
				t.Fatalf("fonte %d %s: fatos envenenados mudaram o relatório\n%q\n%q", k, cov, r.Verdict, empty.Verdict)
			}
			*sources(&in)[k] = complete
			if k != 0 && k != 1 && k != 3 && k != 5 && k != 6 && reflect.DeepEqual(withoutHeld(analyze(t, in)), withoutHeld(empty)) {
				t.Fatalf("fonte %d: veneno sem efeito com leitura completa, teste vazio", k)
			}
		}
	}
}

func TestCronJobOwnersWithoutCurrentReadNeverProveNoRun(t *testing.T) {
	for _, cov := range notCurrent {
		in := cronWithJob()
		for i := range in.Pods {
			in.Pods[i].OwnerUID = "j-1"
		}
		in.JobSource = Source{Coverage: cov}
		l := link(t, analyze(t, in), LinkPods)
		if l.State != StateUnknown || !hasEvidence(l, "não autoritativa") {
			t.Fatalf("jobs %s: execução ausente concluída %+v", cov, l)
		}
	}
}

func TestHeldEvidenceLeadsAndSkipsNotApplicable(t *testing.T) {
	in := healthy()
	podAt(&in, "api-a").Scheduled = condFalse
	in.Events = append(in.Events, warning("ev-sched", "uid-api-a", "FailedScheduling", "0/3 nodes: Insufficient cpu", at(6, 0)))
	in.EventSource = Source{Coverage: CoverageDenied}
	r := analyze(t, in)
	if l := link(t, r, LinkScheduling); len(l.Evidence) < 2 || l.Evidence[0].Rule != rule("fonte-nao-autoritativa") {
		t.Fatalf("evidência não autoritativa fora do topo: %+v", l.Evidence)
	}
	pod := healthy()
	pod.Target = Target{Kind: KindPod, Namespace: "apps", Name: "api-a", UID: "uid-api-a"}
	pod.Events = append(pod.Events, warning("ev-sched", "uid-api-a", "FailedScheduling", "0/3 nodes: Insufficient cpu", at(6, 0)))
	pod.EventSource = Source{Coverage: CoverageDenied}
	if l := link(t, analyze(t, pod), LinkAdmission); l.State != StateNotApplicable || hasEvidence(l, "não autoritativa") {
		t.Fatalf("elo não aplicável marcado: %+v", l)
	}
}

func TestEmptyNetworkReportStillCountsAsHeld(t *testing.T) {
	in := healthy()
	in.Network = &netpath.Report{}
	in.NetworkSource = Source{Coverage: CoverageDenied}
	if l := link(t, analyze(t, in), LinkNetwork); !hasEvidence(l, "1 fatos retidos de rede ignorados: cobertura negada, não autoritativa.") {
		t.Fatalf("%+v", l.Evidence)
	}
}

var withInvalid = append(slices.Clone(notCurrent), Coverage(99))

func targetKinds() map[string]func() Input {
	keepNet := func(mut func(*Input)) func() Input {
		return func() Input {
			in := healthy()
			net := in.Network
			mut(&in)
			in.Network = net
			return in
		}
	}
	return map[string]func() Input{
		"deployment": healthy,
		"job":        keepNet(jobTarget),
		"cronjob":    keepNet(cronTarget),
		"cronjob com job": func() Input {
			in := cronWithJob()
			in.Network = healthy().Network
			return in
		},
		"pod": func() Input {
			in := healthy()
			in.Target = Target{Kind: KindPod, Namespace: "apps", Name: "api-a", UID: "uid-api-a"}
			return in
		},
	}
}

func TestLynxJobNetworkQuarantine(t *testing.T) {
	for _, kind := range []Kind{KindJob, KindCronJob} {
		for _, cov := range withInvalid {
			in := healthy()
			network := in.Network
			if kind == KindJob {
				jobTarget(&in)
			} else {
				cronTarget(&in)
			}
			in.Network = network
			in.Network.Routes[0].Steps[0].Status = netpath.StatusBroken
			in.NetworkSource.Coverage = cov
			l := link(t, analyze(t, in), LinkNetwork)
			if l.State != StateUnknown || !hasEvidence(l, "não autoritativa") {
				t.Fatalf("%s %d: rota descartada virou %v %q %+v", kind, cov, l.State, l.Text, l.Evidence)
			}
		}
	}
}

func TestLynxJobNetworkCurrentControl(t *testing.T) {
	for _, kind := range []Kind{KindJob, KindCronJob} {
		for _, cov := range []Coverage{CoverageComplete, CoveragePartial, CoverageCollecting} {
			in := healthy()
			network := in.Network
			if kind == KindJob {
				jobTarget(&in)
			} else {
				cronTarget(&in)
			}
			in.Network = network
			in.Network.Routes[0].Steps[0].Status = netpath.StatusBroken
			in.NetworkSource.Coverage = cov
			r := analyze(t, in)
			if l := link(t, r, LinkNetwork); l.State != StateBroken {
				t.Fatalf("%s %v: %+v", kind, cov, l)
			}
			if cov != CoverageComplete && !r.Partial {
				t.Fatalf("%s %v: sem ressalva parcial", kind, cov)
			}
		}
	}
}

func TestLynxQuarantineCombinations(t *testing.T) {
	for mask := 1; mask < 1024; mask++ {
		in := crashing()
		for k := range 10 {
			if mask&(1<<k) != 0 {
				*sources(&in)[k] = Source{Coverage: withInvalid[(mask+k)%len(withInvalid)]}
			}
		}
		bare := in
		for k := range 10 {
			if mask&(1<<k) != 0 {
				clearSource(&bare, k)
			}
		}
		if !reflect.DeepEqual(withoutHeld(analyze(t, in)), withoutHeld(analyze(t, bare))) {
			t.Fatalf("máscara %d: fatos retidos mudaram o relatório", mask)
		}
	}
}

func TestDroppingFactsNeverMakesALinkNotApplicable(t *testing.T) {
	feeds := map[int][]LinkID{0: {LinkRollout}, 1: {LinkRollout, LinkPods}, 2: {LinkRollout, LinkPods}, 3: {LinkPods, LinkScheduling, LinkProbes, LinkPDB}, 4: {LinkAdmission, LinkScheduling, LinkProbes}, 5: {LinkHPA}, 6: {LinkPDB}, 7: {LinkAdmission}, 8: {LinkAdmission}, 9: {LinkNetwork}}
	for name, base := range targetKinds() {
		for k := range 10 {
			for _, cov := range withInvalid {
				in := base()
				poison(&in, k)
				if name != "deployment" && k == 2 {
					in = base()
				}
				read := in
				*sources(&read)[k] = complete
				*sources(&in)[k] = Source{Coverage: cov}
				dropped, full := analyze(t, in), analyze(t, read)
				for _, id := range feeds[k] {
					d, f := link(t, dropped, id), link(t, full, id)
					if d.State == StateNotApplicable && f.State != StateNotApplicable {
						t.Fatalf("%s, fonte %d %d: %s não aplicável só porque os fatos foram descartados (lido: %s %q)", name, k, cov, id, f.State, f.Text)
					}
					if d.State != StateNotApplicable && d.State != StateUnknown && d.State != f.State && k != 4 && k != 7 && k != 8 {
						t.Fatalf("%s, fonte %d %d: %s concluiu %s sem a fonte", name, k, cov, id, d.State)
					}
				}
			}
		}
	}
}
