package timemachine

import (
	"fmt"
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
	FieldPressure
	FieldCPU
	FieldMemory
	FieldImage
)

func (f Field) String() string {
	return [...]string{"", "fase", "Ready", "replicas", "prontas", "disponiveis", "atualizadas", "containers", "restarts", "estrategia", "pausado", "rollout observado", "unschedulable", "pressao", "CPU", "memoria", "imagem"}[f]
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
				c.Fields = diff(r.Kind, prev.Facts, r.Facts, (prev.Omitted|r.Omitted)&OmitTruncated != 0)
			}
		}
		out = append(out, c)
	}
	return out
}

func diff(k Kind, a, b Facts, truncated bool) []FieldChange {
	var out []FieldChange
	add := func(f Field, before, after string) {
		if before != after {
			out = append(out, FieldChange{Field: f, Before: before, After: after})
		}
	}
	num := func(n int32) string {
		if n < 0 {
			return "sem valor"
		}
		return strconv.Itoa(int(n))
	}
	switch k {
	case KindPod:
		add(FieldPhase, a.Phase.String(), b.Phase.String())
		add(FieldReady, a.Ready.String(), b.Ready.String())
		add(FieldReadyCount, num(a.ReadyCount), num(b.ReadyCount))
		add(FieldContainers, num(a.Containers), num(b.Containers))
		add(FieldRestarts, num(a.Restarts), num(b.Restarts))
	case KindDeployment, KindStatefulSet, KindDaemonSet:
		add(FieldDesired, num(a.Desired), num(b.Desired))
		add(FieldReadyCount, num(a.ReadyCount), num(b.ReadyCount))
		add(FieldAvailable, num(a.Available), num(b.Available))
		add(FieldUpdated, num(a.Updated), num(b.Updated))
		add(FieldStrategy, a.Strategy.String(), b.Strategy.String())
		add(FieldPaused, yes(a.Paused), yes(b.Paused))
		add(FieldSettled, yes(a.Settled), yes(b.Settled))
	case KindNode:
		add(FieldReady, a.Ready.String(), b.Ready.String())
		add(FieldUnschedulable, yes(a.Unschedulable), yes(b.Unschedulable))
		add(FieldPressure, pressure(a.Pressure), pressure(b.Pressure))
		add(FieldCPU, milli(a.CPUMilli), milli(b.CPUMilli))
		add(FieldMemory, bytes(a.MemoryBytes), bytes(b.MemoryBytes))
	case KindNamespace:
		add(FieldPhase, a.Phase.String(), b.Phase.String())
	}
	switch {
	case k == KindNode || k == KindNamespace:
	case truncated:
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

func pressure(p Pressure) string {
	if p == 0 {
		return "nenhuma"
	}
	var parts []string
	for _, n := range []struct {
		bit  Pressure
		name string
	}{{PressureMemory, "memoria"}, {PressureDisk, "disco"}, {PressurePID, "PID"}, {PressureUnrecognized, "valor desconhecido"}} {
		if p&n.bit != 0 {
			parts = append(parts, n.name)
		}
	}
	return strings.Join(parts, "+")
}

func milli(m int64) string {
	if m%1000 == 0 {
		return strconv.FormatInt(m/1000, 10)
	}
	return strconv.FormatInt(m, 10) + "m"
}

func bytes(b int64) string {
	const gib = 1 << 30
	if b%gib == 0 {
		return strconv.FormatInt(b/gib, 10) + "Gi"
	}
	return fmt.Sprintf("%.1fGi", float64(b)/gib)
}
