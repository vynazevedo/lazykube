package appdiag

import (
	"cmp"
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/vynazevedo/lazykube/internal/netpath"
)

type conflict struct {
	links    []LinkID
	kind     string
	ns       string
	name     string
	uid      string
	versions []string
}

func dump(v reflect.Value) string {
	switch v.Kind() {
	case reflect.Pointer, reflect.Interface:
		if v.IsNil() {
			return "nil"
		}
		return dump(v.Elem())
	case reflect.Struct:
		if t, ok := v.Interface().(time.Time); ok {
			if t.IsZero() {
				return "não informado"
			}
			return t.UTC().Format(time.RFC3339Nano)
		}
		parts := make([]string, 0, v.NumField())
		for i := range v.NumField() {
			if v.Type().Field(i).IsExported() {
				parts = append(parts, v.Type().Field(i).Name+":"+dump(v.Field(i)))
			}
		}
		return "{" + strings.Join(parts, " ") + "}"
	case reflect.Slice, reflect.Array:
		parts := make([]string, 0, v.Len())
		for i := range v.Len() {
			parts = append(parts, dump(v.Index(i)))
		}
		return "[" + strings.Join(parts, ", ") + "]"
	case reflect.Map:
		parts := make([]string, 0, v.Len())
		iter := v.MapRange()
		for iter.Next() {
			parts = append(parts, dump(iter.Key())+"="+dump(iter.Value()))
		}
		slices.Sort(parts)
		return "{" + strings.Join(parts, ", ") + "}"
	case reflect.String:
		return strconv.Quote(v.String())
	}
	return fmt.Sprint(v.Interface())
}

func dumpOf[T any](v T) string {
	return dump(reflect.ValueOf(v))
}

func compact[T any](items []T, key func(T) string) []T {
	return slices.CompactFunc(items, func(a, b T) bool { return key(a) == key(b) && dumpOf(a) == dumpOf(b) })
}

type keyed[T any] struct {
	v    T
	dump string
	done bool
}

func (k *keyed[T]) key() string {
	if !k.done {
		k.dump, k.done = dumpOf(k.v), true
	}
	return k.dump
}

func sortCompact[T any](items []T, primary func(a, b T) int, id func(T) string) []T {
	es := make([]*keyed[T], len(items))
	for i := range items {
		es[i] = &keyed[T]{v: items[i]}
	}
	slices.SortFunc(es, func(a, b *keyed[T]) int {
		if c := primary(a.v, b.v); c != 0 {
			return c
		}
		return cmp.Compare(a.key(), b.key())
	})
	out := make([]T, 0, len(es))
	for i, e := range es {
		if i > 0 && id(e.v) == id(es[i-1].v) && e.key() == es[i-1].key() {
			continue
		}
		out = append(out, e.v)
	}
	return out
}

func identity(uid, ns, name string) string {
	switch {
	case uid != "":
		return "uid/" + uid
	case name != "":
		return "nome/" + ns + "/" + name
	}
	return ""
}

func versions[T any](copies []T) []string {
	t := reflect.TypeFor[T]()
	dumps := make([][]string, len(copies))
	for k, c := range copies {
		v := reflect.ValueOf(c)
		dumps[k] = make([]string, t.NumField())
		for i := range t.NumField() {
			if t.Field(i).IsExported() {
				dumps[k][i] = dump(v.Field(i))
			}
		}
	}
	var fields []int
	for i := range t.NumField() {
		for k := range copies[1:] {
			if dumps[k+1][i] != dumps[0][i] {
				fields = append(fields, i)
				break
			}
		}
	}
	out := make([]string, len(copies))
	for k := range copies {
		parts := make([]string, 0, len(fields))
		for _, i := range fields {
			parts = append(parts, t.Field(i).Name+"="+dumps[k][i])
		}
		out[k] = fmt.Sprintf("cópia %d de %d: %s", k+1, len(copies), strings.Join(parts, ", "))
	}
	return out
}

func groups[T any](items []T, id func(T) string) [][]T {
	index := map[string]int{}
	var all [][]T
	for _, it := range items {
		k := id(it)
		if k == "" {
			continue
		}
		i, ok := index[k]
		if !ok {
			i = len(all)
			index[k] = i
			all = append(all, nil)
		}
		all[i] = append(all[i], it)
	}
	var out [][]T
	for _, g := range all {
		if len(g) < 2 {
			continue
		}
		seen := map[string]bool{}
		var distinct []T
		for _, it := range g {
			if d := dumpOf(it); !seen[d] {
				seen[d] = true
				distinct = append(distinct, it)
			}
		}
		if len(distinct) > 1 {
			out = append(out, distinct)
		}
	}
	return out
}

func detect[T any](items []T, id func(T) string, describe func([]T) conflict) []conflict {
	var out []conflict
	for _, g := range groups(items, id) {
		c := describe(g)
		c.versions = versions(g)
		out = append(out, c)
	}
	return out
}

func podIdentity(p Pod) string {
	return identity(p.UID, p.Namespace, p.Name)
}

func eventLink(reason string) LinkID {
	switch reason {
	case "FailedCreate":
		return LinkAdmission
	case "FailedScheduling":
		return LinkScheduling
	case "Unhealthy":
		return LinkProbes
	}
	return LinkPods
}

func detectConflicts(f facts) ([]conflict, podSet) {
	var out []conflict
	mixed := podSet{}
	t := f.in.Target
	out = append(out, detect(f.pods, podIdentity, func(g []Pod) conflict {
		for _, p := range g[1:] {
			if p.Ready != g[0].Ready {
				mixed.add(g[0])
			}
		}
		return conflict{links: []LinkID{LinkScheduling, LinkPods, LinkProbes, LinkPDB}, kind: string(KindPod), ns: g[0].Namespace, name: g[0].Name, uid: g[0].UID}
	})...)
	seen := map[string]bool{}
	for _, p := range f.pods {
		for _, c := range detect(p.Containers, func(c Container) string { return c.Name }, func(g []Container) conflict {
			return conflict{links: []LinkID{LinkPods, LinkProbes}, kind: "Container", ns: p.Namespace, name: p.Name + "/" + g[0].Name, uid: p.UID}
		}) {
			if key := fmt.Sprint(c); !seen[key] {
				seen[key] = true
				out = append(out, c)
			}
		}
	}
	out = append(out, detect(f.events, func(e Event) string { return identity(e.UID, "", "") }, func(g []Event) conflict {
		var links []LinkID
		for _, e := range g {
			if l := eventLink(e.Reason); !slices.Contains(links, l) {
				links = append(links, l)
			}
		}
		return conflict{links: links, kind: "Event", name: g[0].Reason, uid: g[0].UID}
	})...)
	var rs []ReplicaSet
	for _, r := range f.in.ReplicaSets {
		if r.OwnerUID != "" && r.OwnerUID == t.UID && r.Namespace == t.Namespace {
			rs = append(rs, r)
		}
	}
	out = append(out, detect(rs, func(r ReplicaSet) string { return identity(r.UID, r.Namespace, r.Name) }, func(g []ReplicaSet) conflict {
		return conflict{links: []LinkID{LinkRollout}, kind: "ReplicaSet", ns: g[0].Namespace, name: g[0].Name, uid: g[0].UID}
	})...)
	var jobs []Controller
	for _, j := range f.in.Jobs {
		if j.Kind == KindJob && j.OwnerUID != "" && j.OwnerUID == t.UID && j.Namespace == t.Namespace {
			jobs = append(jobs, j)
		}
	}
	out = append(out, detect(jobs, func(j Controller) string { return identity(j.UID, j.Namespace, j.Name) }, func(g []Controller) conflict {
		return conflict{links: []LinkID{LinkRollout}, kind: string(KindJob), ns: g[0].Namespace, name: g[0].Name, uid: g[0].UID}
	})...)
	if c := f.ctl; c != nil {
		copies := []Controller{*c}
		for _, j := range f.in.Jobs {
			if j.Kind == c.Kind && identity(j.UID, j.Namespace, j.Name) == identity(c.UID, c.Namespace, c.Name) {
				copies = append(copies, j)
			}
		}
		out = append(out, detect(copies, func(j Controller) string { return identity(j.UID, j.Namespace, j.Name) }, func(g []Controller) conflict {
			return conflict{links: []LinkID{LinkRollout}, kind: string(c.Kind), ns: c.Namespace, name: c.Name, uid: c.UID}
		})...)
	}
	var hpas []HPA
	for _, h := range f.in.HPAs {
		if h.TargetKind == string(t.Kind) && h.TargetName == t.Name {
			hpas = append(hpas, h)
		}
	}
	out = append(out, detect(hpas, func(h HPA) string { return identity(h.UID, "", h.Name) }, func(g []HPA) conflict {
		return conflict{links: []LinkID{LinkHPA}, kind: "HorizontalPodAutoscaler", name: g[0].Name, uid: g[0].UID}
	})...)
	out = append(out, detect(f.in.PDBs, func(b PDB) string { return identity(b.UID, "", b.Name) }, func(g []PDB) conflict {
		return conflict{links: []LinkID{LinkPDB}, kind: "PodDisruptionBudget", name: g[0].Name, uid: g[0].UID}
	})...)
	out = append(out, detect(f.in.Quotas, func(q Quota) string { return identity(q.UID, "", q.Name) }, func(g []Quota) conflict {
		return conflict{links: []LinkID{LinkAdmission}, kind: "ResourceQuota", name: g[0].Name, uid: g[0].UID}
	})...)
	out = append(out, detect(f.in.Limits, func(l LimitRange) string { return identity(l.UID, "", l.Name) }, func(g []LimitRange) conflict {
		return conflict{links: []LinkID{LinkAdmission}, kind: "LimitRange", name: g[0].Name, uid: g[0].UID}
	})...)
	if f.in.Network != nil {
		out = append(out, detect(f.in.Network.Routes, func(r netpath.Route) string { return r.Title }, func(g []netpath.Route) conflict {
			return conflict{links: []LinkID{LinkNetwork}, kind: "Rota", name: g[0].Title}
		})...)
	}
	return out, mixed
}

func qualify(l *Link, cs []conflict) {
	if l.State == StateNotApplicable {
		return
	}
	var mine []conflict
	for _, c := range cs {
		if slices.Contains(c.links, l.ID) {
			mine = append(mine, c)
		}
	}
	if len(mine) == 0 {
		return
	}
	for _, c := range mine {
		for _, v := range c.versions {
			l.cite(Evidence{Kind: safe(c.kind), Namespace: safe(c.ns), Name: safe(c.name), UID: safe(c.uid), Source: "cópias conflitantes da mesma identidade", Rule: rule("copias-conflitantes"), Text: safe(v)})
		}
	}
	l.Coverage = worst(l.Coverage, CoveragePartial)
	if l.State == StateReady {
		l.setTail(StateUnknown, "copias-conflitantes", l.ID.Label()+": cópias conflitantes de "+mine[0].kind+" "+mine[0].name, fmt.Sprintf("; %d objetos indeterminados.", len(mine)))
	}
}

func conflictingTitles(routes []netpath.Route) map[string]bool {
	out := map[string]bool{}
	for _, g := range groups(routes, func(r netpath.Route) string { return r.Title }) {
		out[g[0].Title] = true
	}
	return out
}

func distinctBy[T any](items []T, id func(T) string) int {
	seen := map[string]bool{}
	for _, it := range items {
		k := cmp.Or(id(it), dumpOf(it))
		seen[k] = true
	}
	return len(seen)
}
