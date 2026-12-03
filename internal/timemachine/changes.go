package timemachine

import (
	"strconv"
	"strings"
	"time"
)

type Field uint8

const (
	FieldPhase Field = iota + 1
	FieldReady
	FieldDesired
	FieldReadyCount
	FieldAvailable
	FieldUpdated
	FieldContainers
	FieldRestarts
	FieldStrategy
	FieldPaused
	FieldSettled
	FieldUnschedulable
	FieldMemoryPressure
	FieldDiskPressure
	FieldPIDPressure
	FieldCPU
	FieldMemory
	FieldImage
)

func (f Field) String() string {
	return [...]string{"", "fase", "Ready", "replicas", "prontas", "disponiveis", "atualizadas", "containers", "restarts", "estrategia", "pausado", "rollout observado", "unschedulable", "pressao de memoria", "pressao de disco", "pressao de PID", "CPU", "memoria", "imagem"}[f]
}

type FieldChange struct {
	Field         Field
	Before        string
	After         string
	Hidden        bool
	Indeterminate bool
}

type Change struct {
	Seq     uint64
	At      time.Time
	Kind    Kind
	Object  ObjectID
	Label   string
	Op      Op
	First   bool
	Fields  []FieldChange
	Omitted Omission
}

func (c Change) Summary() string {
	switch {
	case c.Op == OpGap:
		return "lacuna: remocao sem identidade completa, nada foi inferido"
	case c.Op == OpDelete:
		return "removido (evento de remocao observado)"
	case c.First:
		return "primeira observacao"
	case len(c.Fields) == 0:
		return "sem mudanca em campos registrados"
	}
	parts := make([]string, 0, len(c.Fields))
	for _, f := range c.Fields {
		if f.Indeterminate {
			parts = append(parts, f.Field.String()+": mudanca nao determinada (alem do limite de projecao)")
			continue
		}
		if f.Hidden {
			parts = append(parts, f.Field.String()+" mudou (valor omitido)")
			continue
		}
		parts = append(parts, f.Field.String()+" "+f.Before+" -> "+f.After)
	}
	return strings.Join(parts, ", ")
}

func (j *Journal) Changes(limit int) []Change {
	j.mu.Lock()
	defer j.mu.Unlock()
	limit = min(limit, MaxPage)
	out := make([]Change, 0, min(max(limit, 0), j.count))
	for i := j.count - 1; i >= 0 && len(out) < limit; i-- {
		r := j.record(i)
		c := Change{Seq: r.Seq, At: r.At, Kind: r.Kind, Object: r.Object, Op: r.Op, Omitted: r.Omitted}
		if o, ok := j.objects[r.Object]; ok && r.Op != OpGap {
			c.Label = o.name
			if c.Label == "" {
				c.Label = r.Kind.String() + "#" + strconv.Itoa(o.alias)
			}
		}
		if r.Op == OpUpsert {
			if r.prev < 0 || j.record(r.prev).Op == OpDelete {
				c.First = true
			} else {
				prev := j.record(r.prev)
				c.Fields = diff(r.Kind, prev.Facts, r.Facts, prev.Omitted, r.Omitted)
			}
		}
		out = append(out, c)
	}
	return out
}

func diff(k Kind, a, b Facts, oa, ob Omission) []FieldChange {
	var out []FieldChange
	add := func(f Field, changed bool, before, after string) {
		if changed {
			out = append(out, FieldChange{Field: f, Before: before, After: after})
		}
	}
	bounded := func(f Field, cut Omission, changed bool, before, after string, unreadA, unreadB bool) {
		if oa&cut != 0 && unreadA || ob&cut != 0 && unreadB {
			out = append(out, FieldChange{Field: f, Indeterminate: true})
			return
		}
		add(f, changed, before, after)
	}
	cond := func(f Field, x, y Condition) {
		bounded(f, OmitCutConditions, x != y, x.String(), y.String(), x == ConditionUnset, y == ConditionUnset)
	}
	count := func(f Field, x, y int32) {
		bounded(f, OmitCutStatuses, x != y, num(x), num(y), x < 0, y < 0)
	}
	value := func(f Field, x, y int32) {
		add(f, x != y, num(x), num(y))
	}
	flag := func(f Field, x, y bool) {
		add(f, x != y, yes(x), yes(y))
	}
	switch k {
	case KindPod:
		add(FieldPhase, a.Phase != b.Phase, a.Phase.String(), b.Phase.String())
		cond(FieldReady, a.Ready, b.Ready)
		count(FieldReadyCount, a.ReadyCount, b.ReadyCount)
		value(FieldContainers, a.Containers, b.Containers)
		count(FieldRestarts, a.Restarts, b.Restarts)
	case KindDeployment, KindStatefulSet, KindDaemonSet:
		value(FieldDesired, a.Desired, b.Desired)
		value(FieldReadyCount, a.ReadyCount, b.ReadyCount)
		value(FieldAvailable, a.Available, b.Available)
		value(FieldUpdated, a.Updated, b.Updated)
		add(FieldStrategy, a.Strategy != b.Strategy, a.Strategy.String(), b.Strategy.String())
		flag(FieldPaused, a.Paused, b.Paused)
		flag(FieldSettled, a.Settled, b.Settled)
	case KindNode:
		cond(FieldReady, a.Ready, b.Ready)
		flag(FieldUnschedulable, a.Unschedulable, b.Unschedulable)
		cond(FieldMemoryPressure, a.MemoryPressure, b.MemoryPressure)
		cond(FieldDiskPressure, a.DiskPressure, b.DiskPressure)
		cond(FieldPIDPressure, a.PIDPressure, b.PIDPressure)
		add(FieldCPU, a.CPUMilli != b.CPUMilli, milli(a.CPUMilli), milli(b.CPUMilli))
		add(FieldMemory, a.MemoryBytes != b.MemoryBytes, bytes(a.MemoryBytes), bytes(b.MemoryBytes))
	case KindNamespace:
		add(FieldPhase, a.Phase != b.Phase, a.Phase.String(), b.Phase.String())
	}
	switch {
	case k == KindNode || k == KindNamespace:
	case (oa|ob)&OmitCutImages != 0:
		out = append(out, FieldChange{Field: FieldImage, Hidden: true, Indeterminate: true})
	case a.Image != b.Image:
		out = append(out, FieldChange{Field: FieldImage, Hidden: true})
	}
	return out
}

func yes(b bool) string {
	if b {
		return "sim"
	}
	return "nao"
}

func milli(m int64) string {
	if m%1000 == 0 {
		return strconv.FormatInt(m/1000, 10)
	}
	return strconv.FormatInt(m, 10) + "m"
}

func num(n int32) string {
	if n == -1 {
		return "sem valor"
	}
	return strconv.Itoa(int(n))
}

func bytes(b int64) string {
	for _, u := range [...]struct {
		size   int64
		suffix string
	}{{1 << 40, "Ti"}, {1 << 30, "Gi"}, {1 << 20, "Mi"}, {1 << 10, "Ki"}} {
		if b != 0 && b%u.size == 0 {
			return strconv.FormatInt(b/u.size, 10) + u.suffix
		}
	}
	return strconv.FormatInt(b, 10)
}
