package topology

import (
	"cmp"
	"context"
	"fmt"
	"math"
	"reflect"
	"slices"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/vynazevedo/lazykube/internal/appdiag"
	"github.com/vynazevedo/lazykube/internal/data"
	"github.com/vynazevedo/lazykube/internal/netpath"
)

const (
	maxUID          = 128
	maxName         = 253
	maxNamespace    = 63
	maxVersion      = 64
	MaxInputRows    = 20000
	MaxItemBytes    = 64 << 10
	MaxInputBytes   = 64 << 20
	maxCopies       = 8
	maxDumpBytes    = 8 << 20
	MaxWork         = 200000
	maxPendingNodes = 16 * MaxNodes
	maxPendingEdges = 16 * MaxEdges
	maxRefsPerKind  = 4 * maxReferences
	maxSizeDepth    = 64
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

func validVersion(s string) bool {
	return s == "" || len(s) <= maxVersion && plain(s)
}

func validObject(name, uid string) bool {
	return validName(name, maxName) && validUID(uid)
}

func validKind(k appdiag.Kind) bool {
	switch k {
	case appdiag.KindDeployment, appdiag.KindStatefulSet, appdiag.KindDaemonSet, appdiag.KindPod:
		return true
	}
	return false
}

func validTarget(t appdiag.Target) bool {
	return validKind(t.Kind) && validName(t.Namespace, maxNamespace) && validName(t.Name, maxName) && validUID(t.UID) && validVersion(t.ResourceVersion)
}

func validController(c *appdiag.Controller) bool {
	return validKind(c.Kind) && c.Kind != appdiag.KindPod && validName(c.Namespace, maxNamespace) && validName(c.Name, maxName) && validUID(c.UID) && validVersion(c.ResourceVersion) && sizeOf(c, MaxItemBytes) <= MaxItemBytes
}

type sizer struct {
	n, limit, depth int
}

var timeType = reflect.TypeFor[time.Time]()

func (s *sizer) add(n int) bool {
	s.n += n
	return s.n <= s.limit
}

func (s *sizer) text(v string) bool {
	if !s.add(2) {
		return false
	}
	for i := 0; i < len(v); {
		if c := v[i]; c < utf8.RuneSelf {
			switch {
			case c < 0x20, c == '<', c == '>', c == '&':
				s.n += 6
			case c == '"' || c == '\\':
				s.n += 2
			default:
				s.n++
			}
			if s.n > s.limit {
				return false
			}
			i++
			continue
		}
		r, w := utf8.DecodeRuneInString(v[i:])
		switch {
		case r == utf8.RuneError && w == 1, r < 0x20, r == '<', r == '>', r == '&', r == '\u2028', r == '\u2029':
			s.n += 6
		case r == '"' || r == '\\':
			s.n += 2
		default:
			s.n += w
		}
		if s.n > s.limit {
			return false
		}
		i += w
	}
	return true
}

func (s *sizer) walk(v reflect.Value) bool {
	if s.depth >= maxSizeDepth {
		return false
	}
	s.depth++
	ok := s.step(v)
	s.depth--
	return ok
}

func (s *sizer) step(v reflect.Value) bool {
	switch v.Kind() {
	case reflect.String:
		return s.text(v.String())
	case reflect.Bool:
		return s.add(5)
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64, reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		return s.add(20)
	case reflect.Float32, reflect.Float64:
		return s.add(24)
	case reflect.Pointer, reflect.Interface:
		if v.IsNil() {
			return s.add(4)
		}
		return s.walk(v.Elem())
	case reflect.Slice, reflect.Array:
		if v.Kind() == reflect.Slice && v.IsNil() {
			return s.add(4)
		}
		if v.Type().Elem().Kind() == reflect.Uint8 {
			return s.add(2 + 4*(v.Len()+2)/3)
		}
		if !s.add(2 + v.Len()) {
			return false
		}
		for i := range v.Len() {
			if !s.walk(v.Index(i)) {
				return false
			}
		}
		return true
	case reflect.Map:
		if v.IsNil() {
			return s.add(4)
		}
		if !s.add(2 + 2*v.Len()) {
			return false
		}
		it := v.MapRange()
		for it.Next() {
			if it.Key().Kind() != reflect.String && !s.add(22) || !s.walk(it.Key()) || !s.walk(it.Value()) {
				return false
			}
		}
		return true
	case reflect.Struct:
		if v.Type() == timeType {
			return s.add(40)
		}
		if !s.add(2) {
			return false
		}
		t := v.Type()
		for i := range v.NumField() {
			f := t.Field(i)
			if !f.IsExported() {
				continue
			}
			if !s.add(4+max(len(f.Name), len(f.Tag))) || !s.walk(v.Field(i)) {
				return false
			}
		}
		return true
	}
	return s.add(24)
}

func sizeOf(v any, limit int) int {
	s := &sizer{limit: limit}
	if !s.walk(reflect.ValueOf(v)) {
		return math.MaxInt
	}
	return s.n
}

type budget struct {
	work  int
	dumps int
	cut   map[string]bool
}

func newBudget() *budget {
	return &budget{work: MaxWork, dumps: maxDumpBytes, cut: map[string]bool{}}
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

func dumpCost[T any](items []T) int {
	n := 0
	for _, it := range items {
		n = saturated(n, sizeOf(it, MaxItemBytes))
	}
	return n
}

func saturated(a, b int) int {
	if b > maxDumpBytes || a+b > maxDumpBytes {
		return maxDumpBytes + 1
	}
	return a + b
}

type admission struct {
	ctx      context.Context
	err      error
	seen     int
	bytes    int
	rejected map[string]int
	over     map[string]int
	budget   *budget
	held     []heldFacts
}

func newAdmission(ctx context.Context) *admission {
	return &admission{ctx: ctx, bytes: MaxInputBytes, rejected: map[string]int{}, over: map[string]int{}, budget: newBudget()}
}

func (a *admission) canceled() bool {
	a.seen++
	if a.err == nil && a.seen%cancelStride == 0 {
		a.err = a.ctx.Err()
	}
	return a.err != nil
}

func admit[T any](a *admission, label string, items []T, namespace string, nsOf func(T) string, valid func(T) bool) ([]T, appdiag.Coverage) {
	in := func(it T) bool { return nsOf == nil || nsOf(it) == namespace }
	n := 0
	for _, it := range items {
		if a.canceled() {
			return nil, appdiag.CoverageUnknown
		}
		if in(it) {
			n++
		}
	}
	if n > MaxInputRows {
		a.over[label] = n
		return nil, appdiag.CoverageUnknown
	}
	out := make([]T, 0, n)
	used, rejected := 0, 0
	for _, it := range items {
		if a.canceled() {
			return nil, appdiag.CoverageUnknown
		}
		if !in(it) {
			continue
		}
		size := sizeOf(it, MaxItemBytes)
		used += min(size, MaxItemBytes+1)
		if used > a.bytes {
			a.over[label] = n
			return nil, appdiag.CoverageUnknown
		}
		if size > MaxItemBytes || !valid(it) {
			rejected++
			continue
		}
		out = append(out, it)
	}
	a.bytes -= used
	if rejected > 0 {
		a.rejected[label] += rejected
		return out, appdiag.CoveragePartial
	}
	return out, appdiag.CoverageComplete
}

func (a *admission) source(s *appdiag.Source, cov appdiag.Coverage) {
	s.Coverage = appdiag.WorstCoverage(s.Coverage, cov)
}

const rejectedRow = "linha fora do contrato"

func placeholder(r data.ResourceRow) bool {
	return r.Ref.UID == "" && r.Ref.Name == rejectedRow
}

func (a *admission) rows(label string, s netpath.Set, namespace string, scoped bool) netpath.Set {
	nsOf := func(r data.ResourceRow) string { return r.Ref.Namespace }
	if !scoped {
		nsOf = nil
	}
	if s.State < netpath.SetUnknown || s.State > netpath.SetAbsent {
		a.rejected["estados de lista de "+label]++
		s.State = netpath.SetUnknown
	}
	rows, cov := admit(a, label, s.Rows, namespace, nsOf, func(r data.ResourceRow) bool {
		return validObject(r.Ref.Name, r.Ref.UID) && validVersion(r.Ref.ResourceVersion) && (scoped || r.Ref.Namespace == "")
	})
	if cov == appdiag.CoverageUnknown {
		return netpath.Set{State: netpath.SetUnknown}
	}
	s.Rows = a.canonical(label, rows)
	if s.Rows == nil && len(rows) > 0 {
		return netpath.Set{State: netpath.SetUnknown}
	}
	if cov != appdiag.CoverageComplete {
		s.Rows = append(s.Rows, data.ResourceRow{Ref: data.ResourceMetadataRef{Name: rejectedRow}})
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
	cost := 0
	for _, r := range rows {
		if a.canceled() {
			return nil
		}
		if seen[keyOf(r)] > 1 {
			cost = saturated(cost, sizeOf(r, MaxItemBytes))
		}
	}
	if !a.budget.dump(cost, label) {
		a.over[label] = len(rows)
		return nil
	}
	dumps := make([]string, len(rows))
	idx := make([]int, len(rows))
	for i, r := range rows {
		idx[i] = i
		if seen[keyOf(r)] > 1 {
			if a.canceled() {
				return nil
			}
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

func anything[T any](T) bool { return true }

func (a *admission) normalSource(label string, s *appdiag.Source) {
	if s.Coverage < appdiag.CoverageUnknown || s.Coverage > appdiag.CoverageDisabled || !validVersion(s.Revision) {
		a.rejected["fontes de "+label]++
		*s = appdiag.Source{Coverage: appdiag.CoverageUnknown, ObservedAt: s.ObservedAt}
	}
}

func (a *admission) input(in Input) Input {
	ns := in.App.Target.Namespace
	for label, s := range map[string]*appdiag.Source{"controlador": &in.App.ControllerSource, "ReplicaSets": &in.App.ReplicaSetSource, "Jobs": &in.App.JobSource, "pods": &in.App.PodSource, "eventos": &in.App.EventSource, "HPAs": &in.App.HPASource, "PDBs": &in.App.PDBSource, "ResourceQuotas": &in.App.QuotaSource, "LimitRanges": &in.App.LimitSource, "rede": &in.App.NetworkSource, "specs de pod": &in.SpecSource, "ConfigMaps": &in.ConfigSource, "Secrets": &in.SecretSource, "PVCs": &in.ClaimSource} {
		a.normalSource(label, s)
	}
	in, a.held = quarantine(in)
	if c := in.App.Controller; c != nil && !validController(c) {
		a.rejected["controladores"]++
		in.App.Controller = nil
		in.App.ControllerSource.Coverage = appdiag.WorstCoverage(in.App.ControllerSource.Coverage, appdiag.CoveragePartial)
	}
	if p := in.App.Previous; p != nil && !validController(p) {
		a.rejected["controladores anteriores"]++
		in.App.Previous = nil
	}
	if sizeOf(in.Labels, MaxItemBytes) > MaxItemBytes {
		a.rejected["labels do template"]++
		in.Labels, in.LabelsKnown = nil, false
	}
	in.Network = a.network(in.Network, ns)
	var ok appdiag.Coverage
	in.App.Pods, ok = admit(a, "pods", in.App.Pods, ns, func(p appdiag.Pod) string { return p.Namespace }, func(p appdiag.Pod) bool {
		return validObject(p.Name, p.UID) && validUID(p.OwnerUID) && validVersion(p.ResourceVersion)
	})
	a.source(&in.App.PodSource, ok)
	in.App.ReplicaSets, ok = admit(a, "ReplicaSets", in.App.ReplicaSets, ns, func(r appdiag.ReplicaSet) string { return r.Namespace }, func(r appdiag.ReplicaSet) bool {
		return validObject(r.Name, r.UID) && validUID(r.OwnerUID)
	})
	a.source(&in.App.ReplicaSetSource, ok)
	in.App.Jobs, ok = admit(a, "Jobs", in.App.Jobs, ns, func(c appdiag.Controller) string { return c.Namespace }, func(c appdiag.Controller) bool { return validObject(c.Name, c.UID) })
	a.source(&in.App.JobSource, ok)
	in.App.Events, ok = admit(a, "eventos", in.App.Events, ns, nil, anything[appdiag.Event])
	a.source(&in.App.EventSource, ok)
	in.App.HPAs, ok = admit(a, "HPAs", in.App.HPAs, ns, nil, func(h appdiag.HPA) bool { return validObject(h.Name, h.UID) })
	a.source(&in.App.HPASource, ok)
	in.App.PDBs, ok = admit(a, "PDBs", in.App.PDBs, ns, nil, func(p appdiag.PDB) bool { return validObject(p.Name, p.UID) })
	a.source(&in.App.PDBSource, ok)
	in.App.Quotas, ok = admit(a, "ResourceQuotas", in.App.Quotas, ns, nil, anything[appdiag.Quota])
	a.source(&in.App.QuotaSource, ok)
	in.App.Limits, ok = admit(a, "LimitRanges", in.App.Limits, ns, nil, anything[appdiag.LimitRange])
	a.source(&in.App.LimitSource, ok)
	in.Specs, ok = admit(a, "specs de pod", in.Specs, ns, func(s PodSpec) string { return s.Namespace }, func(s PodSpec) bool {
		return validObject(s.Name, s.UID) && (s.Node == "" || validName(s.Node, maxName))
	})
	a.source(&in.SpecSource, ok)
	objOK := func(o Object) bool { return validObject(o.Name, o.UID) && validVersion(o.ResourceVersion) }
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
		add(fmt.Sprintf("%d %s fora do contrato de identidade ou tamanho ignorados", a.rejected[label], label))
		partial = true
	}
	for _, label := range sortedKeys(a.over) {
		add(fmt.Sprintf("%s: %d itens acima do orçamento de entrada; fonte tratada como desconhecida", label, a.over[label]))
		partial, truncated = true, true
	}
	for _, h := range a.held {
		add(h.text())
	}
	for _, what := range sortedKeys(a.budget.cut) {
		add("orçamento de trabalho esgotado em " + what)
		partial, truncated = true, true
	}
	return partial, truncated
}

func invalidTarget(t appdiag.Target) Graph {
	kind := Kind("Alvo")
	if validKind(t.Kind) {
		kind = workloadKind(t.Kind)
		if t.Kind == appdiag.KindPod {
			kind = KindPod
		}
	}
	n := Node{ID: "alvo|fora do contrato", Kind: kind, Name: appdiag.Sanitize(t.Name), State: appdiag.StateUnknown, Coverage: appdiag.CoverageUnknown, Text: "alvo fora do contrato de identidade; nada foi lido nem associado", Copies: 1}
	nodes := layout([]Node{n}, nil)
	const gap = "alvo fora do contrato de identidade"
	return Graph{Target: appdiag.Target{Session: t.Session}, Nodes: nodes, Columns: columns(nodes), State: appdiag.StateUnknown, Reason: gap, Partial: true, Gaps: []string{gap}}
}
