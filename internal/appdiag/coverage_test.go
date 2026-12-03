package appdiag

import (
	"fmt"
	"math/rand/v2"
	"strings"
	"testing"

	"github.com/vynazevedo/lazykube/internal/netpath"
)

func TestDeniedNotServedPartialAndEmptyStayDistinct(t *testing.T) {
	cases := []struct {
		cov   Coverage
		state State
		text  string
	}{
		{CoverageDenied, StateUnknown, "HPA: indeterminado, cobertura negada."},
		{CoverageNotServed, StateUnknown, "HPA: indeterminado, cobertura não servida."},
		{CoveragePartial, StateUnknown, "HPA: indeterminado, cobertura parcial."},
		{CoverageCollecting, StateUnknown, "HPA: indeterminado, cobertura coletando."},
		{CoverageStale, StateUnknown, "HPA: indeterminado, cobertura desatualizada."},
		{CoverageUnknown, StateUnknown, "HPA: indeterminado, cobertura desconhecida."},
		{CoverageDisabled, StateUnknown, "HPA: indeterminado, cobertura desligada."},
		{CoverageComplete, StateNotApplicable, "HPA: nenhum aplicável observado."},
	}
	seen := map[string]bool{}
	for _, tc := range cases {
		in := healthy()
		in.HPASource = Source{Coverage: tc.cov}
		r := analyze(t, in)
		l := link(t, r, LinkHPA)
		if l.State != tc.state || l.Text != tc.text || seen[l.Text] {
			t.Fatalf("%s: %s %q", tc.cov, l.State, l.Text)
		}
		seen[l.Text] = true
		if tc.cov != CoverageComplete && (r.Verdict != "Indeterminado: fonte HPA não foi avaliada." || !r.Partial) {
			t.Fatalf("%s: HPA sem leitura não pode virar pronto: %q", tc.cov, r.Verdict)
		}
	}
}

func TestEmptyPodListsAreNotHealthy(t *testing.T) {
	cases := []struct {
		name  string
		cov   Coverage
		state State
		text  string
	}{
		{"lista completa e vazia", CoverageComplete, StateAttention, "Pods: 0/3 observados."},
		{"lista negada", CoverageDenied, StateUnknown, "Pods: indeterminado, cobertura negada."},
		{"lista nao servida", CoverageNotServed, StateUnknown, "Pods: indeterminado, cobertura não servida."},
		{"lista coletando", CoverageCollecting, StateUnknown, "Pods: indeterminado, cobertura coletando."},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			in := healthy()
			in.Pods, in.PodSource = nil, Source{Coverage: tc.cov}
			l := link(t, analyze(t, in), LinkPods)
			if l.State != tc.state || l.Text != tc.text {
				t.Fatalf("%s %q", l.State, l.Text)
			}
		})
	}
}

func TestNothingReadIsNeverReady(t *testing.T) {
	in := Input{Target: Target{Kind: KindDeployment, Namespace: "apps", Name: "api", UID: "dep-1"}}
	r := analyze(t, in)
	if !strings.HasPrefix(r.Verdict, "Indeterminado:") || !r.Partial {
		t.Fatalf("veredito sem leitura: %q", r.Verdict)
	}
	for _, l := range append(r.Path, r.Conditions...) {
		if l.State == StateReady {
			t.Fatalf("elo %s pronto sem leitura: %q", l.ID, l.Text)
		}
	}
}

func TestPartialReadyBecomesUnknownButConfirmedProblemsStay(t *testing.T) {
	in := healthy()
	in.PodSource = Source{Coverage: CoveragePartial}
	r := analyze(t, in)
	if l := link(t, r, LinkPods); l.State != StateUnknown || l.Text != "Pods: indeterminado, cobertura parcial." {
		t.Fatalf("pods parciais: %+v", l)
	}
	podAt(&in, "api-a").Containers[0].WaitingReason = "CrashLoopBackOff"
	podAt(&in, "api-a").ObservedSince = at(3, 0)
	r = analyze(t, in)
	want := "Pods: 1/3 com CrashLoopBackOff; observado desde 12:03:00. Cobertura parcial; pode haver outros bloqueios."
	if r.First != LinkPods || r.Verdict != want {
		t.Fatalf("problema confirmado com cobertura parcial: %q", r.Verdict)
	}
}

func TestStaleNetworkDoesNotReportReadyRoutes(t *testing.T) {
	in := healthy()
	in.NetworkSource = Source{Coverage: CoverageStale}
	l := link(t, analyze(t, in), LinkNetwork)
	if l.State != StateUnknown || l.Text != "Rede: indeterminado, cobertura desatualizada." {
		t.Fatalf("%+v", l)
	}
}

func TestJobsHaveNoNetworkPath(t *testing.T) {
	in := healthy()
	jobTarget(&in)
	in.NetworkSource = Source{}
	l := link(t, analyze(t, in), LinkNetwork)
	if l.State != StateNotApplicable {
		t.Fatalf("Job sem Service deve ser não aplicável: %+v", l)
	}
}

func TestPodTargetUsesItsOwnUID(t *testing.T) {
	in := healthy()
	in.Target = Target{Kind: KindPod, Namespace: "apps", Name: "api-a", UID: "uid-api-a"}
	in.Controller = nil
	podAt(&in, "api-b").Containers[0].WaitingReason = "CrashLoopBackOff"
	r := analyze(t, in)
	if l := link(t, r, LinkPods); l.State != StateReady || l.Text != "Pods: 1/1 Ready." {
		t.Fatalf("pod alvo não pode herdar falha de outro pod: %+v", l)
	}
	if l := link(t, r, LinkRollout); l.State != StateNotApplicable {
		t.Fatalf("%+v", l)
	}
}

func TestPodsAreRelatedOnlyByOwnerUIDAndNamespace(t *testing.T) {
	in := healthy()
	stranger := readyPod("api-5-impostor")
	stranger.OwnerUID, stranger.Containers[0].WaitingReason = "rs-alheio", "CrashLoopBackOff"
	other := readyPod("api-a")
	other.Namespace, other.UID, other.Containers[0].WaitingReason = "outro", "uid-outro", "CrashLoopBackOff"
	in.Pods = append(in.Pods, stranger, other)
	l := link(t, analyze(t, in), LinkPods)
	if l.State != StateReady || l.Observed != N(3) {
		t.Fatalf("associação por prefixo ou outro namespace: %+v", l)
	}
}

func TestBudgetsTruncateAndMarkCoveragePartial(t *testing.T) {
	in := healthy()
	in.Pods = nil
	for i := range MaxPods + 100 {
		in.Pods = append(in.Pods, readyPod(fmt.Sprintf("api-%04d", i)))
	}
	for i := range MaxEvents + 100 {
		in.Events = append(in.Events, warning(fmt.Sprintf("ev-%04d", i), "uid-api-0000", "BackOff", "Back-off restarting failed container", at(0, i%60)))
	}
	var routes []netpath.Route
	for i := range MaxRoutes + 8 {
		routes = append(routes, okRoute(fmt.Sprintf("Ingress apps/api h%02d.example.com /", i)))
	}
	in.Network = &netpath.Report{Routes: routes}
	in.Controller.Desired, in.Controller.Updated, in.Controller.Ready, in.Controller.Available = N(600), N(600), N(600), N(600)
	r := analyze(t, in)
	if !r.Truncated || !r.Partial {
		t.Fatalf("truncamento sem marca: %+v", r)
	}
	if l := link(t, r, LinkPods); l.Observed != N(MaxPods) || l.Coverage != CoveragePartial || l.State != StateUnknown {
		t.Fatalf("pods: %+v", l)
	}
	if len(r.Routes) != MaxRoutes {
		t.Fatalf("rotas: %d", len(r.Routes))
	}
	if l := link(t, r, LinkNetwork); l.Coverage != CoveragePartial {
		t.Fatalf("rede: %+v", l)
	}
	total := 0
	for _, l := range append(r.Path, r.Conditions...) {
		total += len(l.Evidence)
	}
	if total > MaxEvidence {
		t.Fatalf("evidências %d acima do teto", total)
	}
}

func TestEvidenceIsCappedAcrossLinks(t *testing.T) {
	in := healthy()
	in.Pods = nil
	for i := range 90 {
		p := readyPod(fmt.Sprintf("api-%02d", i))
		p.Ready = condFalse
		in.Pods = append(in.Pods, p)
		in.Events = append(in.Events, warning(fmt.Sprintf("ev-%02d", i), p.UID, "Unhealthy", "Readiness probe failed: 503", at(4, i%60)))
	}
	r := analyze(t, in)
	total := 0
	for _, l := range append(r.Path, r.Conditions...) {
		total += len(l.Evidence)
	}
	if total != MaxEvidence || !r.Truncated {
		t.Fatalf("evidências %d, truncado %v", total, r.Truncated)
	}
	if l := link(t, r, LinkProbes); l.Affected != N(90) {
		t.Fatalf("contadores devem sobreviver ao corte de evidência: %+v", l.Affected)
	}
}

func TestReadyAlwaysRequiresCompleteCoverage(t *testing.T) {
	covs := []Coverage{CoverageComplete, CoverageComplete, CoveragePartial, CoverageCollecting, CoverageStale, CoverageNotServed, CoverageDenied, CoverageUnknown, CoverageDisabled}
	rng := rand.New(rand.NewPCG(3, 5))
	pick := func() Source { return Source{Coverage: covs[rng.IntN(len(covs))]} }
	for i := range 2000 {
		in := healthy()
		if i%2 == 1 {
			in = busy()
		}
		in.ControllerSource, in.ReplicaSetSource, in.JobSource, in.PodSource = pick(), pick(), pick(), pick()
		in.EventSource, in.HPASource, in.PDBSource, in.QuotaSource = pick(), pick(), pick(), pick()
		in.LimitSource, in.NetworkSource = pick(), pick()
		r := analyze(t, in)
		for _, l := range append(r.Path, r.Conditions...) {
			if l.State == StateReady && l.Coverage != CoverageComplete {
				t.Fatalf("combinação %d: elo %s pronto com cobertura %s", i, l.ID, l.Coverage)
			}
			if r.Verdict == "Pronto nos objetos observados; tráfego não testado." && l.State != StateNotApplicable && l.Coverage != CoverageComplete {
				t.Fatalf("combinação %d: pronto com %s em %s", i, l.ID, l.Coverage)
			}
		}
	}
}

func TestQuotaAtLimitNeedsACompleteQuotaList(t *testing.T) {
	in := healthy()
	in.Quotas = []Quota{{Name: "compute", UID: "q-1", Hard: map[string]string{"pods": "10"}, Used: map[string]string{"pods": "10"}}}
	in.QuotaSource = Source{Coverage: CoveragePartial}
	if l := link(t, analyze(t, in), LinkAdmission); l.State == StateAttention || strings.Contains(l.Text, "Quota no limite") {
		t.Fatalf("quota de lista parcial: %+v", l)
	}
}
