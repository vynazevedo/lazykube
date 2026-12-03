package timemachine

import (
	"crypto/rand"
	"errors"
	"strings"
	"sync"
	"time"
	"unsafe"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/tools/cache"
)

var (
	ErrPaused      = errors.New("timemachine: gravacao pausada pelo orcamento de memoria")
	ErrBudgetSmall = errors.New("timemachine: orcamento de memoria abaixo do minimo")
)

const (
	DefaultBudget = 64 << 20
	chunkRecords  = 256
	maxUID        = 128
	maxName       = 63 + 1 + 253
	mapOverhead   = 96
	MaxPage       = 64
	maxFields     = 16
	fieldText     = 64
)

type Clock interface{ Now() time.Time }

type ClockFunc func() time.Time

func (f ClockFunc) Now() time.Time { return f() }

type Op uint8

const (
	OpUpsert Op = iota + 1
	OpDelete
	OpGap
)

type Record struct {
	Seq     uint64
	At      time.Time
	Object  ObjectID
	Kind    Kind
	Op      Op
	Facts   Facts
	Omitted Omission
	prev    int
}

type object struct {
	kind  Kind
	alias int
	last  int
	name  string
}

type Options struct {
	Budget    int64
	Synthetic bool
}

type Usage struct {
	Budget      int64
	Used        int64
	Records     int
	Objects     int
	Synthetic   bool
	Paused      bool
	PausedAt    time.Time
	Dropped     uint64
	Forbidden   uint64
	Unsupported uint64
	Invalid     uint64
}

type Journal struct {
	mu        sync.Mutex
	clock     Clock
	proj      projector
	synthetic bool
	budget    int64
	used      int64
	seq       uint64
	ids       map[string]ObjectID
	objects   map[ObjectID]*object
	aliases   map[Kind]int
	chunks    []*[chunkRecords]Record
	count     int
	paused    bool
	pausedAt  time.Time
	dropped   uint64
	refused   [3]uint64
}

var (
	recordChunkCost = int64(unsafe.Sizeof([chunkRecords]Record{}))
	objectCost      = int64(unsafe.Sizeof(object{})+2*unsafe.Sizeof(ObjectID{})) + maxUID + maxName + 2*mapOverhead
	changeCost      = int64(unsafe.Sizeof(Change{})) + maxName + maxFields*(int64(unsafe.Sizeof(FieldChange{}))+2*fieldText)
	readReserve     = max(MaxPage*changeCost, MaxPage*int64(unsafe.Sizeof(Record{})))
)

func MinBudget() int64 { return readReserve + recordChunkCost + objectCost }

func NewJournal(clock Clock, opts Options) (*Journal, error) {
	if clock == nil {
		return nil, ErrInvalid
	}
	budget := opts.Budget
	if budget == 0 {
		budget = DefaultBudget
	}
	if budget < MinBudget() {
		return nil, ErrBudgetSmall
	}
	j := &Journal{clock: clock, synthetic: opts.Synthetic, budget: budget, used: readReserve, ids: make(map[string]ObjectID), objects: make(map[ObjectID]*object), aliases: make(map[Kind]int)}
	if _, err := rand.Read(j.proj.key[:]); err != nil {
		return nil, err
	}
	return j, nil
}

func (j *Journal) Upsert(obj any) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	if t, ok := obj.(cache.DeletedFinalStateUnknown); ok {
		if _, err := j.proj.project(t.Obj); errors.Is(err, ErrForbidden) {
			return j.refuse(err)
		}
		return j.refuse(ErrUnsupported)
	}
	p, err := j.proj.project(obj)
	if err != nil {
		return j.refuse(err)
	}
	return j.observe(OpUpsert, p)
}

func (j *Journal) Delete(obj any) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	tombstone := false
	if t, ok := obj.(cache.DeletedFinalStateUnknown); ok {
		obj, tombstone = t.Obj, true
	}
	p, err := j.proj.project(obj)
	switch {
	case err == nil:
		return j.observe(OpDelete, p)
	case tombstone && errors.Is(err, ErrInvalid):
		return j.gap()
	case tombstone && errors.Is(err, ErrUnsupported) && !hasMetadata(obj):
		return j.gap()
	}
	return j.refuse(err)
}

func hasMetadata(obj any) bool {
	_, ok := obj.(metav1.Object)
	return ok
}

func (j *Journal) refuse(err error) error {
	switch {
	case errors.Is(err, ErrForbidden):
		j.refused[0]++
	case errors.Is(err, ErrUnsupported):
		j.refused[1]++
	default:
		j.refused[2]++
	}
	return err
}

func (j *Journal) observe(op Op, p projection) error {
	if j.paused {
		j.dropped++
		return ErrPaused
	}
	id, known := j.ids[p.uid]
	var o *object
	if known {
		o = j.objects[id]
		last := j.record(o.last)
		if last.Op == op && last.Facts == p.facts && last.Omitted == p.omitted && o.kind == p.kind && p.omitted&OmitTruncated == 0 {
			if p.name != "" && p.name != o.name {
				o.name = strings.Clone(p.name)
			}
			return nil
		}
	}
	cost := int64(0)
	if !known {
		cost += objectCost
	}
	if j.count%chunkRecords == 0 {
		cost += recordChunkCost
	}
	if j.used+cost > j.budget {
		j.pause()
		return ErrPaused
	}
	if !known {
		if _, err := rand.Read(id[:]); err != nil {
			j.pause()
			return ErrPaused
		}
		j.aliases[p.kind]++
		o = &object{kind: p.kind, alias: j.aliases[p.kind], last: -1}
		j.ids[strings.Clone(p.uid)] = id
		j.objects[id] = o
	}
	if p.name != "" && p.name != o.name {
		o.name = strings.Clone(p.name)
	}
	if j.count%chunkRecords == 0 {
		j.chunks = append(j.chunks, new([chunkRecords]Record))
	}
	j.used += cost
	j.seq++
	*j.slot(j.count) = Record{Seq: j.seq, At: j.clock.Now(), Object: id, Kind: p.kind, Op: op, Facts: p.facts, Omitted: p.omitted, prev: o.last}
	o.last = j.count
	j.count++
	return nil
}

func (j *Journal) gap() error {
	if j.paused {
		j.dropped++
		return ErrPaused
	}
	cost := int64(0)
	if j.count%chunkRecords == 0 {
		cost = recordChunkCost
	}
	if j.used+cost > j.budget {
		j.pause()
		return ErrPaused
	}
	if cost > 0 {
		j.chunks = append(j.chunks, new([chunkRecords]Record))
	}
	j.used += cost
	j.seq++
	*j.slot(j.count) = Record{Seq: j.seq, At: j.clock.Now(), Op: OpGap, prev: -1}
	j.count++
	return nil
}

func (j *Journal) pause() {
	j.paused, j.pausedAt = true, j.clock.Now()
	j.dropped++
}

func (j *Journal) slot(i int) *Record {
	return &j.chunks[i/chunkRecords][i%chunkRecords]
}

func (j *Journal) record(i int) Record {
	if i < 0 {
		return Record{}
	}
	return *j.slot(i)
}

func (j *Journal) Records(from, limit int) []Record {
	j.mu.Lock()
	defer j.mu.Unlock()
	from = max(from, 0)
	n := min(max(limit, 0), MaxPage, max(j.count-from, 0))
	out := make([]Record, n)
	for i := range out {
		out[i] = j.record(from + i)
	}
	return out
}

func (j *Journal) Usage() Usage {
	j.mu.Lock()
	defer j.mu.Unlock()
	return Usage{Budget: j.budget, Used: j.used, Records: j.count, Objects: len(j.objects), Synthetic: j.synthetic, Paused: j.paused, PausedAt: j.pausedAt, Dropped: j.dropped, Forbidden: j.refused[0], Unsupported: j.refused[1], Invalid: j.refused[2]}
}
