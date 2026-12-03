package topology

import (
	"fmt"
	"github.com/vynazevedo/lazykube/internal/liveinput"
	"math/rand/v2"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/vynazevedo/lazykube/internal/appdiag"
	"github.com/vynazevedo/lazykube/internal/data"
	"github.com/vynazevedo/lazykube/internal/netpath"
)

var notCurrent = []appdiag.Coverage{appdiag.CoverageDisabled, appdiag.CoverageStale, appdiag.CoverageUnknown, appdiag.CoverageNotServed, appdiag.CoverageDenied}

func held(g Graph) bool {
	for _, gap := range g.Gaps {
		if strings.Contains(gap, "não autoritativa") {
			return true
		}
	}
	return false
}

func sameButHeld(t *testing.T, got, want Graph) bool {
	t.Helper()
	if held(got) {
		if !got.Partial || got.State == appdiag.StateReady || got.Reason == "" && got.State == appdiag.StateUnknown {
			t.Fatalf("descarte sem ressalva: %v %q %v", got.State, got.Reason, got.Gaps)
		}
		got.Partial, got.Reason = want.Partial, want.Reason
		if !want.Partial {
			got.State = want.State
		}
	}
	return reflect.DeepEqual(withoutHeld(got), withoutHeld(want))
}

func withoutHeld(g Graph) Graph {
	var gaps []string
	for _, gap := range g.Gaps {
		if !strings.Contains(gap, "não autoritativa") {
			gaps = append(gaps, gap)
		}
	}
	g.Gaps = gaps
	return g
}

func sourcesOf(in *Input) []*appdiag.Source {
	a := &in.App
	return []*appdiag.Source{&a.ControllerSource, &a.ReplicaSetSource, &a.JobSource, &a.PodSource, &a.EventSource, &a.HPASource, &a.PDBSource, &a.QuotaSource, &a.LimitSource, &a.NetworkSource, &in.SpecSource, &in.ConfigSource, &in.SecretSource, &in.ClaimSource}
}

func clearFacts(in *Input, k int) {
	a := &in.App
	switch k {
	case 0:
		a.Controller, a.Previous = nil, nil
	case 1:
		a.ReplicaSets = nil
	case 2:
		a.Jobs = nil
	case 3:
		a.Pods = nil
	case 4:
		a.Events = nil
	case 5:
		a.HPAs = nil
	case 6:
		a.PDBs = nil
	case 7:
		a.Quotas = nil
	case 8:
		a.Limits = nil
	case 9:
		g := &in.Network
		for _, s := range []*netpath.Set{&g.Services, &g.Slices, &g.Ingresses, &g.Classes, &g.Policies, &g.Pods, &g.Nodes} {
			s.Rows = nil
			if s.State == netpath.SetKnown {
				s.State = netpath.SetUnknown
			}
		}
	case 10:
		in.Specs = nil
	case 11:
		in.ConfigMaps = nil
	case 12:
		in.Secrets = nil
	case 13:
		in.Claims = nil
	}
}

func TestProbeCrashingPodFromStaleSourceIsNotAttention(t *testing.T) {
	for _, cov := range notCurrent {
		in := healthy()
		in.App.PodSource = appdiag.Source{Coverage: cov}
		in.App.Pods[0].Ready = "False"
		in.App.Pods[0].Containers = []appdiag.Container{{Name: "api", WaitingReason: "CrashLoopBackOff"}}
		g := build(t, in)
		for _, n := range g.Nodes {
			if n.Kind == KindPod && n.State != appdiag.StateUnknown {
				t.Fatalf("%v: pod retido virou %v %q", cov, n.State, n.Text)
			}
		}
		if !held(g) || !g.Partial {
			t.Fatalf("%v: descarte sem evidência: %v", cov, g.Gaps)
		}
	}
}

func TestProbeLostClaimFromStaleSourceIsNotBroken(t *testing.T) {
	for _, cov := range notCurrent {
		in := healthy()
		in.ClaimSource = appdiag.Source{Coverage: cov}
		in.Claims[0].Phase = "Lost"
		n := find(t, build(t, in), KindPVC, "checkout-cache")
		if n.State != appdiag.StateUnknown || n.Coverage != cov {
			t.Fatalf("%v: PVC retido virou %v %v %q", cov, n.State, n.Coverage, n.Text)
		}
	}
}

func TestProbeStaleOwnersNeverMakePodsReady(t *testing.T) {
	for _, cov := range notCurrent {
		in := healthy()
		in.App.ReplicaSetSource = appdiag.Source{Coverage: cov}
		g := build(t, in)
		for _, n := range g.Nodes {
			if n.Kind == KindPod && (n.State == appdiag.StateReady || n.Coverage == appdiag.CoverageComplete) {
				t.Fatalf("%v: pod associado por dono não autoritativo: %+v", cov, n)
			}
		}
		for _, s := range g.Sources {
			if s.Kind == KindPod && s.Empty() {
				t.Fatalf("%v: pods dados como ausentes: %+v", cov, s)
			}
		}
	}
}

func TestRetainedFactsOfSourcesWithoutCurrentReadNeverMatter(t *testing.T) {
	r := rand.New(rand.NewPCG(13, 2026))
	bases := []func() Input{healthy, func() Input { return rollout(healthy()) }}
	for i := range 1500 {
		in := pick(r, bases)()
		for range r.IntN(4) {
			pick(r, edits).apply(r, &in)
		}
		k := r.IntN(14)
		*sourcesOf(&in)[k] = appdiag.Source{Coverage: pick(r, notCurrent)}
		bare := in
		clearFacts(&bare, k)
		got, want := build(t, in), build(t, bare)
		if !sameButHeld(t, got, want) {
			t.Fatalf("caso %d, fonte %d %v: fatos retidos mudaram o grafo\n%v\n%v\n%v\n%v", i, k, sourcesOf(&in)[k].Coverage, names(got), names(want), got.Gaps, want.Gaps)
		}
	}
}

func TestDroppingFactsNeverMakesTheGraphNotApplicable(t *testing.T) {
	for k := range 14 {
		for _, cov := range notCurrent {
			in := healthy()
			bare := in
			clearFacts(&bare, k)
			hadFacts := !reflect.DeepEqual(in, bare)
			*sourcesOf(&in)[k] = appdiag.Source{Coverage: cov}
			g := build(t, in)
			if g.State == appdiag.StateNotApplicable {
				t.Fatalf("fonte %d %v: grafo não aplicável", k, cov)
			}
			if hadFacts && (!g.Partial || !held(g)) {
				t.Fatalf("fonte %d %v: descarte sem ressalva: parcial=%v %v", k, cov, g.Partial, g.Gaps)
			}
			for _, n := range g.Nodes {
				if n.State == appdiag.StateNotApplicable && !n.Group() {
					t.Fatalf("fonte %d %v: nó não aplicável %+v", k, cov, n)
				}
			}
		}
	}
}

func TestHeldGapCountsTheDroppedFacts(t *testing.T) {
	in := healthy()
	in.SecretSource = appdiag.Source{Coverage: appdiag.CoverageDisabled}
	g := build(t, in)
	want := "1 fatos retidos de Secrets ignorados: cobertura desligada, não autoritativa"
	for _, gap := range g.Gaps {
		if gap == want {
			return
		}
	}
	t.Fatalf("%q fora de %v", want, g.Gaps)
}

func TestHeldGapOnlyWithFactsAndAlwaysPartial(t *testing.T) {
	in := healthy()
	in.App.JobSource = appdiag.Source{Coverage: appdiag.CoverageDisabled}
	if g := build(t, in); held(g) {
		t.Fatalf("lacuna sem fatos: %v", g.Gaps)
	}
	in.App.Jobs = []appdiag.Controller{{Kind: appdiag.KindJob, Namespace: "loja", Name: "x", UID: "job-x"}}
	if g := build(t, in); !held(g) || !g.Partial {
		t.Fatalf("jobs retidos sem ressalva: parcial=%v %v", g.Partial, g.Gaps)
	}
}

func TestNetworkSourceWithoutCurrentReadDropsEveryRow(t *testing.T) {
	for _, cov := range notCurrent {
		in := healthy()
		in.App.NetworkSource = appdiag.Source{Coverage: cov}
		g := build(t, in)
		for _, n := range g.Nodes {
			if n.Kind == KindNode || n.Kind == KindService || n.Kind == KindIngress || n.Kind == KindEndpointSlice {
				if n.State != appdiag.StateUnknown {
					t.Fatalf("%v: %s %s veio de linha retida: %v %q", cov, n.Kind, n.Name, n.State, n.Text)
				}
			}
		}
	}
}

func TestUnreadTargetKeepsTheSourceReason(t *testing.T) {
	in := healthy()
	in.App.ControllerSource = appdiag.Source{Coverage: appdiag.CoverageDisabled}
	if n := find(t, build(t, in), KindDeployment, "checkout"); n.Coverage != appdiag.CoverageDisabled || n.State != appdiag.StateUnknown {
		t.Fatalf("controlador desligado: %v %v", n.Coverage, n.State)
	}
	pod := healthy()
	pod.App.Target = appdiag.Target{Kind: appdiag.KindPod, Namespace: "loja", Name: "checkout-a", UID: "pod-a"}
	pod.App.PodSource = appdiag.Source{Coverage: appdiag.CoverageDisabled}
	if n := find(t, build(t, pod), KindPod, "checkout-a"); n.Coverage != appdiag.CoverageDisabled || n.State != appdiag.StateUnknown {
		t.Fatalf("pod alvo desligado: %v %v", n.Coverage, n.State)
	}
}

func TestDroppedFactsAreNeverInspected(t *testing.T) {
	huge := strings.Repeat("x", MaxItemBytes+1)
	cases := map[string]func(*Input){
		"controlador anterior": func(in *Input) {
			in.App.Previous = &appdiag.Controller{Kind: appdiag.KindDeployment, Name: huge}
			in.App.ControllerSource = appdiag.Source{Coverage: appdiag.CoverageStale}
		},
		"jobs": func(in *Input) {
			in.App.Jobs = []appdiag.Controller{{Kind: appdiag.KindJob, Namespace: "loja"}}
			in.App.JobSource = appdiag.Source{Coverage: appdiag.CoverageDisabled}
		},
		"eventos": func(in *Input) {
			in.App.Events = []appdiag.Event{{UID: "e", Message: huge}}
			in.App.EventSource = appdiag.Source{Coverage: appdiag.CoverageDenied}
		},
		"quotas": func(in *Input) {
			in.App.Quotas = []appdiag.Quota{{Name: huge}}
			in.App.QuotaSource = appdiag.Source{Coverage: appdiag.CoverageNotServed}
		},
		"limits": func(in *Input) {
			in.App.Limits = []appdiag.LimitRange{{Name: huge}}
			in.App.LimitSource = appdiag.Source{Coverage: appdiag.CoverageUnknown}
		},
	}
	for name, edit := range cases {
		in := healthy()
		edit(&in)
		g := build(t, in)
		for _, gap := range g.Gaps {
			if strings.Contains(gap, "fora do contrato") || strings.Contains(gap, "acima do orçamento") {
				t.Fatalf("%s: fato descartado foi inspecionado: %v", name, g.Gaps)
			}
		}
		if !held(g) {
			t.Fatalf("%s: descarte sem lacuna: %v", name, g.Gaps)
		}
	}
}

func kinds(g Graph, k Kind) int {
	n := 0
	for _, x := range g.Nodes {
		if x.Kind == k {
			n++
		}
	}
	return n
}

func sourceOf(g Graph, k Kind) SourceCoverage {
	for _, s := range g.Sources {
		if s.Kind == k {
			return s
		}
	}
	return SourceCoverage{Kind: k, Coverage: appdiag.CoverageUnknown}
}

func networkSet(in *Input, k int) *netpath.Set {
	g := &in.Network
	return []*netpath.Set{&g.Services, &g.Slices, &g.Ingresses, &g.Classes, &g.Policies, &g.Pods, &g.Nodes}[k]
}

var staleSets = []netpath.Set{{State: netpath.SetDenied}, {State: netpath.SetAbsent}, {State: netpath.SetUnknown}, {State: netpath.SetDenied, Current: true}, {State: netpath.SetAbsent, Current: true}}

func TestProbeDeniedNodeRowIsNotBroken(t *testing.T) {
	for _, st := range staleSets {
		in := healthy()
		in.Network.Nodes.State, in.Network.Nodes.Current = st.State, st.Current
		for i := range in.Network.Nodes.Rows {
			in.Network.Nodes.Rows[i].Network.Node.Ready = data.TriFalse
		}
		g := build(t, in)
		n := find(t, g, KindNode, "node-1")
		if n.State != appdiag.StateUnknown || n.Text != "node não lido" || !held(g) || !g.Partial {
			t.Fatalf("%+v: node retido virou %v %v %q", st, n.State, n.Coverage, n.Text)
		}
	}
}

func TestProbeDeniedServiceRowNeverEntersTheGraph(t *testing.T) {
	for _, st := range staleSets {
		in := healthy()
		in.Network.Services.State, in.Network.Services.Current = st.State, st.Current
		g := build(t, in)
		if kinds(g, KindService) != 0 || !held(g) || appdiag.Current(sourceOf(g, KindService).Coverage) {
			t.Fatalf("%+v: Service retido no grafo: %v %+v", st, names(g), g.Sources)
		}
	}
}

func TestCurrentPartialSetKeepsItsRows(t *testing.T) {
	in := healthy()
	in.Network.Nodes.State, in.Network.Nodes.Current = netpath.SetUnknown, true
	in.Network.Nodes.Rows[0].Network.Node.Ready = data.TriFalse
	g := build(t, in)
	if n := find(t, g, KindNode, "node-1"); n.State != appdiag.StateBroken || held(g) {
		t.Fatalf("parcial atual perdeu a falha observada: %+v %v", n, g.Gaps)
	}
	if n := find(t, g, KindNode, "node-2"); n.State == appdiag.StateReady {
		t.Fatalf("parcial atual ficou pronto: %+v", n)
	}
}

func TestRetainedRowsOfEachNetworkSetNeverMatter(t *testing.T) {
	r := rand.New(rand.NewPCG(31, 2026))
	bases := []func() Input{healthy, func() Input { return rollout(healthy()) }}
	for i := range 1500 {
		in := pick(r, bases)()
		for range r.IntN(4) {
			pick(r, edits).apply(r, &in)
		}
		k := r.IntN(7)
		st := pick(r, staleSets)
		s := networkSet(&in, k)
		s.State, s.Current = st.State, st.Current
		bare := in
		bare.Network = in.Network
		*networkSet(&bare, k) = netpath.Set{State: st.State, Current: st.Current}
		got, want := build(t, in), build(t, bare)
		if !sameButHeld(t, got, want) {
			t.Fatalf("caso %d, conjunto %d %+v: linhas retidas mudaram o grafo\n%v\n%v\n%v\n%v", i, k, st, names(got), names(want), got.Gaps, want.Gaps)
		}
	}
}

func TestDroppedSetRowsAreNeverInspected(t *testing.T) {
	huge := strings.Repeat("x", MaxItemBytes+1)
	for k := range 7 {
		in := healthy()
		s := networkSet(&in, k)
		s.State, s.Current = netpath.SetDenied, false
		s.Rows = append(s.Rows, data.ResourceRow{Ref: ref("loja", huge, "")})
		g := build(t, in)
		for _, gap := range g.Gaps {
			if strings.Contains(gap, "fora do contrato") || strings.Contains(gap, "acima do orçamento") {
				t.Fatalf("conjunto %d: linha descartada foi inspecionada: %v", k, g.Gaps)
			}
		}
		if !held(g) {
			t.Fatalf("conjunto %d: descarte sem lacuna: %v", k, g.Gaps)
		}
	}
}

func TestHeldGapNamesTheSetAndItsReason(t *testing.T) {
	for st, want := range map[netpath.SetState]string{
		netpath.SetDenied:  "2 fatos retidos de Nodes ignorados: cobertura negada, não autoritativa",
		netpath.SetAbsent:  "2 fatos retidos de Nodes ignorados: cobertura não servida, não autoritativa",
		netpath.SetUnknown: "2 fatos retidos de Nodes ignorados: cobertura desconhecida, não autoritativa",
	} {
		in := healthy()
		in.Network.Nodes.State = st
		if g := build(t, in); !slices.Contains(g.Gaps, want) {
			t.Fatalf("%v: %q fora de %v", st, want, g.Gaps)
		}
	}
}

func TestStaleNetworkSourceLeavesOneGap(t *testing.T) {
	in := healthy()
	in.App.NetworkSource = appdiag.Source{Coverage: appdiag.CoverageStale}
	var got []string
	for _, gap := range build(t, in).Gaps {
		if strings.Contains(gap, "não autoritativa") {
			got = append(got, gap)
		}
	}
	if want := fmt.Sprintf("%d fatos retidos de rede ignorados: cobertura desatualizada, não autoritativa", networkRows(healthy().Network)); len(got) != 1 || got[0] != want {
		t.Fatalf("%v, esperado só %q", got, want)
	}
}

var nonCurrentSetStates = []netpath.SetState{netpath.SetUnknown, netpath.SetDenied, netpath.SetAbsent, netpath.SetState(99)}

func withPolicy(in *Input) {
	in.Network.Policies.Rows = append(in.Network.Policies.Rows, data.ResourceRow{Ref: ref("loja", "nega-tudo", "pol-1"), Network: &data.NetworkFacts{Policy: &data.NetworkPolicyFacts{MatchLabels: appLabel, Types: []string{"Ingress"}}}})
}

func TestLynxRetainedTerminatingRowCannotDrainACurrentPod(t *testing.T) {
	in := healthy()
	in.Network.Pods.Rows[0].Network.Pod.Terminating = true
	if n := find(t, build(t, in), KindPod, "checkout-a"); n.State != appdiag.StateDraining {
		t.Fatalf("controle: Terminating atual não drena: %+v", n)
	}
	for _, st := range nonCurrentSetStates {
		in.Network.Pods.State = st
		g := build(t, in)
		if n := find(t, g, KindPod, "checkout-a"); n.State == appdiag.StateDraining {
			t.Fatalf("%v: linha retida drenou o pod atual: %+v", st, n)
		}
		if !held(g) {
			t.Fatalf("%v: descarte sem lacuna: %v", st, g.Gaps)
		}
	}
}

func TestLynxEverySetInEveryNonCurrentStateIsNonAuthoritative(t *testing.T) {
	for k := range 7 {
		for _, st := range nonCurrentSetStates {
			for _, current := range []bool{false, true} {
				in := healthy()
				withPolicy(&in)
				s := networkSet(&in, k)
				if st == netpath.SetUnknown && current {
					continue
				}
				s.State, s.Current = st, current
				bare := in
				*networkSet(&bare, k) = netpath.Set{State: st, Current: current}
				got, want := build(t, in), build(t, bare)
				if !held(got) || !sameButHeld(t, got, want) {
					t.Fatalf("conjunto %d estado %v atual=%v: linhas retidas mudaram o grafo\n%v\n%v\n%v", k, st, current, names(got), names(want), got.Gaps)
				}
			}
		}
	}
}

func TestLynxOversizedRowOfAnyNonCurrentSetIsNeverInspected(t *testing.T) {
	huge := strings.Repeat("x", MaxItemBytes+1)
	for k := range 7 {
		for _, st := range nonCurrentSetStates {
			in := healthy()
			s := networkSet(&in, k)
			s.State = st
			ns := "loja"
			if s == &in.Network.Classes || s == &in.Network.Nodes {
				ns = ""
			}
			s.Rows = []data.ResourceRow{{Ref: data.ResourceMetadataRef{Namespace: ns, Name: huge}}}
			g := build(t, in)
			for _, gap := range g.Gaps {
				if strings.Contains(gap, "estados de lista") {
					continue
				}
				if strings.Contains(gap, "fora do contrato") || strings.Contains(gap, "orçamento") {
					t.Fatalf("conjunto %d estado %v: linha descartada foi inspecionada: %s", k, st, gap)
				}
			}
			if !held(g) {
				t.Fatalf("conjunto %d estado %v: descarte sem lacuna: %v", k, st, g.Gaps)
			}
		}
	}
}

func TestVigiaExpiredTruncatedListOnlyServiceNeverEntersTheGraph(t *testing.T) {
	at := time.Now()
	for name, c := range map[string]struct {
		listed time.Time
		kept   bool
	}{"vencida": {at.Add(-2 * time.Minute), false}, "recente": {at.Add(-time.Second), true}} {
		in := healthy()
		o := liveinput.Observation{Subscribed: true, Generation: 7, Coverage: data.Coverage{State: data.CoverageListOnly}, ListedAt: c.listed, Truncated: true}
		in.Network.Services = liveinput.Classify(o, 7, at).NetworkSet(in.Network.Services.Rows)
		g := build(t, in)
		if got := kinds(g, KindService) > 0; got != c.kept {
			t.Fatalf("%s: Service no grafo=%v %v", name, got, names(g))
		}
		if appdiag.Current(sourceOf(g, KindService).Coverage) && !c.kept {
			t.Fatalf("%s: fonte de leitura vencida atual: %+v", name, g.Sources)
		}
	}
}

func TestPartialGraphIsNeverReady(t *testing.T) {
	in := healthy()
	in.Network.Services = netpath.Set{State: netpath.SetDenied}
	g := build(t, in)
	want := "elo de rede indeterminado: Service com cobertura negada"
	if g.State != appdiag.StateUnknown || g.Reason != want || !slices.Contains(g.Gaps, want) || !g.Partial {
		t.Fatalf("Services negados sem linhas: %v %q %v", g.State, g.Reason, g.Gaps)
	}
	for _, n := range g.Nodes {
		if slices.Contains(n.Links, appdiag.LinkNetwork) {
			t.Fatalf("elo de rede num nó: %+v", n)
		}
	}
	if g := build(t, healthy()); g.State != appdiag.StateReady || g.Reason != "" || g.Partial || slices.ContainsFunc(g.Gaps, func(s string) bool { return strings.HasPrefix(s, "elo de rede") }) {
		t.Fatalf("controle: %v %q %v", g.State, g.Reason, g.Gaps)
	}
	in = healthy()
	in.Network.Services.Rows = append(in.Network.Services.Rows, data.ResourceRow{Ref: ref("loja", "sem-fatos", "svc-9")})
	if g := build(t, in); g.State != appdiag.StateUnknown || g.Reason == "" || !g.Partial {
		t.Fatalf("parcial só por lacuna: %v %q %v", g.State, g.Reason, g.Gaps)
	}
	in = healthy()
	in.App.HPASource = appdiag.Source{Coverage: appdiag.CoveragePartial}
	if g := build(t, in); g.State != appdiag.StateUnknown || g.Reason != "HorizontalPodAutoscaler com cobertura parcial" {
		t.Fatalf("parcial sem rede: %v %q", g.State, g.Reason)
	}
	in = healthy()
	in.App.Pods[0].Ready = "False"
	in.App.Pods[0].Containers = []appdiag.Container{{Name: "api", WaitingReason: "CrashLoopBackOff"}}
	in.App.HPASource = appdiag.Source{Coverage: appdiag.CoveragePartial}
	if g := build(t, in); g.State != appdiag.StateBroken || g.Reason != "" {
		t.Fatalf("falha observada perdeu para o parcial: %v %q", g.State, g.Reason)
	}
}

func TestNetworkLinkOnANodeAddsNoGap(t *testing.T) {
	in := healthy()
	in.App.NetworkSource = appdiag.Source{Coverage: appdiag.CoveragePartial}
	g := build(t, in)
	if slices.ContainsFunc(g.Gaps, func(s string) bool { return strings.HasPrefix(s, "elo de rede") }) {
		t.Fatalf("elo visível num nó também virou lacuna: %v", g.Gaps)
	}
	if g.State == appdiag.StateReady {
		t.Fatal("parcial pronto")
	}
}

func TestReasonFallsBackToTheFirstGap(t *testing.T) {
	in := healthy()
	in.App.Previous = &appdiag.Controller{Kind: appdiag.KindDeployment, Namespace: "loja"}
	g := build(t, in)
	for _, s := range g.Sources {
		if s.Coverage != appdiag.CoverageComplete {
			t.Fatalf("fonte degradada no caso de lacuna pura: %+v", s)
		}
	}
	if g.State != appdiag.StateUnknown || len(g.Gaps) == 0 || g.Reason != g.Gaps[0] {
		t.Fatalf("%v %q %v", g.State, g.Reason, g.Gaps)
	}
}

func TestReadyNetworkHiddenByGroupingAddsNoGap(t *testing.T) {
	for _, limit := range []int{1, 2, 4, 8} {
		in := healthy()
		in.MaxNodes = limit
		g := build(t, in)
		if slices.ContainsFunc(g.Gaps, func(s string) bool { return strings.HasPrefix(s, "elo de rede") }) {
			t.Fatalf("limite %d: elo de rede pronto virou lacuna: %v", limit, g.Gaps)
		}
	}
}
