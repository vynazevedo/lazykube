package appdiag

import "testing"

func TestEveryCoverageHasItsOwnRank(t *testing.T) {
	seen := map[int]Coverage{}
	for c := CoverageUnknown; c <= CoverageDisabled; c++ {
		r, ok := coverageRank[c]
		if !ok {
			t.Fatalf("%s sem posição na ordem de pior cobertura", c)
		}
		if other, dup := seen[r]; dup {
			t.Fatalf("%s e %s com a mesma posição", c, other)
		}
		seen[r] = c
	}
	if len(coverageRank) != int(CoverageDisabled)+1 {
		t.Fatalf("ordem com %d entradas", len(coverageRank))
	}
}

func TestDisabledSitsBetweenStaleAndUnknown(t *testing.T) {
	for _, c := range []struct{ a, b, want Coverage }{
		{CoverageComplete, CoverageDisabled, CoverageDisabled},
		{CoveragePartial, CoverageDisabled, CoverageDisabled},
		{CoverageCollecting, CoverageDisabled, CoverageDisabled},
		{CoverageStale, CoverageDisabled, CoverageDisabled},
		{CoverageDisabled, CoverageUnknown, CoverageUnknown},
		{CoverageDisabled, CoverageNotServed, CoverageNotServed},
		{CoverageDisabled, CoverageDenied, CoverageDenied},
	} {
		if got := worst(c.a, c.b); got != c.want {
			t.Fatalf("pior de %s e %s: %s", c.a, c.b, got)
		}
		if got := worst(c.b, c.a); got != c.want {
			t.Fatalf("pior de %s e %s: %s", c.b, c.a, got)
		}
	}
	if CoverageDisabled.String() != "desligada" {
		t.Fatal(CoverageDisabled.String())
	}
}

func TestDisabledSourceNeverProvesAbsenceOrHealth(t *testing.T) {
	in := healthy()
	in.PodSource, in.Pods = Source{Coverage: CoverageDisabled}, nil
	r := analyze(t, in)
	if !r.Partial {
		t.Fatal("pods desligados deixaram o diagnóstico completo")
	}
	for _, l := range append(r.Path, r.Conditions...) {
		if l.State == StateReady && l.Coverage != CoverageComplete || l.State == StateBroken && l.ID == LinkPods {
			t.Fatalf("elo %s %s com cobertura %s", l.ID, l.State, l.Coverage)
		}
	}
}
