package topology

import (
	"cmp"
	"fmt"
	"slices"
	"unicode"

	"github.com/vynazevedo/lazykube/internal/appdiag"
	"github.com/vynazevedo/lazykube/internal/data"
	"github.com/vynazevedo/lazykube/internal/netpath"
)

const (
	maxUID          = 128
	maxName         = 253
	maxNamespace    = 63
	MaxInputRows    = 20000
	maxCopies       = 8
	maxDumps        = 4096
	MaxWork         = 200000
	maxPendingNodes = 16 * MaxNodes
	maxPendingEdges = 16 * MaxEdges
	maxRefsPerKind  = 4 * maxReferences
)

func plain(s string) bool {
	for _, r := range s {
		if r == '/' || r == ':' || r == unicode.ReplacementChar || unicode.IsSpace(r) || !unicode.IsPrint(r) {
			return false
		}
	}
	return true
}

func validName(s string, limit int) bool {
	return s != "" && len(s) <= limit && plain(s)
}

func validUID(s string) bool {
	return s == "" || len(s) <= maxUID && plain(s)
}

func validObject(namespace, name, uid string) bool {
	return (namespace == "" || validName(namespace, maxNamespace)) && validName(name, maxName) && validUID(uid)
}

type budget struct {
	work  int
	dumps int
	cut   map[string]bool
}

func newBudget() *budget {
	return &budget{work: MaxWork, dumps: maxDumps, cut: map[string]bool{}}
}

func (b *budget) charge(n int, what string) bool {
	if n > b.work {
		b.work, b.cut[what] = 0, true
		return false
	}
	b.work -= n
	return true
}

func (b *budget) dump(n int, what string) bool {
	if n > b.dumps {
		b.cut[what] = true
		return false
	}
	b.dumps -= n
	return true
}

type admission struct {
	rejected map[string]int
	over     map[string]int
	budget   *budget
}

func newAdmission() *admission {
	return &admission{rejected: map[string]int{}, over: map[string]int{}, budget: newBudget()}
}

func admit[T any](a *admission, label string, items []T, namespace string, nsOf func(T) string, valid func(T) bool) ([]T, bool) {
	in := func(it T) bool { return nsOf == nil || nsOf(it) == namespace }
	n := 0
	for _, it := range items {
		if in(it) {
			n++
		}
	}
	if n > MaxInputRows {
		a.over[label] = n
		return nil, false
	}
	out := make([]T, 0, n)
	for _, it := range items {
		switch {
		case !in(it):
		case valid(it):
			out = append(out, it)
		default:
			a.rejected[label]++
		}
	}
	return out, true
}

func (a *admission) source(s *appdiag.Source, ok bool) {
	if !ok {
		s.Coverage = appdiag.WorstCoverage(s.Coverage, appdiag.CoverageUnknown)
	}
}

func (a *admission) rows(label string, s netpath.Set, namespace string, scoped bool) netpath.Set {
	nsOf := func(r data.ResourceRow) string { return r.Ref.Namespace }
	if !scoped {
		nsOf = nil
	}
	rows, ok := admit(a, label, s.Rows, namespace, nsOf, func(r data.ResourceRow) bool {
		return validObject(r.Ref.Namespace, r.Ref.Name, r.Ref.UID) && (scoped || r.Ref.Namespace == "")
	})
	if !ok {
		return netpath.Set{State: netpath.SetUnknown}
	}
	s.Rows = a.canonical(label, rows)
	if s.Rows == nil && len(rows) > 0 {
		return netpath.Set{State: netpath.SetUnknown}
	}
	return s
}

func (a *admission) canonical(label string, rows []data.ResourceRow) []data.ResourceRow {
	type key struct{ ns, name, uid, rv string }
	keyOf := func(r data.ResourceRow) key {
		return key{r.Ref.Namespace, r.Ref.Name, r.Ref.UID, r.Ref.ResourceVersion}
	}
	seen := make(map[key]int, len(rows))
	for _, r := range rows {
		seen[keyOf(r)]++
	}
	ties := 0
	for _, n := range seen {
		if n > 1 {
			ties += n
		}
	}
	if !a.budget.dump(ties, label) {
		a.over[label] = len(rows)
		return nil
	}
	dumps := make([]string, len(rows))
	idx := make([]int, len(rows))
	for i, r := range rows {
		idx[i] = i
		if seen[keyOf(r)] > 1 {
			dumps[i] = dumpKey(r)
		}
	}
	slices.SortFunc(idx, func(x, y int) int {
		a, b := rows[x].Ref, rows[y].Ref
		return cmp.Or(cmp.Compare(a.Namespace, b.Namespace), cmp.Compare(a.Name, b.Name), cmp.Compare(a.UID, b.UID), cmp.Compare(a.ResourceVersion, b.ResourceVersion), cmp.Compare(dumps[x], dumps[y]))
	})
	out := make([]data.ResourceRow, 0, len(rows))
	for k, i := range idx {
		if k > 0 && keyOf(rows[i]) == keyOf(rows[idx[k-1]]) && dumps[i] == dumps[idx[k-1]] {
			continue
		}
		out = append(out, rows[i])
	}
	return out
}

func (a *admission) network(g netpath.Graph, namespace string) netpath.Graph {
	g.Services = a.rows("Services", g.Services, namespace, true)
	g.Slices = a.rows("EndpointSlices", g.Slices, namespace, true)
	g.Ingresses = a.rows("Ingresses", g.Ingresses, namespace, true)
	g.Policies = a.rows("NetworkPolicies", g.Policies, namespace, true)
	g.Pods = a.rows("pods de rede", g.Pods, namespace, true)
	g.Classes = a.rows("IngressClasses", g.Classes, namespace, false)
	g.Nodes = a.rows("Nodes", g.Nodes, namespace, false)
	return g
}

func (a *admission) input(in Input) Input {
	ns := in.App.Target.Namespace
	in.Network = a.network(in.Network, ns)
	var ok bool
	in.App.Pods, ok = admit(a, "pods", in.App.Pods, ns, func(p appdiag.Pod) string { return p.Namespace }, func(p appdiag.Pod) bool { return validObject(p.Namespace, p.Name, p.UID) && validUID(p.OwnerUID) })
	a.source(&in.App.PodSource, ok)
	in.App.ReplicaSets, ok = admit(a, "ReplicaSets", in.App.ReplicaSets, ns, func(r appdiag.ReplicaSet) string { return r.Namespace }, func(r appdiag.ReplicaSet) bool {
		return validObject(r.Namespace, r.Name, r.UID) && validUID(r.OwnerUID)
	})
	a.source(&in.App.ReplicaSetSource, ok)
	in.App.HPAs, ok = admit(a, "HPAs", in.App.HPAs, ns, nil, func(h appdiag.HPA) bool { return validObject("", h.Name, h.UID) })
	a.source(&in.App.HPASource, ok)
	in.App.PDBs, ok = admit(a, "PDBs", in.App.PDBs, ns, nil, func(p appdiag.PDB) bool { return validObject("", p.Name, p.UID) })
	a.source(&in.App.PDBSource, ok)
	in.Specs, ok = admit(a, "specs de pod", in.Specs, ns, func(s PodSpec) string { return s.Namespace }, func(s PodSpec) bool {
		return validObject(s.Namespace, s.Name, s.UID) && (s.Node == "" || validName(s.Node, maxName))
	})
	a.source(&in.SpecSource, ok)
	objOK := func(o Object) bool { return validObject(o.Namespace, o.Name, o.UID) }
	in.ConfigMaps, ok = admit(a, "ConfigMaps", in.ConfigMaps, ns, func(o Object) string { return o.Namespace }, objOK)
	a.source(&in.ConfigSource, ok)
	in.Secrets, ok = admit(a, "Secrets", in.Secrets, ns, func(o Object) string { return o.Namespace }, objOK)
	a.source(&in.SecretSource, ok)
	in.Claims, ok = admit(a, "PVCs", in.Claims, ns, func(c Claim) string { return c.Namespace }, func(c Claim) bool { return objOK(c.Object) })
	a.source(&in.ClaimSource, ok)
	return in
}

func (a *admission) gaps(add func(string)) (partial, truncated bool) {
	for _, label := range sortedKeys(a.rejected) {
		add(fmt.Sprintf("%d %s com identidade fora do contrato ignorados", a.rejected[label], label))
		partial = true
	}
	for _, label := range sortedKeys(a.over) {
		add(fmt.Sprintf("%s: %d itens acima do orçamento de entrada; fonte tratada como desconhecida", label, a.over[label]))
		partial, truncated = true, true
	}
	for _, what := range sortedKeys(a.budget.cut) {
		add("orçamento de trabalho esgotado em " + what)
		partial, truncated = true, true
	}
	return partial, truncated
}
