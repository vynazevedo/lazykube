package topology

import (
	"math/rand/v2"
	"reflect"
	"strings"
	"testing"

	"github.com/vynazevedo/lazykube/internal/appdiag"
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
		if !reflect.DeepEqual(withoutHeld(got), withoutHeld(want)) {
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
