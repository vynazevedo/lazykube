package appdiag

import (
	"strings"
	"testing"

	"github.com/vynazevedo/lazykube/internal/netpath"
)

type causeCase struct {
	name     string
	mutate   func(in *Input)
	link     LinkID
	state    State
	text     string
	verdict  string
	evidence string
}

func runCauses(t *testing.T, cases []causeCase) {
	t.Helper()
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			in := healthy()
			tc.mutate(&in)
			r := analyze(t, in)
			l := link(t, r, tc.link)
			if l.State != tc.state || l.Text != tc.text {
				t.Fatalf("%s: estado %s %q, quero %s %q", tc.link, l.State, l.Text, tc.state, tc.text)
			}
			if tc.verdict != "" && r.Verdict != tc.verdict {
				t.Fatalf("veredito %q, quero %q", r.Verdict, tc.verdict)
			}
			if tc.evidence != "" && !hasEvidence(l, tc.evidence) {
				t.Fatalf("evidência %q ausente em %+v", tc.evidence, l.Evidence)
			}
			if l.State != StateNotApplicable && !strings.HasPrefix(l.Rule, "appdiag/") {
				t.Fatalf("regra sem versão: %q", l.Rule)
			}
		})
	}
}

func hasEvidence(l Link, text string) bool {
	for _, e := range l.Evidence {
		if strings.Contains(e.Text, text) {
			return true
		}
	}
	return false
}

func TestHealthyFixtureIsReadyOnlyInTheObservedObjects(t *testing.T) {
	r := analyze(t, healthy())
	if r.Verdict != "Pronto nos objetos observados; tráfego não testado." || r.First != "" || r.Partial || len(r.Gaps) != 0 {
		t.Fatalf("relatório saudável inesperado: %+v", r)
	}
}

func TestControllerCauses(t *testing.T) {
	runCauses(t, []causeCase{
		{
			name: "deployment sem progresso",
			mutate: func(in *Input) {
				in.Controller.Available, in.Controller.Ready = N(1), N(1)
				in.Controller.Conditions = []Condition{{Type: "Progressing", Status: condFalse, Reason: "ProgressDeadlineExceeded", Message: "ReplicaSet api-6 has timed out progressing.", At: at(8, 0)}}
			},
			link: LinkRollout, state: StateBroken,
			text:     "Rollout: prazo de progresso excedido segundo o controlador; 1/3 disponíveis.",
			verdict:  "Rollout: prazo de progresso excedido segundo o controlador; 1/3 disponíveis.",
			evidence: "ProgressDeadlineExceeded",
		},
		{
			name:   "deployment pausado e distinto de prazo",
			mutate: func(in *Input) { in.Controller.Paused = true },
			link:   LinkRollout, state: StateAttention,
			text: "Rollout pausado; 3/3 disponíveis.",
		},
		{
			name:   "geracao antiga nao e avaliada",
			mutate: func(in *Input) { in.Controller.ObservedGeneration = 7 },
			link:   LinkRollout, state: StateUnknown,
			text:    "Rollout: controlador ainda não observou a geração 8 (observada 7).",
			verdict: "Indeterminado: fonte Rollout não foi avaliada.",
		},
		{
			name: "novo replicaset sem ready",
			mutate: func(in *Input) {
				in.Controller.Revision = "6"
				in.ReplicaSets = append(in.ReplicaSets, ReplicaSet{Namespace: "apps", Name: "api-6", UID: "rs-6", OwnerUID: "dep-1", Revision: "6", Replicas: N(2), Ready: N(0)})
			},
			link: LinkRollout, state: StateAttention,
			text: "Atenção: novo ReplicaSet com 0/2 réplicas prontas; veja pods e eventos.",
		},
		{
			name: "replicaset de outro dono nao conta",
			mutate: func(in *Input) {
				in.Controller.Revision = "6"
				in.ReplicaSets = append(in.ReplicaSets, ReplicaSet{Namespace: "apps", Name: "api-6", UID: "rs-6", OwnerUID: "dep-antigo", Revision: "6", Replicas: N(2), Ready: N(0)})
			},
			link: LinkRollout, state: StateReady,
			text: "Rollout: 3/3 disponíveis na geração observada.",
		},
		{
			name: "mudanca de imagem na mesma sessao e UID",
			mutate: func(in *Input) {
				prev := *in.Controller
				prev.Images = []Image{{Container: "api", Image: "api:v1"}}
				in.Previous = &prev
			},
			link: LinkRollout, state: StateReady,
			text:     "Rollout: 3/3 disponíveis na geração observada.",
			evidence: "Mudança observada: api api:v1 -> api:v2; associação temporal, não causa confirmada.",
		},
		{
			name: "snapshot anterior de outro UID nao e baseline",
			mutate: func(in *Input) {
				prev := *in.Controller
				prev.UID, prev.Images = "dep-0", []Image{{Container: "api", Image: "api:v1"}}
				in.Previous = &prev
			},
			link: LinkRollout, state: StateReady,
			text:     "Rollout: 3/3 disponíveis na geração observada.",
			evidence: "Mudança de imagem: snapshot anterior não observado nesta sessão.",
		},
		{
			name:   "alvo recriado invalida o controlador lido",
			mutate: func(in *Input) { in.Controller.UID = "dep-2" },
			link:   LinkRollout, state: StateUnknown,
			text: "Rollout: o objeto lido tem outro UID; alvo recriado ou trocado.",
		},
		{
			name: "statefulset ondelete",
			mutate: func(in *Input) {
				statefulSet(in)
				in.Controller.Ready, in.Controller.Strategy = N(2), "OnDelete"
			},
			link: LinkRollout, state: StateAttention,
			text: "Atualização incompleta: 2/3 prontas; estratégia OnDelete.",
		},
		{
			name: "statefulset com partition e revisoes distintas",
			mutate: func(in *Input) {
				statefulSet(in)
				in.Controller.Strategy, in.Controller.Partition = "RollingUpdate", N(2)
				in.Controller.CurrentRevision, in.Controller.UpdateRevision = "api-7c", "api-9f"
			},
			link: LinkRollout, state: StateAttention,
			text: "Atualização incompleta: 3/3 prontas; estratégia RollingUpdate partition 2.",
		},
		{
			name: "statefulset ignora prazo de deployment",
			mutate: func(in *Input) {
				statefulSet(in)
				in.Controller.Strategy = "RollingUpdate"
				in.Controller.Conditions = []Condition{{Type: "Progressing", Status: condFalse, Reason: "ProgressDeadlineExceeded"}}
			},
			link: LinkRollout, state: StateReady,
			text: "Rollout: 3/3 prontas; estratégia RollingUpdate.",
		},
		{
			name: "daemonset incompleto",
			mutate: func(in *Input) {
				statefulSet(in)
				in.Target.Kind, in.Controller.Kind = KindDaemonSet, KindDaemonSet
				in.Controller.Ready, in.Controller.Strategy = N(1), "RollingUpdate"
			},
			link: LinkRollout, state: StateAttention,
			text: "Atualização incompleta: 1/3 prontas; estratégia RollingUpdate.",
		},
		{
			name: "job falhou",
			mutate: func(in *Input) {
				jobTarget(in)
				in.Controller.Conditions = []Condition{{Type: "Failed", Status: condTrue, Reason: "BackoffLimitExceeded", Message: "Job has reached the specified backoff limit", At: at(9, 0)}}
			},
			link: LinkRollout, state: StateBroken,
			text:    "Job falhou: BackoffLimitExceeded observado.",
			verdict: "Job falhou: BackoffLimitExceeded observado.",
		},
		{
			name: "job completo nao esta fora",
			mutate: func(in *Input) {
				jobTarget(in)
				in.Controller.Conditions = []Condition{{Type: "Complete", Status: condTrue, At: at(9, 0)}}
				in.Pods = nil
			},
			link: LinkRollout, state: StateReady,
			text:    "Job concluído segundo o controlador.",
			verdict: "Pronto nos objetos observados; tráfego não testado.",
		},
		{
			name: "cronjob suspenso nao e queda",
			mutate: func(in *Input) {
				cronTarget(in)
				in.Controller.Suspend = true
			},
			link: LinkRollout, state: StateAttention,
			text: "CronJob suspenso; novas execuções agendadas suspensas.",
		},
		{
			name: "cronjob com ultimo job falho por owner UID",
			mutate: func(in *Input) {
				cronTarget(in)
				in.Jobs = []Controller{
					{Kind: KindJob, Namespace: "apps", Name: "rel-1", UID: "job-1", OwnerUID: "cron-1", Conditions: []Condition{{Type: "Failed", Status: condTrue, Reason: "DeadlineExceeded", At: at(2, 0)}}},
					{Kind: KindJob, Namespace: "apps", Name: "rel-2", UID: "job-2", OwnerUID: "cron-1", Conditions: []Condition{{Type: "Failed", Status: condTrue, Reason: "BackoffLimitExceeded", At: at(9, 0)}}},
					{Kind: KindJob, Namespace: "apps", Name: "rel-3", UID: "job-3", OwnerUID: "cron-outro", Conditions: []Condition{{Type: "Complete", Status: condTrue, At: at(9, 30)}}},
				}
			},
			link: LinkRollout, state: StateBroken,
			text: "Job falhou: BackoffLimitExceeded observado.",
		},
		{
			name: "cronjob com ultimo job concluido",
			mutate: func(in *Input) {
				cronTarget(in)
				in.Jobs = []Controller{
					{Kind: KindJob, Namespace: "apps", Name: "rel-1", UID: "job-1", OwnerUID: "cron-1", Conditions: []Condition{{Type: "Failed", Status: condTrue, Reason: "DeadlineExceeded", At: at(2, 0)}}},
					{Kind: KindJob, Namespace: "apps", Name: "rel-2", UID: "job-2", OwnerUID: "cron-1", Conditions: []Condition{{Type: "Complete", Status: condTrue, At: at(9, 0)}}},
				}
				in.Controller.LastSchedule = at(8, 0)
			},
			link: LinkRollout, state: StateReady,
			text: "CronJob: última execução sem falha observada; último agendamento 12:08:00.",
		},
		{
			name: "zero replicas nao esta fora",
			mutate: func(in *Input) {
				c := in.Controller
				c.Desired, c.Updated, c.Ready, c.Available = N(0), N(0), N(0), N(0)
				in.Pods = nil
			},
			link: LinkPods, state: StateNotApplicable,
			text:    "Pods: 0 réplicas desejadas.",
			verdict: "Pronto nos objetos observados; tráfego não testado.",
		},
	})
}

func statefulSet(in *Input) {
	in.Target.Kind, in.Controller.Kind = KindStatefulSet, KindStatefulSet
	in.Controller.Revision = ""
	in.Controller.Conditions = nil
	for i := range in.Pods {
		in.Pods[i].OwnerUID = "dep-1"
	}
}

func jobTarget(in *Input) {
	in.Target = Target{Kind: KindJob, Namespace: "apps", Name: "migrate", UID: "job-1", Session: 3}
	in.Controller = &Controller{Kind: KindJob, Namespace: "apps", Name: "migrate", UID: "job-1", Generation: 1, ObservedGeneration: 1, Active: N(0), Succeeded: N(0), Failed: N(6)}
	in.Network = nil
	for i := range in.Pods {
		in.Pods[i].OwnerUID = "job-1"
	}
}

func cronTarget(in *Input) {
	in.Target = Target{Kind: KindCronJob, Namespace: "apps", Name: "rel", UID: "cron-1", Session: 3}
	in.Controller = &Controller{Kind: KindCronJob, Namespace: "apps", Name: "rel", UID: "cron-1", Generation: 2, ObservedGeneration: 2}
	in.Network = nil
	in.Pods = nil
}

func TestPodCauses(t *testing.T) {
	waiting := func(reason string, names ...string) func(*Input) {
		return func(in *Input) {
			for i, n := range names {
				p := podAt(in, n)
				p.Containers[0].WaitingReason, p.Ready = reason, condFalse
				p.ObservedSince = at(3+i, 0)
			}
		}
	}
	runCauses(t, []causeCase{
		{
			name: "crashloop", mutate: waiting("CrashLoopBackOff", "api-c", "api-a", "api-b"),
			link: LinkPods, state: StateBroken,
			text:    "Pods: 3/3 com CrashLoopBackOff; observado desde 12:03:00.",
			verdict: "Pods: 3/3 com CrashLoopBackOff; observado desde 12:03:00.",
		},
		{
			name: "imagepull", mutate: waiting("ImagePullBackOff", "api-b"),
			link: LinkPods, state: StateBroken,
			text: "Pods: 1/3 com ImagePullBackOff; observado desde 12:03:00.",
		},
		{
			name: "evicted",
			mutate: func(in *Input) {
				p := podAt(in, "api-a")
				p.Phase, p.Reason, p.Ready, p.ObservedSince = "Failed", podEvicted, condFalse, at(4, 0)
			},
			link: LinkPods, state: StateBroken,
			text: "Pods: 1/3 com Evicted; observado desde 12:04:00.",
		},
		{
			name: "motivo dominante por contagem e ordem declarada",
			mutate: func(in *Input) {
				waiting("ErrImagePull", "api-a")(in)
				waiting("CrashLoopBackOff", "api-b")(in)
			},
			link: LinkPods, state: StateBroken,
			text: "Pods: 1/3 com CrashLoopBackOff; observado desde 12:03:00.",
		},
		{
			name: "oom com horario valido",
			mutate: func(in *Input) {
				podAt(in, "api-a").Containers[0].LastTerminated = &Termination{Reason: "OOMKilled", ExitCode: 137, FinishedAt: at(3, 0)}
			},
			link: LinkPods, state: StateAttention,
			text: "Container api: OOMKilled às 12:03:00; exit code 137.",
		},
		{
			name: "exit 137 sozinho nao prova oom",
			mutate: func(in *Input) {
				podAt(in, "api-a").Containers[0].LastTerminated = &Termination{Reason: "Error", ExitCode: 137, FinishedAt: at(3, 0)}
			},
			link: LinkPods, state: StateAttention,
			text: "Encerramento 137; causa não confirmada.",
		},
		{
			name: "oom sem horario valido nao e afirmado",
			mutate: func(in *Input) {
				podAt(in, "api-a").Containers[0].LastTerminated = &Termination{Reason: "OOMKilled", ExitCode: 137}
			},
			link: LinkPods, state: StateAttention,
			text: "Encerramento 137; causa não confirmada.",
		},
		{
			name: "pending por cpu",
			mutate: func(in *Input) {
				p := podAt(in, "api-c")
				p.Scheduled, p.Ready, p.Phase = condFalse, condFalse, podPending
				in.Events = []Event{warning("ev-s", "uid-api-c", "FailedScheduling", "0/3 nodes are available: 3 Insufficient cpu. preemption: 0/3 nodes are available.", at(6, 0))}
			},
			link: LinkScheduling, state: StateBroken,
			text:    "Agendamento recusado por recursos insuficientes segundo evento.",
			verdict: "Agendamento recusado por recursos insuficientes segundo evento.",
		},
		{
			name: "taint reportado pelo scheduler",
			mutate: func(in *Input) {
				p := podAt(in, "api-c")
				p.Scheduled, p.Ready, p.Phase = condFalse, condFalse, podPending
				in.Events = []Event{warning("ev-s", "uid-api-c", "FailedScheduling", "0/3 nodes are available: 3 node(s) had untolerated taint {dedicated: gpu}.", at(6, 0))}
			},
			link: LinkScheduling, state: StateBroken,
			text: "Agendamento: 0/3 nodes are available: 3 node(s) had untolerated taint {dedicated: gpu}; elegibilidade completa não avaliada.",
		},
		{
			name: "pending sem evento nao inventa motivo",
			mutate: func(in *Input) {
				p := podAt(in, "api-c")
				p.Scheduled, p.Ready, p.Phase = condFalse, condFalse, podPending
			},
			link: LinkScheduling, state: StateAttention,
			text: "Agendamento: 1/3 pods sem agendamento; motivo não observado nos eventos lidos.",
		},
		{
			name: "evento de agendamento de pod ja agendado nao conta",
			mutate: func(in *Input) {
				in.Events = []Event{warning("ev-s", "uid-api-c", "FailedScheduling", "0/3 nodes are available: 3 Insufficient cpu.", at(6, 0))}
			},
			link: LinkScheduling, state: StateReady,
			text: "Agendamento: pronto nos dados lidos.",
		},
	})
}

func TestProbeCauses(t *testing.T) {
	readiness := func(names ...string) func(*Input) {
		return func(in *Input) {
			for i, n := range names {
				podAt(in, n).Ready = condFalse
				in.Events = append(in.Events, warning("ev-r"+n, "uid-"+n, "Unhealthy", "Readiness probe failed: HTTP probe failed with statuscode: 503", at(4, i)))
			}
		}
	}
	runCauses(t, []causeCase{
		{
			name: "readiness com evento do mesmo UID e container", mutate: readiness("api-a", "api-b"),
			link: LinkProbes, state: StateBroken,
			text:     "Readiness falhou segundo evento em 2 pods; prontidão atual 1/3 Ready.",
			evidence: "count 3, série",
		},
		{
			name: "readiness historica com pods prontos agora",
			mutate: func(in *Input) {
				readiness("api-a")(in)
				podAt(in, "api-a").Ready = condTrue
			},
			link: LinkProbes, state: StateAttention,
			text: "Readiness falhou segundo evento em 1 pods; prontidão atual 3/3 Ready.",
		},
		{
			name: "ready false sem evento nao prova probe",
			mutate: func(in *Input) {
				podAt(in, "api-a").Ready = condFalse
				podAt(in, "api-b").Ready = condFalse
			},
			link: LinkProbes, state: StateUnknown,
			text:    "Probes: 2 pods não Ready sem evento que identifique probe; probe não confirmada.",
			verdict: "Pods: 2/3 não Ready.",
		},
		{
			name: "readiness sem probe configurada nao escolhe o tipo",
			mutate: func(in *Input) {
				readiness("api-a")(in)
				podAt(in, "api-a").Containers[0].Readiness = false
			},
			link: LinkProbes, state: StateAttention,
			text: "Probes: falha reportada, probe não identificada.",
		},
		{
			name: "evento de outro container nao identifica probe",
			mutate: func(in *Input) {
				readiness("api-a")(in)
				in.Events[0].FieldPath = "spec.containers{sidecar}"
			},
			link: LinkProbes, state: StateAttention,
			text: "Probes: falha reportada, probe não identificada.",
		},
		{
			name: "evento de outro UID nao conta",
			mutate: func(in *Input) {
				in.Events = []Event{warning("ev-x", "uid-outro", "Unhealthy", "Readiness probe failed: timeout", at(4, 0))}
			},
			link: LinkProbes, state: StateReady,
			text: "Probes: nenhuma falha reportada nos eventos lidos.",
		},
		{
			name: "liveness com reinicios na janela",
			mutate: func(in *Input) {
				c := &podAt(in, "api-a").Containers[0]
				c.Restarts, c.RestartsAtStart = 5, N(2)
				in.Events = []Event{warning("ev-l", "uid-api-a", "Unhealthy", "Liveness probe failed: Get \"http://10.0.0.1:8080/healthz\": context deadline exceeded", at(4, 0))}
			},
			link: LinkProbes, state: StateAttention,
			text: "Liveness/startup: falha reportada; 3 reinícios observados na janela. Relação causal não confirmada.",
		},
		{
			name: "startup sem baseline de reinicios",
			mutate: func(in *Input) {
				c := &podAt(in, "api-a").Containers[0]
				c.Startup, c.Restarts, c.RestartsAtStart = true, 4, Count{}
				in.Events = []Event{warning("ev-l", "uid-api-a", "Unhealthy", "Startup probe failed: connection refused", at(4, 0))}
			},
			link: LinkProbes, state: StateAttention,
			text: "Liveness/startup: falha reportada; reinícios na janela não observados. Relação causal não confirmada.",
		},
	})
}

func TestAutoscalingAndBudgetCauses(t *testing.T) {
	hpa := func(mut func(h *HPA)) func(*Input) {
		return func(in *Input) {
			h := HPA{Name: "api", UID: "hpa-1", TargetKind: "Deployment", TargetName: "api", Min: N(2), Max: N(10), Current: N(3), Desired: N(3), Generation: 1, ObservedGeneration: 1}
			mut(&h)
			in.HPAs = []HPA{h}
		}
	}
	runCauses(t, []causeCase{
		{
			name: "hpa limitado pelo controlador",
			mutate: hpa(func(h *HPA) {
				h.Current, h.Desired = N(10), N(10)
				h.Conditions = []Condition{{Type: "ScalingLimited", Status: condTrue, Reason: "TooManyReplicas"}}
			}),
			link: LinkHPA, state: StateAttention,
			text:     "HPA: escala limitada a 10 réplicas (TooManyReplicas).",
			evidence: "alvo por nome Deployment/api, sem UID",
		},
		{
			name:   "hpa no maximo sem condition nao prova saturacao",
			mutate: hpa(func(h *HPA) { h.Current, h.Desired = N(10), N(10) }),
			link:   LinkHPA, state: StateAttention,
			text:    "HPA no máximo; isso não prova saturação.",
			verdict: "Pronto nos objetos observados; tráfego não testado.",
		},
		{
			name:   "hpa no minimo",
			mutate: hpa(func(h *HPA) { h.Current = N(2) }),
			link:   LinkHPA, state: StateReady,
			text: "HPA no mínimo; isso não prova saturação.",
		},
		{
			name: "hpa sem metrica",
			mutate: hpa(func(h *HPA) {
				h.Conditions = []Condition{{Type: "ScalingActive", Status: condFalse, Reason: "FailedGetResourceMetric"}}
			}),
			link: LinkHPA, state: StateAttention,
			text: "HPA sem métrica utilizável segundo o controlador: FailedGetResourceMetric.",
		},
		{
			name: "hpa incapaz de escalar sem ultima escala",
			mutate: hpa(func(h *HPA) {
				h.Conditions = []Condition{{Type: "AbleToScale", Status: condFalse, Reason: "FailedGetScale"}}
			}),
			link: LinkHPA, state: StateAttention,
			text: "HPA: FailedGetScale; última escala não informada.",
		},
		{
			name: "hpa com ultima escala informada",
			mutate: hpa(func(h *HPA) {
				h.LastScale = at(7, 30)
				h.Conditions = []Condition{{Type: "AbleToScale", Status: condFalse, Reason: "BackoffBoth"}}
			}),
			link: LinkHPA, state: StateAttention,
			text: "HPA: BackoffBoth; última escala 12:07:30.",
		},
		{
			name:   "hpa de outro alvo nao se aplica",
			mutate: hpa(func(h *HPA) { h.TargetName = "web" }),
			link:   LinkHPA, state: StateNotApplicable,
			text: "HPA: nenhum aplicável observado.",
		},
		{
			name:   "hpa com geracao nao observada",
			mutate: hpa(func(h *HPA) { h.Generation = 2 }),
			link:   LinkHPA, state: StateUnknown,
			text: "HPA: controlador ainda não observou a geração atual.",
		},
		{
			name: "pdb sem margem nao culpa rollout",
			mutate: func(in *Input) {
				in.PDBs = []PDB{{Name: "api", UID: "pdb-1", Selector: &Selector{MatchLabels: map[string]string{"app": "api"}}, DisruptionsAllowed: N(0), CurrentHealthy: N(3), DesiredHealthy: N(3), Expected: N(3), Generation: 1, ObservedGeneration: 1, UnhealthyPolicy: "IfHealthyBudget"}}
			},
			link: LinkPDB, state: StateAttention,
			text:     "PDB: budget observado sem margem; pode impedir eviction.",
			verdict:  "Pronto nos objetos observados; tráfego não testado.",
			evidence: "unhealthyPodEvictionPolicy IfHealthyBudget",
		},
		{
			name: "pdb por expressao",
			mutate: func(in *Input) {
				in.PDBs = []PDB{{Name: "api", UID: "pdb-1", Selector: &Selector{Expressions: []Requirement{{Key: "app", Operator: "In", Values: []string{"api", "web"}}}}, DisruptionsAllowed: N(1)}}
			},
			link: LinkPDB, state: StateReady,
			text: "PDB: margem de 1 disrupções observada.",
		},
		{
			name: "pdb com selector nil nao seleciona",
			mutate: func(in *Input) {
				in.PDBs = []PDB{{Name: "nil", UID: "pdb-1", DisruptionsAllowed: N(0)}}
			},
			link: LinkPDB, state: StateNotApplicable,
			text: "PDB: nenhum aplicável observado.",
		},
		{
			name: "varios pdbs deixam eviction indeterminada",
			mutate: func(in *Input) {
				sel := &Selector{MatchLabels: map[string]string{"app": "api"}}
				in.PDBs = []PDB{{Name: "a", UID: "pdb-1", Selector: sel, DisruptionsAllowed: N(1)}, {Name: "b", UID: "pdb-2", Selector: &Selector{}, DisruptionsAllowed: N(1)}}
			},
			link: LinkPDB, state: StateUnknown,
			text: "PDB: 2 PDBs selecionam os pods; avaliação de eviction indeterminada.",
		},
	})
}

func TestAdmissionCauses(t *testing.T) {
	quota := Quota{Name: "compute", UID: "q-1", Hard: map[string]string{"pods": "10", "requests.cpu": "4"}, Used: map[string]string{"pods": "7", "requests.cpu": "4"}}
	failedCreate := func(msg string) Event {
		e := warning("ev-q", "rs-5", "FailedCreate", msg, at(6, 0))
		e.InvolvedKind, e.FieldPath = "ReplicaSet", ""
		return e
	}
	runCauses(t, []causeCase{
		{
			name: "quota recusou segundo evento do replicaset do alvo",
			mutate: func(in *Input) {
				in.Quotas = []Quota{quota}
				in.Events = []Event{failedCreate(`pods "api-5-x" is forbidden: exceeded quota: compute, requested: requests.cpu=1, used: requests.cpu=4, limited: requests.cpu=4`)}
			},
			link: LinkAdmission, state: StateBroken,
			text:     "Criação recusada por quota segundo evento: compute.",
			verdict:  "Criação recusada por quota segundo evento: compute.",
			evidence: "usado/limite: pods 7/10, requests.cpu 4/4",
		},
		{
			name:   "quota usada igual hard sem recusa",
			mutate: func(in *Input) { in.Quotas = []Quota{quota} },
			link:   LinkAdmission, state: StateAttention,
			text: "Quota no limite observado: compute; nenhuma recusa confirmada.",
		},
		{
			name: "recusa de quota em replicaset alheio nao conta",
			mutate: func(in *Input) {
				e := failedCreate(`pods "x" is forbidden: exceeded quota: compute`)
				e.InvolvedUID = "rs-outro"
				in.Events = []Event{e}
			},
			link: LinkAdmission, state: StateReady,
			text: "Recursos: sem recusa confirmada nos eventos lidos.",
		},
		{
			name: "limitrange recusou segundo evento",
			mutate: func(in *Input) {
				in.Limits = []LimitRange{{Name: "limits", UID: "lr-1"}}
				in.Events = []Event{failedCreate(`pods "api-5-x" is forbidden: maximum cpu usage per Container is 500m, but limit is 1`)}
			},
			link: LinkAdmission, state: StateBroken,
			text: "Criação recusada por restrição de recursos segundo evento.",
		},
		{
			name:   "limitrange sem recusa",
			mutate: func(in *Input) { in.Limits = []LimitRange{{Name: "limits", UID: "lr-1"}} },
			link:   LinkAdmission, state: StateReady,
			text: "Recursos: sem recusa confirmada; LimitRange observado, impacto na falha não confirmado.",
		},
	})
}

func route(title string, st netpath.Status, kind netpath.StepKind, evidence string) netpath.Route {
	r := okRoute(title)
	r.Steps = append(r.Steps, netpath.Step{Kind: kind, Status: st, Evidence: evidence})
	return r
}

func TestNetworkCauses(t *testing.T) {
	routes := func(rs ...netpath.Route) func(*Input) {
		return func(in *Input) { in.Network = &netpath.Report{Routes: rs} }
	}
	runCauses(t, []causeCase{
		{
			name:   "rota unica quebrada",
			mutate: routes(route("Ingress apps/api a.example.com /", netpath.StatusBroken, netpath.StepEndpoints, "nenhum endpoint pronto")),
			link:   LinkNetwork, state: StateBroken,
			text: "Rede: primeiro elo quebrado: Endpoints, nenhum endpoint pronto. Tráfego não testado.",
		},
		{
			name:   "endpoints drenando sao distintos de sem backend",
			mutate: routes(route("Ingress apps/api a.example.com /", netpath.StatusDraining, netpath.StepEndpoints, "2 endpoints em terminating")),
			link:   LinkNetwork, state: StateDraining,
			text: "Rede: em drenagem: Endpoints, 2 endpoints em terminating; o tráfego não foi testado.",
		},
		{
			name: "uma rota quebrada entre varias nao derruba a aplicacao",
			mutate: routes(
				okRoute("Ingress apps/api b.example.com /"),
				route("Ingress apps/api a.example.com /", netpath.StatusBroken, netpath.StepService, "o Service api não existe na lista lida"),
			),
			link: LinkNetwork, state: StateAttention,
			text: "Rede: 1/2 rotas com elo quebrado; veredito por rota. Tráfego não testado.",
		},
		{
			name: "todas as rotas quebradas",
			mutate: routes(
				route("Ingress apps/api b.example.com /", netpath.StatusBroken, netpath.StepService, "x"),
				route("Ingress apps/api a.example.com /", netpath.StatusBroken, netpath.StepService, "y"),
			),
			link: LinkNetwork, state: StateBroken,
			text: "Rede: 2/2 rotas com estado quebrado; veredito por rota. Tráfego não testado.",
		},
		{
			name:   "nenhuma rota lida por completo",
			mutate: routes(),
			link:   LinkNetwork, state: StateNotApplicable,
			text: "Rede: nenhuma rota observada para o alvo.",
		},
		{
			name:   "rede nao carregada",
			mutate: func(in *Input) { in.Network, in.NetworkSource = nil, Source{} },
			link:   LinkNetwork, state: StateUnknown,
			text:    "Rede: indeterminado, painel não carregado.",
			verdict: "Indeterminado: fonte Rede não foi avaliada.",
		},
	})
}

func TestRoutesKeepTheirOwnVerdictInStableOrder(t *testing.T) {
	in := healthy()
	in.Network = &netpath.Report{Routes: []netpath.Route{
		route("Ingress apps/api z.example.com /", netpath.StatusBroken, netpath.StepService, "x"),
		okRoute("Ingress apps/api a.example.com /"),
		route("Ingress apps/api m.example.com /", netpath.StatusDraining, netpath.StepEndpoints, "1 em drenagem"),
	}}
	r := analyze(t, in)
	want := []State{StateReady, StateDraining, StateBroken}
	for i, rv := range r.Routes {
		if rv.State != want[i] {
			t.Fatalf("rota %d %q estado %s, quero %s", i, rv.Title, rv.State, want[i])
		}
	}
	if r.Routes[0].Title != "Ingress apps/api a.example.com /" {
		t.Fatalf("ordem de rotas inesperada: %+v", r.Routes)
	}
}

func TestBrokenNetworkWithEarlierGapPromisesNoRootCause(t *testing.T) {
	in := healthy()
	in.EventSource = Source{Coverage: CoverageDenied}
	in.Network = &netpath.Report{Routes: []netpath.Route{route("Ingress apps/api a.example.com /", netpath.StatusBroken, netpath.StepEndpoints, "nenhum endpoint pronto")}}
	r := analyze(t, in)
	if r.First != LinkNetwork {
		t.Fatalf("primeiro elo %s", r.First)
	}
	if len(r.Gaps) != 2 || r.Gaps[0] != LinkAdmission || r.Gaps[1] != LinkProbes {
		t.Fatalf("lacunas anteriores %v", r.Gaps)
	}
	want := "Rede: primeiro elo quebrado: Endpoints, nenhum endpoint pronto. Tráfego não testado. Cobertura parcial; pode haver outros bloqueios."
	if r.Verdict != want {
		t.Fatalf("veredito %q", r.Verdict)
	}
	for _, banned := range []string{"causa raiz", "causado por", "porque"} {
		if strings.Contains(strings.ToLower(r.Verdict), banned) {
			t.Fatalf("veredito promete causa: %q", r.Verdict)
		}
	}
}

func TestPathOrderDecidesTheFirstBrokenLink(t *testing.T) {
	in := healthy()
	in.Controller.Available = N(1)
	in.Controller.Conditions = []Condition{{Type: "Progressing", Status: condFalse, Reason: "ProgressDeadlineExceeded"}}
	for _, n := range []string{"api-a", "api-b"} {
		podAt(&in, n).Ready = condFalse
		in.Events = append(in.Events, warning("ev-"+n, "uid-"+n, "Unhealthy", "Readiness probe failed: 503", at(4, 0)))
	}
	r := analyze(t, in)
	if r.First != LinkProbes {
		t.Fatalf("primeiro elo %s, quero probes antes de rollout", r.First)
	}
	if l := link(t, r, LinkRollout); l.State != StateBroken {
		t.Fatalf("rollout relacionado deve continuar visível: %+v", l)
	}
	if l := link(t, r, LinkPods); l.State != StateAttention {
		t.Fatalf("pods: %+v", l)
	}
}
