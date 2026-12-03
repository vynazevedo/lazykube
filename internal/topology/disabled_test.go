package topology

import (
	"strings"
	"testing"

	"github.com/vynazevedo/lazykube/internal/appdiag"
	"github.com/vynazevedo/lazykube/internal/netpath"
)

func TestAdmissionKeepsDisabledSources(t *testing.T) {
	in := healthy()
	in.Secrets, in.SecretSource = nil, appdiag.Source{Coverage: appdiag.CoverageDisabled}
	in.ConfigMaps, in.ConfigSource = nil, appdiag.Source{Coverage: appdiag.CoverageDisabled}
	in.Claims, in.ClaimSource = nil, appdiag.Source{Coverage: appdiag.CoverageDisabled}
	g := build(t, in)
	for _, k := range []Kind{KindSecret, KindConfigMap, KindPVC} {
		for _, n := range g.Nodes {
			if n.Kind == k && (n.Coverage != appdiag.CoverageDisabled || n.State != appdiag.StateUnknown) {
				t.Fatalf("%s desligado virou %v %v", k, n.Coverage, n.State)
			}
		}
	}
	for _, s := range g.Sources {
		if (s.Kind == KindSecret || s.Kind == KindConfigMap || s.Kind == KindPVC) && s.Coverage != appdiag.CoverageDisabled {
			t.Fatalf("fonte desligada rebaixada: %+v", s)
		}
	}
	for _, gap := range g.Gaps {
		if strings.Contains(gap, "fontes de") {
			t.Fatal(g.Gaps)
		}
	}
	if !g.Partial {
		t.Fatal("fonte desligada deixou o grafo completo")
	}
}

func TestUnreadNodeKeepsEveryNonCurrentReason(t *testing.T) {
	for _, c := range []struct {
		cov  appdiag.Coverage
		want appdiag.Coverage
	}{
		{appdiag.CoverageDisabled, appdiag.CoverageDisabled},
		{appdiag.CoverageStale, appdiag.CoverageStale},
		{appdiag.CoverageDenied, appdiag.CoverageDenied},
		{appdiag.CoverageNotServed, appdiag.CoverageNotServed},
		{appdiag.CoverageUnknown, appdiag.CoverageUnknown},
		{appdiag.CoveragePartial, appdiag.CoverageUnknown},
		{appdiag.CoverageCollecting, appdiag.CoverageUnknown},
	} {
		in := healthy()
		in.Secrets, in.SecretSource = nil, appdiag.Source{Coverage: c.cov}
		if n := find(t, build(t, in), KindSecret, "checkout-db"); n.Coverage != c.want || n.State != appdiag.StateUnknown {
			t.Fatalf("%v: %v %v", c.cov, n.Coverage, n.State)
		}
	}
	in := healthy()
	in.Network.Nodes = netpath.Set{State: netpath.SetUnknown}
	if n := find(t, build(t, in), KindNode, "node-1"); n.Coverage != appdiag.CoverageUnknown {
		t.Fatal(n.Coverage)
	}
}
