package appdiag

import (
	"strings"
	"testing"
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
			verdict: "Indeterminado: fonte PDB com cobertura desatualizada.",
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
