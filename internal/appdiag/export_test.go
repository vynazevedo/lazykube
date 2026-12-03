package appdiag

import (
	"testing"

	"github.com/vynazevedo/lazykube/internal/netpath"
)

func TestExportedHelpersDelegate(t *testing.T) {
	if got := Sanitize("a\x1b[31mb\nc"); got != safe("a\x1b[31mb\nc") {
		t.Fatalf("%q", got)
	}
	for _, s := range []netpath.Status{netpath.StatusOK, netpath.StatusUnknown, netpath.StatusAttention, netpath.StatusDraining, netpath.StatusBroken} {
		if StepState(s) != routeState(s) {
			t.Fatalf("%v", s)
		}
	}
	if WorstCoverage(CoverageComplete, CoverageDenied) != CoverageDenied || WorstCoverage() != CoverageComplete {
		t.Fatal("cobertura")
	}
	sel := &Selector{MatchLabels: map[string]string{"app": "a"}, Expressions: []Requirement{{Key: "tier", Operator: "Gt"}}}
	if ok, known := sel.Matches(map[string]string{"app": "a"}); ok || known {
		t.Fatal("operador desconhecido deve ser indeterminado")
	}
	if ok, known := (&Selector{MatchLabels: map[string]string{"app": "a"}}).Matches(map[string]string{"app": "a"}); !ok || !known {
		t.Fatal("seletor simples")
	}
}
