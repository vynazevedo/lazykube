package appdiag

import "fmt"

type held struct {
	source   string
	coverage Coverage
	facts    int
	links    []LinkID
}

func Current(c Coverage) bool {
	return c == CoverageComplete || c == CoveragePartial || c == CoverageCollecting
}

func known(c Coverage) Coverage {
	if _, ok := coverageRank[c]; ok {
		return c
	}
	return CoverageUnknown
}

func quarantine(in Input) (Input, []held) {
	for _, s := range []*Source{&in.ControllerSource, &in.ReplicaSetSource, &in.JobSource, &in.PodSource, &in.EventSource, &in.HPASource, &in.PDBSource, &in.QuotaSource, &in.LimitSource, &in.NetworkSource} {
		s.Coverage = known(s.Coverage)
	}
	var out []held
	hold := func(s Source, label string, n int, clear func(), links ...LinkID) {
		if Current(s.Coverage) {
			return
		}
		clear()
		if n > 0 {
			out = append(out, held{source: label, coverage: s.Coverage, facts: n, links: links})
		}
	}
	controllers := 0
	if in.Controller != nil {
		controllers++
	}
	if in.Previous != nil {
		controllers++
	}
	routes := 0
	if in.Network != nil {
		routes = max(1, len(in.Network.Routes))
	}
	hold(in.ControllerSource, "controlador", controllers, func() { in.Controller, in.Previous = nil, nil }, LinkRollout)
	hold(in.ReplicaSetSource, "replicasets", len(in.ReplicaSets), func() { in.ReplicaSets = nil }, LinkRollout, LinkPods)
	hold(in.JobSource, "jobs", len(in.Jobs), func() { in.Jobs = nil }, LinkRollout, LinkPods)
	hold(in.PodSource, "pods", len(in.Pods), func() { in.Pods = nil }, LinkPods, LinkScheduling, LinkProbes, LinkPDB)
	hold(in.EventSource, "eventos", len(in.Events), func() { in.Events = nil }, LinkAdmission, LinkScheduling, LinkProbes)
	hold(in.HPASource, "hpa", len(in.HPAs), func() { in.HPAs = nil }, LinkHPA)
	hold(in.PDBSource, "pdb", len(in.PDBs), func() { in.PDBs = nil }, LinkPDB)
	hold(in.QuotaSource, "quota", len(in.Quotas), func() { in.Quotas = nil }, LinkAdmission)
	hold(in.LimitSource, "limitrange", len(in.Limits), func() { in.Limits = nil }, LinkAdmission)
	hold(in.NetworkSource, "rede", routes, func() { in.Network = nil }, LinkNetwork)
	return in, out
}

func droppedSources(hs []held) map[string]bool {
	out := make(map[string]bool, len(hs))
	for _, h := range hs {
		out[h.source] = true
	}
	return out
}

func ownersCoverage(in Input) Coverage {
	switch in.Target.Kind {
	case KindDeployment:
		return in.ReplicaSetSource.Coverage
	case KindCronJob:
		return in.JobSource.Coverage
	}
	return CoverageComplete
}

func markHeld(r *Report, hs []held) {
	for _, h := range hs {
		e := Evidence{Kind: "Fonte", Source: h.source, Rule: rule("fonte-nao-autoritativa"), Text: fmt.Sprintf("%d fatos retidos de %s ignorados: cobertura %s, não autoritativa.", h.facts, h.source, h.coverage)}
		for _, id := range h.links {
			for _, ls := range [][]Link{r.Path, r.Conditions} {
				for i := range ls {
					if ls[i].ID == id && ls[i].State != StateNotApplicable {
						ls[i].Evidence = append([]Evidence{e}, ls[i].Evidence...)
					}
				}
			}
		}
	}
}
