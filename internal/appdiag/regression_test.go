package appdiag

import (
	"fmt"
	"math/rand/v2"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/vynazevedo/lazykube/internal/netpath"
)

func TestLynxPartialConditionCannotYieldReady(t *testing.T) {
	cases := map[string]struct {
		mutate  func(in *Input)
		verdict string
	}{
		"hpa": {
			mutate: func(in *Input) {
				in.HPAs = []HPA{{Name: "api", UID: "h", TargetKind: "Deployment", TargetName: "api", Min: N(1), Max: N(3), Current: N(3)}}
				in.HPASource.Coverage = CoveragePartial
			},
			verdict: "Indeterminado: fonte HPA com cobertura parcial.",
		},
		"pdb": {
			mutate: func(in *Input) {
				in.PDBs = []PDB{{Name: "api", UID: "b", Selector: &Selector{}, DisruptionsAllowed: N(0)}}
				in.PDBSource.Coverage = CoverageStale
			},
			verdict: "Indeterminado: fonte PDB não foi avaliada.",
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			in := healthy()
			tc.mutate(&in)
			r := analyze(t, in)
			if strings.HasPrefix(r.Verdict, "Pronto") || r.Verdict != tc.verdict || !r.Partial {
				t.Fatalf("partial=%v verdict=%q", r.Partial, r.Verdict)
			}
		})
	}
}

func TestLynxCrossNamespaceOwners(t *testing.T) {
	t.Run("replicaset", func(t *testing.T) {
		in := healthy()
		in.ReplicaSets = append(in.ReplicaSets, ReplicaSet{Namespace: "other", Name: "intruder", UID: "foreign", OwnerUID: in.Target.UID, Revision: in.Controller.Revision, Replicas: N(1), Ready: N(0)})
		if l := link(t, analyze(t, in), LinkRollout); l.State != StateReady {
			t.Fatalf("foreign RS consumed: %+v", l)
		}
	})
	t.Run("job", func(t *testing.T) {
		in := healthy()
		cronTarget(&in)
		in.Jobs = []Controller{{Kind: KindJob, Namespace: "other", Name: "intruder", UID: "j", OwnerUID: in.Target.UID, Conditions: []Condition{{Type: "Failed", Status: condTrue, Reason: "BackoffLimitExceeded", At: at(9, 0)}}}}
		if l := link(t, analyze(t, in), LinkRollout); l.State == StateBroken {
			t.Fatalf("foreign Job consumed: %+v", l)
		}
	})
	t.Run("pods do replicaset alheio", func(t *testing.T) {
		in := healthy()
		in.ReplicaSets = append(in.ReplicaSets, ReplicaSet{Namespace: "other", Name: "intruder", UID: "foreign", OwnerUID: in.Target.UID})
		p := readyPod("intruder-x")
		p.Namespace, p.OwnerUID, p.Containers[0].WaitingReason = "other", "foreign", "CrashLoopBackOff"
		in.Pods = append(in.Pods, p)
		in.Events = append(in.Events, warning("ev-f", "foreign", "FailedCreate", `pods "x" is forbidden: exceeded quota: compute`, at(6, 0)))
		r := analyze(t, in)
		if r.Verdict != "Pronto nos objetos observados; tráfego não testado." {
			t.Fatalf("objeto de outro namespace entrou no diagnóstico: %q", r.Verdict)
		}
	})
	t.Run("controlador e snapshot de outro namespace", func(t *testing.T) {
		in := healthy()
		prev := *in.Controller
		prev.Namespace, prev.Images = "other", []Image{{Container: "api", Image: "api:v1"}}
		in.Previous = &prev
		r := analyze(t, in)
		if hasEvidence(link(t, r, LinkRollout), "Mudança observada") || len(r.Timeline) != 0 {
			t.Fatalf("baseline de outro namespace: %+v", r.Timeline)
		}
		in = healthy()
		in.Controller.Namespace = "other"
		if l := link(t, analyze(t, in), LinkRollout); l.State != StateUnknown {
			t.Fatalf("controlador de outro namespace aceito: %+v", l)
		}
	})
	t.Run("pod alvo de outro namespace", func(t *testing.T) {
		in := healthy()
		in.Target = Target{Kind: KindPod, Namespace: "other", Name: "api-a", UID: "uid-api-a"}
		in.Controller = nil
		if l := link(t, analyze(t, in), LinkPods); l.State == StateReady {
			t.Fatalf("pod de outro namespace aceito como alvo: %+v", l)
		}
	})
}

func TestLynxRoutesKeepGapsAndStaleness(t *testing.T) {
	t.Run("lacuna interna", func(t *testing.T) {
		in := healthy()
		in.Network.Routes = []netpath.Route{{Title: "route", Steps: []netpath.Step{{Kind: netpath.StepClass, Status: netpath.StatusUnknown, Evidence: "IngressClasses denied"}, {Kind: netpath.StepService, Status: netpath.StatusBroken, Evidence: "missing service"}}}}
		r := analyze(t, in)
		if !r.Partial || !strings.Contains(fmt.Sprint(r), "IngressClasses denied") {
			t.Fatalf("network gap discarded: partial=%v route=%+v verdict=%q", r.Partial, r.Routes, r.Verdict)
		}
		rv := r.Routes[0]
		if rv.State != StateBroken || rv.Coverage != CoveragePartial || len(rv.Gaps) != 1 || rv.Gaps[0] != "IngressClass: IngressClasses denied" {
			t.Fatalf("rota: %+v", rv)
		}
		if !hasEvidence(link(t, r, LinkNetwork), "IngressClasses denied") {
			t.Fatal("lacuna fora da evidência do elo Rede")
		}
		if !strings.HasSuffix(r.Verdict, "Cobertura parcial; pode haver outros bloqueios.") {
			t.Fatalf("veredito sem ressalva de cobertura: %q", r.Verdict)
		}
	})
	t.Run("rotas desatualizadas", func(t *testing.T) {
		in := healthy()
		in.NetworkSource.Coverage = CoverageStale
		r := analyze(t, in)
		l := link(t, r, LinkNetwork)
		if len(r.Routes) != 0 || l.State != StateUnknown || l.Text != "Rede: indeterminado, cobertura desatualizada." || !hasEvidence(l, "não autoritativa") {
			t.Fatalf("rota desatualizada usada: %+v %+v", r.Routes, l)
		}
	})
	t.Run("rota quebrada de fonte desatualizada nao vira causa", func(t *testing.T) {
		in := healthy()
		in.NetworkSource.Coverage = CoverageStale
		in.Network.Routes = []netpath.Route{route("r", netpath.StatusBroken, netpath.StepService, "x")}
		r := analyze(t, in)
		if l := link(t, r, LinkNetwork); len(r.Routes) != 0 || l.State != StateUnknown || !strings.HasPrefix(r.Verdict, "Indeterminado") {
			t.Fatalf("rota quebrada retida virou causa: %+v %+v", r.Routes, l)
		}
	})
}

func TestLynxPendingDoesNotHideCrash(t *testing.T) {
	in := healthy()
	in.Pods[0].Containers[0].WaitingReason = "CrashLoopBackOff"
	in.Pods[1].Phase = podPending
	in.Pods[2].Phase = podPending
	l := link(t, analyze(t, in), LinkPods)
	if l.State != StateBroken || l.Text != "Pods: 1/3 com CrashLoopBackOff; observado desde 12:00:00." {
		t.Fatalf("confirmed crash disappears: %+v", l)
	}
	if !hasEvidence(l, "CrashLoopBackOff") || !hasEvidence(l, "Pending") || l.Evidence[0].Text != "CrashLoopBackOff (container api)" {
		t.Fatalf("motivos preservados na ordem de gravidade: %+v", l.Evidence)
	}
}

func TestEveryPodMotiveStaysInTheEvidence(t *testing.T) {
	in := healthy()
	in.Pods[0].Containers[0].WaitingReason = "ImagePullBackOff"
	in.Pods[1].Containers[0].WaitingReason = "ImagePullBackOff"
	in.Pods[2].Containers[0].WaitingReason = "CrashLoopBackOff"
	l := link(t, analyze(t, in), LinkPods)
	if l.State != StateBroken || !strings.Contains(l.Text, "2/3 com ImagePullBackOff") || !hasEvidence(l, "CrashLoopBackOff") {
		t.Fatalf("%+v", l)
	}
}

func TestLynxUnknownCountersNotReady(t *testing.T) {
	cases := map[string]struct {
		mutate func(in *Input)
		id     LinkID
	}{
		"rollout sem updated":   {func(in *Input) { in.Controller.Updated = Count{} }, LinkRollout},
		"rollout sem available": {func(in *Input) { in.Controller.Available = Count{} }, LinkRollout},
		"statefulset sem updated": {func(in *Input) {
			statefulSet(in)
			in.Controller.Strategy, in.Controller.Updated = "RollingUpdate", Count{}
		}, LinkRollout},
		"job sem ativos": {func(in *Input) {
			jobTarget(in)
			in.Controller.Active = Count{}
		}, LinkRollout},
		"hpa sem limites": {func(in *Input) {
			in.HPAs = []HPA{{Name: "api", UID: "h", TargetKind: "Deployment", TargetName: "api", Current: N(3)}}
		}, LinkHPA},
		"hpa no minimo sem maximo": {func(in *Input) {
			in.HPAs = []HPA{{Name: "api", UID: "h", TargetKind: "Deployment", TargetName: "api", Current: N(1), Min: N(1)}}
		}, LinkHPA},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			in := healthy()
			tc.mutate(&in)
			r := analyze(t, in)
			l := link(t, r, tc.id)
			if l.State == StateReady || strings.Contains(l.Text, "?") {
				t.Fatalf("contador desconhecido virou pronto: %+v", l)
			}
			if strings.HasPrefix(r.Verdict, "Pronto") {
				t.Fatalf("veredito pronto: %q", r.Verdict)
			}
		})
	}
	in := healthy()
	in.HPAs = []HPA{{Name: "api", UID: "h", TargetKind: "Deployment", TargetName: "api", Min: N(1), Max: N(3), Current: N(3), Conditions: []Condition{{Type: "ScalingLimited", Status: condTrue, Reason: "TooManyReplicas"}}}}
	if l := link(t, analyze(t, in), LinkHPA); l.Text != "HPA: escala limitada segundo o controlador (TooManyReplicas); réplicas desejadas não lidas." {
		t.Fatalf("%q", l.Text)
	}
}

func TestLynxComposedCaveats(t *testing.T) {
	long := strings.Repeat("x", 2000)
	cases := map[string]struct {
		mutate func(in *Input)
		tails  []string
	}{
		"rede": {func(in *Input) {
			in.Network.Routes = []netpath.Route{route("route", netpath.StatusBroken, netpath.StepService, long)}
		}, []string{"Tráfego não testado."}},
		"agendamento": {func(in *Input) {
			in.Pods[0].Scheduled = condFalse
			in.Events = []Event{warning("ev", in.Pods[0].UID, "FailedScheduling", long, at(9, 0))}
		}, []string{"; elegibilidade completa não avaliada."}},
		"rede em drenagem": {func(in *Input) {
			in.Network.Routes = []netpath.Route{route("route", netpath.StatusDraining, netpath.StepEndpoints, long)}
		}, []string{"; o tráfego não foi testado."}},
		"job": {func(in *Input) {
			jobTarget(in)
			in.Controller.Conditions = []Condition{{Type: "Failed", Status: condTrue, Reason: long}}
		}, []string{" observado."}},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			in := healthy()
			tc.mutate(&in)
			in.PodSource.Coverage = CoveragePartial
			r := analyze(t, in)
			if len(r.Verdict) > MaxText || !strings.HasSuffix(r.Verdict, " Cobertura parcial; pode haver outros bloqueios.") {
				t.Fatalf("%d bytes %q", len(r.Verdict), r.Verdict)
			}
			for _, tail := range tc.tails {
				if !strings.Contains(r.Verdict, tail+" Cobertura parcial") {
					t.Fatalf("ressalva %q perdida: %q", tail, r.Verdict)
				}
			}
		})
	}
}

func TestLynxCapsMarkPartial(t *testing.T) {
	in := healthy()
	in.Pods = nil
	for i := range 90 {
		p := readyPod(fmt.Sprintf("api-%03d", i))
		p.Ready = condFalse
		in.Pods = append(in.Pods, p)
		in.Events = append(in.Events, warning(fmt.Sprintf("e%d", i), p.UID, "Unhealthy", "Readiness probe failed", at(9, 0)))
	}
	r := analyze(t, in)
	if !r.Truncated || !r.Partial || !strings.HasSuffix(r.Verdict, "Cobertura parcial; pode haver outros bloqueios.") {
		t.Fatalf("evidence cap: truncated=%v partial=%v verdict=%q", r.Truncated, r.Partial, r.Verdict)
	}
	in = healthy()
	in.Controller.Conditions = nil
	for i := range 201 {
		in.Controller.Conditions = append(in.Controller.Conditions, Condition{Type: fmt.Sprintf("cond%d", i), Status: condTrue, At: at(9, 0)})
	}
	r = analyze(t, in)
	if len(r.Timeline) != MaxTimeline || !r.Truncated || !r.Partial || strings.HasPrefix(r.Verdict, "Pronto") {
		t.Fatalf("timeline cap: len=%d truncated=%v partial=%v verdict=%q", len(r.Timeline), r.Truncated, r.Partial, r.Verdict)
	}
	if r.Verdict != "Sem falha confirmada nos objetos lidos; relatório cortado nos tetos de evidência ou timeline, cobertura parcial; tráfego não testado." {
		t.Fatalf("%q", r.Verdict)
	}
}

func TestLynxAllReportStrings(t *testing.T) {
	for _, payload := range []string{"\xff\xfe", strings.Repeat("界", 1000), "\x1b]8;;https://evil\x07\u202e"} {
		in := healthy()
		cronTarget(&in)
		in.Jobs = []Controller{{Kind: Kind(payload), Namespace: "apps", Name: "j", UID: "j", OwnerUID: in.Target.UID, Conditions: []Condition{{Type: "Failed", Status: condTrue, Reason: "Failed", At: at(9, 0)}}}}
		r := analyze(t, in)
		if l := link(t, r, LinkRollout); l.State == StateBroken {
			t.Fatalf("filho de tipo desconhecido aceito como Job: %+v", l)
		}
		in.Controller.Kind, in.Target.Kind = KindCronJob, KindCronJob
		in.Jobs[0].Kind = KindJob
		in.Controller.Name = payload
		r = analyze(t, in)
		eachString(reflect.ValueOf(r), "Report", func(path, s string) {
			if len(s) > MaxText || !utf8.ValidString(s) || strings.ContainsFunc(s, unsafeRune) {
				t.Errorf("unsafe %s bytes=%d", path, len(s))
			}
		})
	}
}

func TestControllerEvidenceKindIsSanitized(t *testing.T) {
	e := controllerEvidence(&Controller{Kind: Kind("\x1b[2J\u202e" + strings.Repeat("A", 3000))}, "x", "y")
	if len(e.Kind) > MaxText || strings.ContainsFunc(e.Kind, unsafeRune) {
		t.Fatalf("%q", e.Kind)
	}
}

func TestForeignJobEventsStayOutOfTheCronJob(t *testing.T) {
	in := healthy()
	cronTarget(&in)
	in.Jobs = []Controller{{Kind: KindJob, Namespace: "other", Name: "intruso", UID: "foreign-job", OwnerUID: in.Target.UID}}
	in.Events = []Event{{UID: "ev", Type: typeWarning, Reason: "FailedCreate", Message: `pods "x" is forbidden: exceeded quota: intrusa`, InvolvedUID: "foreign-job", Last: at(6, 0)}}
	if l := link(t, analyze(t, in), LinkAdmission); l.State == StateBroken || len(l.Evidence) != 0 {
		t.Fatalf("evento de Job de outro namespace: %+v", l)
	}
}

func TestLynxR2MultipleContainerFailures(t *testing.T) {
	for _, names := range [][2]string{{"a-image", "z-crash"}, {"z-image", "a-crash"}} {
		in := healthy()
		in.Pods[0].Containers = []Container{{Name: names[0], WaitingReason: "ImagePullBackOff"}, {Name: names[1], WaitingReason: "CrashLoopBackOff"}}
		in.Pods[0].Ready = condFalse
		r := analyze(t, in)
		l := link(t, r, LinkPods)
		if l.State != StateBroken || !hasEvidence(l, "CrashLoopBackOff (container "+names[1]+")") || !hasEvidence(l, "ImagePullBackOff (container "+names[0]+")") {
			t.Fatalf("%v: segunda falha apagada: %+v", names, l)
		}
		var ids []string
		for _, e := range r.Timeline {
			ids = append(ids, e.ID)
		}
		if !strings.Contains(fmt.Sprint(ids), "pod/CrashLoopBackOff/"+names[1]) || !strings.Contains(fmt.Sprint(ids), "pod/ImagePullBackOff/"+names[0]) {
			t.Fatalf("%v: timeline sem os dois motivos: %v", names, ids)
		}
	}
}

func TestEveryContainerTerminationAndProbeStays(t *testing.T) {
	in := healthy()
	in.Pods[0].Containers = []Container{
		{Name: "api", Readiness: true, LastTerminated: &Termination{Reason: "Error", ExitCode: 1, FinishedAt: at(2, 0)}},
		{Name: "side", Readiness: true, LastTerminated: &Termination{Reason: "OOMKilled", ExitCode: 137, FinishedAt: at(3, 0)}},
	}
	in.Pods[0].Ready = condFalse
	ev := func(uid, c string) Event {
		e := warning(uid, "uid-api-a", "Unhealthy", "Readiness probe failed: 503", at(4, 0))
		e.FieldPath = "spec.containers{" + c + "}"
		return e
	}
	in.Events = []Event{ev("ev-api", "api"), ev("ev-side", "side")}
	r := analyze(t, in)
	pods := link(t, r, LinkPods)
	if !hasEvidence(pods, "Container api: Encerramento 1; causa não confirmada.") || !hasEvidence(pods, "Container side: OOMKilled às 12:03:00; exit code 137.") {
		t.Fatalf("encerramento de algum container sumiu: %+v", pods.Evidence)
	}
	probe := link(t, r, LinkProbes)
	n := 0
	for _, e := range probe.Evidence {
		if e.UID == "ev-api" || e.UID == "ev-side" {
			n++
		}
	}
	if n != 2 {
		t.Fatalf("readiness de um dos containers sumiu: %+v", probe.Evidence)
	}
}

func TestLynxR2JobWithoutExecution(t *testing.T) {
	cases := []struct {
		name    string
		active  Count
		state   State
		text    string
		counted bool
	}{
		{"zero ativos com contadores zerados", N(0), StateUnknown, "Job sem condição final e sem execução ativa observada.", true},
		{"ativos desconhecidos", Count{}, StateUnknown, "Job sem condição final e sem execução ativa observada.", false},
		{"um ativo com demais desconhecidos", N(1), StateReady, "Job em execução: 1 ativos, sem condição final.", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			in := healthy()
			in.Target = Target{Kind: KindJob, Namespace: "apps", Name: "job", UID: "job-uid"}
			in.Controller = &Controller{Kind: KindJob, Namespace: "apps", Name: "job", UID: "job-uid", Generation: 1, ObservedGeneration: 1, Active: tc.active}
			if tc.counted {
				in.Controller.Succeeded, in.Controller.Failed = N(0), N(0)
			}
			in.Pods, in.Network = nil, nil
			r := analyze(t, in)
			l := link(t, r, LinkRollout)
			if l.State != tc.state || l.Text != tc.text || strings.Contains(l.Text, "?") {
				t.Fatalf("%s %q", l.State, l.Text)
			}
			if tc.state != StateReady && strings.HasPrefix(r.Verdict, "Pronto") {
				t.Fatalf("veredito %q", r.Verdict)
			}
		})
	}
}

func TestLynxR2CronJobTiedFinish(t *testing.T) {
	jobs := []Controller{
		{Kind: KindJob, Namespace: "apps", Name: "a-complete", UID: "job-a", OwnerUID: "cron-uid", Conditions: []Condition{{Type: "Complete", Status: condTrue, At: at(9, 0)}}},
		{Kind: KindJob, Namespace: "apps", Name: "z-failed", UID: "job-z", OwnerUID: "cron-uid", Conditions: []Condition{{Type: "Failed", Status: condTrue, Reason: "BackoffLimitExceeded", At: at(9, 0)}}},
	}
	for _, order := range [][]int{{0, 1}, {1, 0}} {
		in := healthy()
		in.Target = Target{Kind: KindCronJob, Namespace: "apps", Name: "cron", UID: "cron-uid"}
		in.Controller = &Controller{Kind: KindCronJob, Namespace: "apps", Name: "cron", UID: "cron-uid", Generation: 1, ObservedGeneration: 1, LastSchedule: at(8, 0)}
		in.Pods, in.Network = nil, nil
		in.Jobs = []Controller{jobs[order[0]], jobs[order[1]]}
		r := analyze(t, in)
		l := link(t, r, LinkRollout)
		want := "Job falhou: BackoffLimitExceeded observado; 2 Jobs com o mesmo horário de condição, ordem entre eles não determinada."
		if strings.HasPrefix(r.Verdict, "Pronto") || l.State != StateBroken || l.Text != want {
			t.Fatalf("tied failure erased: verdict=%q rollout=%+v", r.Verdict, l)
		}
		if !hasEvidence(l, "BackoffLimitExceeded") || !hasEvidence(l, "sem falha, mesmo horário") {
			t.Fatalf("evidências dos empatados: %+v", l.Evidence)
		}
	}
}

func TestOlderJobFailureStaysAsEvidence(t *testing.T) {
	in := healthy()
	cronTarget(&in)
	in.Jobs = []Controller{
		{Kind: KindJob, Namespace: "apps", Name: "rel-1", UID: "job-1", OwnerUID: "cron-1", Conditions: []Condition{{Type: "Failed", Status: condTrue, Reason: "DeadlineExceeded", At: at(2, 0)}}},
		{Kind: KindJob, Namespace: "apps", Name: "rel-2", UID: "job-2", OwnerUID: "cron-1", Conditions: []Condition{{Type: "Complete", Status: condTrue, At: at(9, 0)}}},
	}
	l := link(t, analyze(t, in), LinkRollout)
	if l.State != StateReady || !hasEvidence(l, "falha anterior à execução mais recente: Failed=True DeadlineExceeded") {
		t.Fatalf("%+v", l)
	}
}

func TestLynxR2RouteOrderAndCoverage(t *testing.T) {
	good := okRoute("same")
	gap := okRoute("same")
	gap.Steps = append([]netpath.Step{{Kind: netpath.StepClass, Status: netpath.StatusUnknown, Evidence: "class unavailable"}}, gap.Steps...)
	gap.Steps = append(gap.Steps, netpath.Step{Kind: netpath.StepEndpoints, Status: netpath.StatusBroken, Evidence: "no endpoints"})
	in := healthy()
	in.Network = &netpath.Report{Routes: []netpath.Route{good, gap}}
	a := analyze(t, in)
	in.Network = &netpath.Report{Routes: []netpath.Route{gap, good}}
	b := analyze(t, in)
	if !reflect.DeepEqual(a, b) {
		t.Fatalf("títulos iguais mudam o relatório: %+v x %+v", a.Routes, b.Routes)
	}
	gap.Title, good.Title = "a-gap", "z-good"
	in.Network = &netpath.Report{Routes: []netpath.Route{gap, good}}
	c := analyze(t, in)
	for _, r := range c.Routes {
		if r.Title == "z-good" && (r.State != StateReady || r.Coverage != CoverageComplete || len(r.Gaps) != 0) {
			t.Fatalf("rota alheia herdou a lacuna: %+v", r)
		}
		if r.Title == "a-gap" && (r.State != StateBroken || r.Coverage != CoveragePartial) {
			t.Fatalf("rota com lacuna: %+v", r)
		}
	}
	if l := link(t, c, LinkNetwork); l.Coverage != CoveragePartial || !c.Partial {
		t.Fatalf("o elo agrega a lacuna: %+v", l)
	}
}

func TestEveryCauseStaysInTheEvidence(t *testing.T) {
	t.Run("quota e limitrange juntos", func(t *testing.T) {
		in := healthy()
		fc := func(uid, msg string) Event {
			e := warning(uid, "rs-5", "FailedCreate", msg, at(6, 0))
			e.InvolvedKind, e.FieldPath = "ReplicaSet", ""
			return e
		}
		in.Quotas = []Quota{{Name: "a", UID: "q-a", Hard: map[string]string{"pods": "1"}, Used: map[string]string{"pods": "1"}}, {Name: "b", UID: "q-b", Hard: map[string]string{"pods": "2"}, Used: map[string]string{"pods": "2"}}}
		in.Events = []Event{
			fc("ev-a", `pods "x" is forbidden: exceeded quota: a, requested: pods=1`),
			fc("ev-b", `pods "y" is forbidden: exceeded quota: b, requested: pods=1`),
			fc("ev-l", `pods "z" is forbidden: maximum cpu usage per Container is 500m, but limit is 1`),
		}
		l := link(t, analyze(t, in), LinkAdmission)
		for _, want := range []string{"exceeded quota: a", "exceeded quota: b", "usage per Container", "usado/limite: pods 1/1", "usado/limite: pods 2/2"} {
			if !hasEvidence(l, want) {
				t.Fatalf("%q sumiu: %+v", want, l.Evidence)
			}
		}
	})
	t.Run("todas as quotas no limite", func(t *testing.T) {
		in := healthy()
		in.Quotas = []Quota{{Name: "a", UID: "q-a", Hard: map[string]string{"pods": "1"}, Used: map[string]string{"pods": "1"}}, {Name: "b", UID: "q-b", Hard: map[string]string{"cpu": "2"}, Used: map[string]string{"cpu": "2"}}}
		l := link(t, analyze(t, in), LinkAdmission)
		if l.State != StateAttention || !hasEvidence(l, "pods 1/1") || !hasEvidence(l, "cpu 2/2") {
			t.Fatalf("%+v", l)
		}
	})
	t.Run("todos os eventos de agendamento", func(t *testing.T) {
		in := healthy()
		p := podAt(&in, "api-c")
		p.Scheduled, p.Ready, p.Phase = condFalse, condFalse, podPending
		in.Events = []Event{
			warning("ev-new", "uid-api-c", "FailedScheduling", "0/3 nodes are available: 3 node(s) had untolerated taint {x: y}.", at(7, 0)),
			warning("ev-old", "uid-api-c", "FailedScheduling", "0/3 nodes are available: 3 Insufficient cpu.", at(5, 0)),
		}
		l := link(t, analyze(t, in), LinkScheduling)
		if !hasEvidence(l, "untolerated taint") || !hasEvidence(l, "Insufficient cpu") {
			t.Fatalf("%+v", l.Evidence)
		}
	})
	t.Run("todas as condicoes do hpa", func(t *testing.T) {
		in := healthy()
		in.HPAs = []HPA{{Name: "api", UID: "h", TargetKind: "Deployment", TargetName: "api", Min: N(1), Max: N(5), Current: N(3), Desired: N(3), Conditions: []Condition{
			{Type: "AbleToScale", Status: condFalse, Reason: "FailedGetScale"},
			{Type: "ScalingActive", Status: condFalse, Reason: "FailedGetResourceMetric"},
			{Type: "ScalingLimited", Status: condTrue, Reason: "TooFewReplicas"},
		}}}
		l := link(t, analyze(t, in), LinkHPA)
		if l.Text != "HPA sem métrica utilizável segundo o controlador: FailedGetResourceMetric." {
			t.Fatalf("%q", l.Text)
		}
		for _, want := range []string{"AbleToScale=False FailedGetScale", "ScalingActive=False FailedGetResourceMetric", "ScalingLimited=True TooFewReplicas"} {
			if !hasEvidence(l, want) {
				t.Fatalf("%q sumiu: %+v", want, l.Evidence)
			}
		}
	})
	t.Run("replicaset novo com prazo excedido", func(t *testing.T) {
		in := healthy()
		in.Controller.Revision = "6"
		in.Controller.Conditions = []Condition{{Type: "Progressing", Status: condFalse, Reason: "ProgressDeadlineExceeded"}}
		in.ReplicaSets = append(in.ReplicaSets, ReplicaSet{Namespace: "apps", Name: "api-6", UID: "rs-6", OwnerUID: "dep-1", Revision: "6", Replicas: N(2), Ready: N(0)})
		l := link(t, analyze(t, in), LinkRollout)
		if l.State != StateBroken || !hasEvidence(l, "0/2 prontas") {
			t.Fatalf("%+v", l)
		}
	})
	t.Run("condicao duplicada nao esconde falha", func(t *testing.T) {
		for _, order := range [][]int{{0, 1}, {1, 0}} {
			in := healthy()
			jobTarget(&in)
			cs := []Condition{{Type: "Failed", Status: condFalse}, {Type: "Failed", Status: condTrue, Reason: "BackoffLimitExceeded"}}
			in.Controller.Conditions = []Condition{cs[order[0]], cs[order[1]]}
			if l := link(t, analyze(t, in), LinkRollout); l.State != StateBroken {
				t.Fatalf("%v: %+v", order, l)
			}
		}
	})
}

func duplicated() Input {
	in := busy()
	dupPod := in.Pods[0]
	dupPod.Containers = []Container{{Name: "api", WaitingReason: "CrashLoopBackOff"}, {Name: "api", WaitingReason: "ImagePullBackOff", Readiness: true}}
	dupPod.Ready = condFalse
	in.Pods = append(in.Pods, dupPod)
	e := in.Events[0]
	e.Count, e.First = 9, e.First.Add(-time.Hour)
	in.Events = append(in.Events, e)
	rs := in.ReplicaSets[0]
	rs.Ready = N(1)
	in.ReplicaSets = append(in.ReplicaSets, rs)
	in.Controller.Conditions = append(in.Controller.Conditions, Condition{Type: "Progressing", Status: condTrue, Reason: "NewReplicaSetAvailable"})
	in.Controller.Images = append(in.Controller.Images, Image{Container: "api", Image: "api:v3"})
	in.Previous.Images = append(in.Previous.Images, Image{Container: "api", Image: "api:v0"})
	h := in.HPAs[1]
	h.Current = N(2)
	h.Conditions = []Condition{{Type: "AbleToScale", Status: condFalse, Reason: "A"}, {Type: "AbleToScale", Status: condFalse, Reason: "B"}}
	in.HPAs = append(in.HPAs, h)
	p := in.PDBs[1]
	p.DisruptionsAllowed = N(3)
	in.PDBs = append(in.PDBs, p)
	in.Quotas = append(in.Quotas, Quota{Name: "a", UID: "q-1", Hard: map[string]string{"pods": "1"}, Used: map[string]string{"pods": "1"}})
	in.Limits = append(in.Limits, LimitRange{Name: "a", UID: "lr-1"})
	in.Jobs = []Controller{
		{Kind: KindJob, Namespace: "apps", Name: "j", UID: "j-1", OwnerUID: "x", Conditions: []Condition{{Type: "Complete", Status: condTrue}}},
		{Kind: KindJob, Namespace: "apps", Name: "j", UID: "j-1", OwnerUID: "x", Conditions: []Condition{{Type: "Failed", Status: condTrue}}},
	}
	in.Network.Routes = append(in.Network.Routes, route("Ingress apps/api a.example.com /", netpath.StatusBroken, netpath.StepService, "duplicada"))
	return in
}

func TestDuplicatesNeverLetInputOrderDecide(t *testing.T) {
	want := analyze(t, duplicated())
	rng := rand.New(rand.NewPCG(21, 34))
	mix := func(n int, swap func(i, j int)) { rng.Shuffle(n, swap) }
	for i := range 300 {
		in := shuffled(rng, duplicated())
		for k := range in.Pods {
			cs := in.Pods[k].Containers
			mix(len(cs), func(a, b int) { cs[a], cs[b] = cs[b], cs[a] })
		}
		cs := append([]Condition(nil), in.Controller.Conditions...)
		mix(len(cs), func(a, b int) { cs[a], cs[b] = cs[b], cs[a] })
		in.Controller.Conditions = cs
		prev := *in.Previous
		prev.Images = append([]Image(nil), prev.Images...)
		mix(len(prev.Images), func(a, b int) { prev.Images[a], prev.Images[b] = prev.Images[b], prev.Images[a] })
		in.Previous = &prev
		for k := range in.HPAs {
			hc := append([]Condition(nil), in.HPAs[k].Conditions...)
			mix(len(hc), func(a, b int) { hc[a], hc[b] = hc[b], hc[a] })
			in.HPAs[k].Conditions = hc
		}
		mix(len(in.Jobs), func(a, b int) { in.Jobs[a], in.Jobs[b] = in.Jobs[b], in.Jobs[a] })
		if got := analyze(t, in); !reflect.DeepEqual(got, want) {
			t.Fatalf("permutação %d com duplicatas mudou o relatório", i)
		}
	}
}

func TestOOMFirstDoesNotHideTheNextTermination(t *testing.T) {
	in := healthy()
	in.Pods[0].Containers = []Container{
		{Name: "a-oom", LastTerminated: &Termination{Reason: "OOMKilled", ExitCode: 137, FinishedAt: at(3, 0)}},
		{Name: "z-err", LastTerminated: &Termination{Reason: "Error", ExitCode: 2, FinishedAt: at(4, 0)}},
	}
	l := link(t, analyze(t, in), LinkPods)
	if l.Text != "Container a-oom: OOMKilled às 12:03:00; exit code 137." || !hasEvidence(l, "Container z-err: Encerramento 2; causa não confirmada.") {
		t.Fatalf("%q %+v", l.Text, l.Evidence)
	}
}

func TestDuplicatedFailedConditionsDoNotDependOnOrder(t *testing.T) {
	cs := []Condition{{Type: "Failed", Status: condTrue, Reason: "DeadlineExceeded"}, {Type: "Failed", Status: condTrue, Reason: "BackoffLimitExceeded"}}
	var texts []string
	for _, order := range [][]int{{0, 1}, {1, 0}} {
		in := healthy()
		jobTarget(&in)
		in.Controller.Conditions = []Condition{cs[order[0]], cs[order[1]]}
		texts = append(texts, link(t, analyze(t, in), LinkRollout).Text)
	}
	if texts[0] != texts[1] {
		t.Fatalf("condições duplicadas dependem da ordem: %q x %q", texts[0], texts[1])
	}
}

func readinessOn(in *Input, p *Pod, names ...string) {
	for _, name := range names {
		e := warning("ev-"+p.Name+"-"+name, p.UID, "Unhealthy", "Readiness probe failed: 503", at(9, 0))
		e.FieldPath = "spec.containers{" + name + "}"
		in.Events = append(in.Events, e)
	}
}

func TestLynxR3ProbeCountsPodsNotContainers(t *testing.T) {
	in := healthy()
	in.Pods = in.Pods[:2]
	for i := range in.Pods {
		in.Pods[i].Ready = condFalse
		in.Pods[i].Containers = []Container{{Name: "a", Readiness: true}, {Name: "b", Readiness: true}}
	}
	readinessOn(&in, &in.Pods[0], "a", "b")
	l := link(t, analyze(t, in), LinkProbes)
	if l.Affected != N(1) || l.Observed != N(2) || l.Text != "Readiness falhou segundo evento em 1 pods; prontidão atual 0/2 Ready." || len(l.Evidence) != 2 {
		t.Fatalf("%+v", l)
	}
	readinessOn(&in, &in.Pods[1], "a")
	l = link(t, analyze(t, in), LinkProbes)
	if l.Affected != N(2) || len(l.Evidence) != 3 {
		t.Fatalf("%+v", l)
	}
	for _, msg := range []string{"Liveness probe failed: x", "Startup probe failed: x", "probe failed"} {
		in := healthy()
		in.Pods = in.Pods[:1]
		in.Pods[0].Containers = []Container{{Name: "a", Liveness: true, Startup: true, RestartsAtStart: N(0)}, {Name: "b", Liveness: true, Startup: true, RestartsAtStart: N(0)}}
		for _, name := range []string{"a", "b"} {
			e := warning("ev-"+name, in.Pods[0].UID, "Unhealthy", msg, at(9, 0))
			e.FieldPath = "spec.containers{" + name + "}"
			in.Events = append(in.Events, e)
		}
		if l := link(t, analyze(t, in), LinkProbes); l.Affected != N(1) || len(l.Evidence) != 2 {
			t.Fatalf("%q: %+v", msg, l)
		}
	}
}

func TestDuplicatedPodCountsOnce(t *testing.T) {
	in := healthy()
	in.Pods = in.Pods[:1]
	p := &in.Pods[0]
	p.Ready = condFalse
	p.Containers = []Container{{Name: "a", WaitingReason: "CrashLoopBackOff"}}
	dup := *p
	dup.ResourceVersion = "outra"
	in.Pods = append(in.Pods, dup)
	r := analyze(t, in)
	if l := link(t, r, LinkPods); l.Affected != N(1) || l.Observed != N(1) || !strings.HasPrefix(l.Text, "Pods: 1/1 com CrashLoopBackOff") {
		t.Fatalf("%+v", l)
	}
	in.Pods[0].Containers, in.Pods[1].Containers = nil, nil
	if l := link(t, analyze(t, in), LinkPods); l.Affected != N(1) || l.Text != "Pods: 1/1 não Ready." {
		t.Fatalf("%+v", l)
	}
	in.Pods[0].Scheduled, in.Pods[1].Scheduled = condFalse, condFalse
	in.Pods[0].Phase, in.Pods[1].Phase = podPending, podPending
	if l := link(t, analyze(t, in), LinkScheduling); l.Affected != N(1) || l.Observed != N(1) || !strings.Contains(l.Text, "1/1 pods") {
		t.Fatalf("%+v", l)
	}
}

func TestLynxR3MultipleHPAsKeepConditions(t *testing.T) {
	in := healthy()
	in.HPAs = []HPA{
		{Name: "one", UID: "h-one", TargetKind: "Deployment", TargetName: "api", Min: N(1), Max: N(5), Current: N(3), Generation: 1, ObservedGeneration: 1, Conditions: []Condition{{Type: "ScalingActive", Status: condFalse, Reason: "FailedGetResourceMetric", Message: "metrics API unavailable", At: at(9, 0)}}},
		{Name: "two", UID: "h-two", TargetKind: "Deployment", TargetName: "api", Min: N(1), Max: N(5), Current: N(3), Generation: 2, ObservedGeneration: 1, Conditions: []Condition{{Type: "AbleToScale", Status: condFalse, Reason: "FailedGetScale"}}},
	}
	r := analyze(t, in)
	l := link(t, r, LinkHPA)
	if l.Text != "HPA: 2 HPAs referenciam o alvo por nome." || !hasEvidence(l, "ScalingActive=False FailedGetResourceMetric: metrics API unavailable") || !hasEvidence(l, "AbleToScale=False FailedGetScale") {
		t.Fatalf("%+v", l)
	}
	stale := false
	for _, e := range l.Evidence {
		stale = stale || e.UID == "h-two" && strings.Contains(e.Source, "geração atual ainda não observada")
	}
	if !stale {
		t.Fatalf("condição de geração antiga sem ressalva: %+v", l.Evidence)
	}
	slices.Reverse(in.HPAs)
	if !reflect.DeepEqual(r, analyze(t, in)) {
		t.Fatal("ordem dos HPAs mudou o relatório")
	}
	one := healthy()
	one.HPAs = in.HPAs[:1]
	if l := link(t, analyze(t, one), LinkHPA); l.Rule != rule("hpa-geracao") || !hasEvidence(l, "FailedGetScale") {
		t.Fatalf("HPA com geração antiga perdeu a condição: %+v", l)
	}
}

func TestLynxR3NegativeActiveIsNotExecution(t *testing.T) {
	for _, active := range []Count{N(-1), N(0), {}} {
		in := healthy()
		jobTarget(&in)
		in.Controller.Conditions, in.Controller.Active, in.Pods, in.Network = nil, active, nil, nil
		r := analyze(t, in)
		if l := link(t, r, LinkRollout); l.State != StateUnknown || strings.Contains(r.Verdict, "Pronto") {
			t.Fatalf("Active %v: %q %+v", active, r.Verdict, l)
		}
	}
}

func TestNegativeCountersAreUnknown(t *testing.T) {
	in := healthy()
	in.Controller.Desired, in.Controller.Available, in.Controller.Updated = N(-2), N(-2), N(-2)
	if l := link(t, analyze(t, in), LinkRollout); l.State == StateReady || strings.Contains(l.Text, "-2") {
		t.Fatalf("deployment: %+v", l)
	}
	in = healthy()
	statefulSet(&in)
	in.Controller.Ready, in.Controller.Desired, in.Controller.Updated = N(-1), N(-1), N(-1)
	if l := link(t, analyze(t, in), LinkRollout); l.State == StateReady {
		t.Fatalf("statefulset: %+v", l)
	}
	in = healthy()
	in.Controller.Generation, in.Controller.ObservedGeneration = -1, -1
	if l := link(t, analyze(t, in), LinkRollout); l.State != StateUnknown {
		t.Fatalf("geração negativa: %+v", l)
	}
	in = healthy()
	in.HPAs = []HPA{{Name: "api", UID: "h", TargetKind: "Deployment", TargetName: "api", Min: N(1), Max: N(-5), Current: N(-3), Desired: N(3)}}
	if l := link(t, analyze(t, in), LinkHPA); l.State == StateReady || l.State == StateAttention {
		t.Fatalf("hpa: %+v", l)
	}
	in = healthy()
	in.HPAs = []HPA{{Name: "api", UID: "h", TargetKind: "Deployment", TargetName: "api", Min: N(1), Max: N(5), Current: N(3), Desired: N(3), Generation: 1, ObservedGeneration: -1}}
	if l := link(t, analyze(t, in), LinkHPA); l.State != StateUnknown {
		t.Fatalf("hpa geração: %+v", l)
	}
	in = healthy()
	in.PDBs = []PDB{{Name: "api", UID: "p", Selector: &Selector{}, DisruptionsAllowed: N(-1)}}
	if l := link(t, analyze(t, in), LinkPDB); l.State != StateUnknown {
		t.Fatalf("pdb: %+v", l)
	}
	in.PDBs[0].DisruptionsAllowed, in.PDBs[0].Generation, in.PDBs[0].ObservedGeneration = N(1), -1, 0
	if l := link(t, analyze(t, in), LinkPDB); l.State != StateUnknown {
		t.Fatalf("pdb geração: %+v", l)
	}
	in = healthy()
	in.Controller.Revision = "6"
	in.ReplicaSets = append(in.ReplicaSets, ReplicaSet{Namespace: "apps", Name: "api-6", UID: "rs-6", OwnerUID: "dep-1", Revision: "6", Replicas: N(-2), Ready: N(0)})
	if l := link(t, analyze(t, in), LinkRollout); hasEvidence(l, "-2") {
		t.Fatalf("replicaset: %+v", l)
	}
	in = healthy()
	in.Pods = in.Pods[:1]
	in.Pods[0].Containers = []Container{{Name: "api", Liveness: true, Restarts: -4, RestartsAtStart: N(0)}}
	in.Events = []Event{warning("ev-l", in.Pods[0].UID, "Unhealthy", "Liveness probe failed: x", at(9, 0))}
	in.Events[0].Count = -3
	r := analyze(t, in)
	if l := link(t, r, LinkProbes); !strings.Contains(l.Text, "reinícios na janela não observados") || !hasEvidence(l, "count não lido") {
		t.Fatalf("reinícios e count negativos: %+v", l)
	}
	for _, e := range r.Timeline {
		if e.Count < 0 {
			t.Fatalf("timeline com count negativo: %+v", e)
		}
	}
}

func TestNoEarlyReturnDropsEvidence(t *testing.T) {
	t.Run("geracao antiga mantem falha do controlador", func(t *testing.T) {
		in := healthy()
		in.Controller.Generation, in.Controller.ObservedGeneration = 3, 2
		in.Controller.Conditions = []Condition{{Type: "Progressing", Status: condFalse, Reason: "ProgressDeadlineExceeded", Message: "prazo"}}
		l := link(t, analyze(t, in), LinkRollout)
		if l.State != StateUnknown || !hasEvidence(l, "Progressing=False ProgressDeadlineExceeded: prazo; geração atual ainda não observada") {
			t.Fatalf("%+v", l)
		}
		in = healthy()
		jobTarget(&in)
		in.Controller.Generation, in.Controller.ObservedGeneration = 3, 2
		in.Controller.Conditions = []Condition{{Type: "Failed", Status: condTrue, Reason: "BackoffLimitExceeded"}}
		if l := link(t, analyze(t, in), LinkRollout); !hasEvidence(l, "Failed=True BackoffLimitExceeded") {
			t.Fatalf("%+v", l)
		}
	})
	t.Run("todas as Failed do Job e dos Jobs do CronJob", func(t *testing.T) {
		cs := []Condition{{Type: "Failed", Status: condTrue, Reason: "BackoffLimitExceeded", At: at(9, 0)}, {Type: "Failed", Status: condTrue, Reason: "DeadlineExceeded", At: at(9, 0)}}
		in := healthy()
		jobTarget(&in)
		in.Controller.Conditions = cs
		l := link(t, analyze(t, in), LinkRollout)
		if !hasEvidence(l, "BackoffLimitExceeded") || !hasEvidence(l, "DeadlineExceeded") {
			t.Fatalf("job: %+v", l.Evidence)
		}
		in = healthy()
		cronTarget(&in)
		in.Jobs = []Controller{
			{Kind: KindJob, Namespace: "apps", Name: "old", UID: "j-old", OwnerUID: in.Target.UID, Conditions: cs},
			{Kind: KindJob, Namespace: "apps", Name: "new", UID: "j-new", OwnerUID: in.Target.UID, Conditions: []Condition{{Type: "Complete", Status: condTrue, At: at(10, 0)}, {Type: "Failed", Status: condTrue, Reason: "A", At: at(10, 0)}, {Type: "Failed", Status: condTrue, Reason: "B", At: at(10, 0)}}},
		}
		l = link(t, analyze(t, in), LinkRollout)
		for _, want := range []string{"anterior à execução mais recente: Failed=True BackoffLimitExceeded", "anterior à execução mais recente: Failed=True DeadlineExceeded", "Failed=True A", "Failed=True B"} {
			if !hasEvidence(l, want) {
				t.Fatalf("cronjob %q: %+v", want, l.Evidence)
			}
		}
	})
	t.Run("pods nao Ready ficam com motivo escolhido", func(t *testing.T) {
		in := healthy()
		in.Pods[0].Containers = []Container{{Name: "api", WaitingReason: "CrashLoopBackOff"}}
		in.Pods[1].Ready = condFalse
		l := link(t, analyze(t, in), LinkPods)
		seen := false
		for _, e := range l.Evidence {
			seen = seen || e.UID == in.Pods[1].UID && strings.Contains(e.Text, "Ready=False")
		}
		if !strings.Contains(l.Text, "CrashLoopBackOff") || !seen {
			t.Fatalf("%+v", l)
		}
	})
	t.Run("pod pendente sem evento continua citado", func(t *testing.T) {
		in := healthy()
		in.Pods[0].Scheduled, in.Pods[0].Phase = condFalse, podPending
		in.Pods[1].Scheduled, in.Pods[1].Phase = condFalse, podPending
		in.Events = []Event{warning("ev-s", in.Pods[1].UID, "FailedScheduling", "0/3 nodes: taint", at(9, 0))}
		l := link(t, analyze(t, in), LinkScheduling)
		got := map[string]bool{}
		for _, e := range l.Evidence {
			got[e.UID] = true
		}
		if !got[in.Pods[0].UID] || !got[in.Pods[1].UID] || !got["ev-s"] {
			t.Fatalf("%+v", l.Evidence)
		}
	})
}

func TestJobRuleRequiresPositiveActiveEvenWithoutNormalization(t *testing.T) {
	for _, active := range []Count{N(-1), N(0), {}} {
		var l Link
		job(&Controller{Kind: KindJob, Active: active}, &l)
		if l.State != StateUnknown {
			t.Fatalf("Active %v: %+v", active, l)
		}
	}
}

func TestDuplicatedHPACountsOnce(t *testing.T) {
	in := healthy()
	h := HPA{Name: "api", UID: "h", TargetKind: "Deployment", TargetName: "api", Min: N(1), Max: N(5), Current: N(3), Desired: N(3)}
	in.HPAs = []HPA{h, h}
	if l := link(t, analyze(t, in), LinkHPA); l.Rule == rule("hpa-multiplo") || l.State != StateReady {
		t.Fatalf("%+v", l)
	}
}
