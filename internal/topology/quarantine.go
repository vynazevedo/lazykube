package topology

import (
	"fmt"

	"github.com/vynazevedo/lazykube/internal/appdiag"
	"github.com/vynazevedo/lazykube/internal/netpath"
)

type heldFacts struct {
	label    string
	coverage appdiag.Coverage
	facts    int
}

func ownersCoverage(in Input) appdiag.Coverage {
	if in.App.Target.Kind == appdiag.KindDeployment {
		return in.App.ReplicaSetSource.Coverage
	}
	return appdiag.CoverageComplete
}

type namedSet struct {
	label string
	set   *netpath.Set
}

func sets(g *netpath.Graph) []namedSet {
	return []namedSet{{"Services", &g.Services}, {"EndpointSlices", &g.Slices}, {"Ingresses", &g.Ingresses}, {"IngressClasses", &g.Classes}, {"NetworkPolicies", &g.Policies}, {"pods da rede", &g.Pods}, {"Nodes", &g.Nodes}}
}

func networkRows(g netpath.Graph) int {
	n := 0
	for _, s := range sets(&g) {
		n += len(s.set.Rows)
	}
	return n
}

func setCoverageOf(s netpath.Set) appdiag.Coverage {
	switch s.State {
	case netpath.SetDenied:
		return appdiag.CoverageDenied
	case netpath.SetAbsent:
		return appdiag.CoverageNotServed
	}
	return appdiag.CoverageUnknown
}

func quarantine(in Input) (Input, []heldFacts) {
	if owners := ownersCoverage(in); !appdiag.Current(owners) {
		in.App.PodSource.Coverage = appdiag.WorstCoverage(in.App.PodSource.Coverage, owners)
	}
	var out []heldFacts
	hold := func(s appdiag.Source, label string, n int, clear func()) {
		if appdiag.Current(s.Coverage) {
			return
		}
		clear()
		if n > 0 {
			out = append(out, heldFacts{label: label, coverage: s.Coverage, facts: n})
		}
	}
	controllers := 0
	if in.App.Controller != nil {
		controllers++
	}
	if in.App.Previous != nil {
		controllers++
	}
	a := &in.App
	hold(a.ControllerSource, "controlador", controllers, func() { a.Controller, a.Previous = nil, nil })
	hold(a.ReplicaSetSource, "ReplicaSets", len(a.ReplicaSets), func() { a.ReplicaSets = nil })
	hold(a.JobSource, "Jobs", len(a.Jobs), func() { a.Jobs = nil })
	hold(a.PodSource, "pods", len(a.Pods), func() { a.Pods = nil })
	hold(a.EventSource, "eventos", len(a.Events), func() { a.Events = nil })
	hold(a.HPASource, "HPAs", len(a.HPAs), func() { a.HPAs = nil })
	hold(a.PDBSource, "PDBs", len(a.PDBs), func() { a.PDBs = nil })
	hold(a.QuotaSource, "ResourceQuotas", len(a.Quotas), func() { a.Quotas = nil })
	hold(a.LimitSource, "LimitRanges", len(a.Limits), func() { a.Limits = nil })
	hold(a.NetworkSource, "rede", networkRows(in.Network), func() {
		for _, s := range sets(&in.Network) {
			s.set.Rows = nil
			if s.set.State == netpath.SetKnown {
				s.set.State = netpath.SetUnknown
			}
		}
	})
	for _, s := range sets(&in.Network) {
		if s.set.CurrentRows() {
			continue
		}
		if n := len(s.set.Rows); n > 0 {
			out = append(out, heldFacts{label: s.label, coverage: setCoverageOf(*s.set), facts: n})
		}
		s.set.Rows = nil
	}
	hold(in.SpecSource, "specs de pod", len(in.Specs), func() { in.Specs = nil })
	hold(in.ConfigSource, "ConfigMaps", len(in.ConfigMaps), func() { in.ConfigMaps = nil })
	hold(in.SecretSource, "Secrets", len(in.Secrets), func() { in.Secrets = nil })
	hold(in.ClaimSource, "PVCs", len(in.Claims), func() { in.Claims = nil })
	return in, out
}

func (h heldFacts) text() string {
	return fmt.Sprintf("%d fatos retidos de %s ignorados: cobertura %s, não autoritativa", h.facts, h.label, h.coverage)
}
