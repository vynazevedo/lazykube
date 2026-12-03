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

const MaxLabel = maxName

type valueKind uint8

const (
	valueNone valueKind = iota
	valuePhase
	valueCondition
	valueStrategy
	valueCount
	valueNumber
	valueFlag
	valueMilli
	valueBytes
)

type Value struct {
	kind valueKind
	n    int64
}

func (v Value) String() string {
	switch v.kind {
	case valuePhase:
		return Phase(v.n).String()
	case valueCondition:
		return Condition(v.n).String()
	case valueStrategy:
		return Strategy(v.n).String()
	case valueCount, valueNumber:
		return num(int32(v.n))
	case valueFlag:
		return yes(v.n != 0)
	case valueMilli:
		return milli(v.n)
	case valueBytes:
		return bytes(v.n)
	}
	return ""
}

type FieldRow struct {
	Field         Field
	Before        Value
	After         Value
	Hidden        bool
	Indeterminate bool
}

type Row struct {
	Seq     uint64
	At      int64
	Object  ObjectID
	Kind    Kind
	Op      Op
	First   bool
	Omitted Omission
	NameLen uint16
	Name    [MaxLabel]byte
	NFields uint8
	Fields  [maxFields]FieldRow

	PrevExpired bool
	prevAt      int64
	diffed      bool
}

func (r *Row) expire(cutoff int64) {
	if r.diffed && r.prevAt < cutoff {
		r.NFields, r.Fields, r.First, r.PrevExpired = 0, [maxFields]FieldRow{}, false, true
	}
	r.prevAt, r.diffed = 0, false
}

func (r *Row) Label() string {
	return string(r.Name[:min(int(r.NameLen), MaxLabel)])
}

func (r *Row) Time() time.Time {
	return time.Unix(0, r.At).UTC()
}

func (r *Row) Changed() []FieldRow {
	return r.Fields[:min(int(r.NFields), maxFields)]
}

func (r *Row) Summary() string {
	switch {
	case r.Op == OpGap:
		return "lacuna: remocao sem identidade completa, nada foi inferido"
	case r.Op == OpPause:
		return "gravacao pausada: mudancas seguintes nao registradas"
	case r.Op == OpDelete:
		return "removido (evento de remocao observado)"
	case r.PrevExpired:
		return "anterior fora do horizonte de 24 h, sem valor anterior"
	case r.First:
		return "primeira observacao"
	case r.NFields == 0:
		return "sem mudanca em campos registrados"
	}
	fields := r.Changed()
	parts := make([]string, 0, len(fields))
	for _, f := range fields {
		if f.Indeterminate {
			parts = append(parts, f.Field.String()+": mudanca nao determinada (alem do limite de projecao)")
			continue
		}
		if f.Hidden {
			parts = append(parts, f.Field.String()+" mudou (valor omitido)")
			continue
		}
		parts = append(parts, f.Field.String()+" "+f.Before.String()+" -> "+f.After.String())
	}
	return strings.Join(parts, ", ")
}

func (j *Journal) fillRow(i int32, row *Row, cutoff int64) {
	r := j.record(i)
	*row = Row{Seq: r.Seq + j.seqBase, At: r.At, Object: r.Object, Kind: r.Kind, Op: r.Op, Omitted: r.Omitted}
	if r.ref >= 0 {
		o := j.object(r.ref)
		if o.nameLen > 0 {
			row.NameLen = uint16(copy(row.Name[:], o.name[:o.nameLen]))
		} else {
			label := append(append(row.Name[:0], o.kind.String()...), '#')
			label = strconv.AppendInt(label, int64(o.alias), 10)
			row.NameLen = uint16(len(label))
		}
	}
	if r.Op != OpUpsert {
		return
	}
	if r.prev < 0 {
		row.First = true
		return
	}
	prev := j.record(r.prev)
	if prev.At < cutoff {
		row.PrevExpired = true
		return
	}
	row.prevAt, row.diffed = prev.At, true
	if prev.Op == OpDelete {
		row.First = true
		return
	}
	diff(r.Kind, prev.Facts, r.Facts, prev.Omitted, r.Omitted, row)
}

func diff(k Kind, a, b Facts, oa, ob Omission, row *Row) {
	put := func(f FieldRow) {
		if int(row.NFields) < maxFields {
			row.Fields[row.NFields] = f
			row.NFields++
		}
	}
	add := func(f Field, kind valueKind, x, y int64) {
		if x != y {
			put(FieldRow{Field: f, Before: Value{kind, x}, After: Value{kind, y}})
		}
	}
	bounded := func(f Field, cut Omission, kind valueKind, x, y int64, unreadA, unreadB bool) {
		if oa&cut != 0 && unreadA || ob&cut != 0 && unreadB {
			put(FieldRow{Field: f, Indeterminate: true})
			return
		}
		add(f, kind, x, y)
	}
	cond := func(f Field, x, y Condition) {
		bounded(f, OmitCutConditions, valueCondition, int64(x), int64(y), x == ConditionUnset, y == ConditionUnset)
	}
	count := func(f Field, x, y int32) {
		bounded(f, OmitCutStatuses, valueCount, int64(x), int64(y), x < 0, y < 0)
	}
	value := func(f Field, x, y int32) {
		add(f, valueNumber, int64(x), int64(y))
	}
	flag := func(f Field, x, y bool) {
		add(f, valueFlag, bit(x), bit(y))
	}
	switch k {
	case KindPod:
		add(FieldPhase, valuePhase, int64(a.Phase), int64(b.Phase))
		cond(FieldReady, a.Ready, b.Ready)
		count(FieldReadyCount, a.ReadyCount, b.ReadyCount)
		value(FieldContainers, a.Containers, b.Containers)
		count(FieldRestarts, a.Restarts, b.Restarts)
	case KindDeployment, KindStatefulSet, KindDaemonSet:
		value(FieldDesired, a.Desired, b.Desired)
		value(FieldReadyCount, a.ReadyCount, b.ReadyCount)
		value(FieldAvailable, a.Available, b.Available)
		value(FieldUpdated, a.Updated, b.Updated)
		add(FieldStrategy, valueStrategy, int64(a.Strategy), int64(b.Strategy))
		flag(FieldPaused, a.Paused, b.Paused)
		flag(FieldSettled, a.Settled, b.Settled)
	case KindNode:
		cond(FieldReady, a.Ready, b.Ready)
		flag(FieldUnschedulable, a.Unschedulable, b.Unschedulable)
		cond(FieldMemoryPressure, a.MemoryPressure, b.MemoryPressure)
		cond(FieldDiskPressure, a.DiskPressure, b.DiskPressure)
		cond(FieldPIDPressure, a.PIDPressure, b.PIDPressure)
		add(FieldCPU, valueMilli, a.CPUMilli, b.CPUMilli)
		add(FieldMemory, valueBytes, a.MemoryBytes, b.MemoryBytes)
	case KindNamespace:
		add(FieldPhase, valuePhase, int64(a.Phase), int64(b.Phase))
	}
	switch {
	case k == KindNode || k == KindNamespace:
	case (oa|ob)&OmitCutImages != 0:
		put(FieldRow{Field: FieldImage, Hidden: true, Indeterminate: true})
	case a.Image != b.Image:
		put(FieldRow{Field: FieldImage, Hidden: true})
	}
}

func bit(b bool) int64 {
	if b {
		return 1
	}
	return 0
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
