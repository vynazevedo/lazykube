package timemachine

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"math"
	"math/bits"
	"runtime"
	"sync"
	"time"
	"unsafe"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/tools/cache"
)

var (
	ErrPaused      = errors.New("timemachine: gravacao pausada pelo orcamento de memoria")
	ErrBudgetSmall = errors.New("timemachine: orcamento de memoria abaixo do minimo")
	ErrClosed      = errors.New("timemachine: historico encerrado")
)

const (
	DefaultBudget = 64 << 20
	QueryHorizon  = 24 * time.Hour
	chunkRecords  = 256
	chunkObjects  = 64
	maxUID        = 128
	maxName       = 63 + 1 + 253
	MaxPage       = 64
	closureCost   = 64
	maxFields     = 16
	macCost       = 1 << 10
	objectPad     = 36
	recordPad     = 8
	smallAlloc    = 32 << 10
	allocPage     = 8 << 10
	chanCost      = 128
	pointerCost   = int64(unsafe.Sizeof(uintptr(0)))
	kindSlots     = int(KindNamespace) + 1
)

type Clock interface{ Now() time.Time }

type ClockFunc func() time.Time

func (f ClockFunc) Now() time.Time { return f() }

type Op uint8

const (
	OpUpsert Op = iota + 1
	OpDelete
	OpGap
	OpPause
)

type PauseReason uint8

const (
	PauseNone PauseReason = iota
	PauseBudget
	PauseIdentity
	PauseWaiting
	PauseClosed
)

func (r PauseReason) String() string {
	return [...]string{"", "orcamento de memoria", "tabela de identidade no limite", "aguardando liberar o historico anterior", "historico encerrado"}[min(r, PauseClosed)]
}

type Record struct {
	Seq     uint64
	At      int64
	Object  ObjectID
	Kind    Kind
	Op      Op
	Facts   Facts
	Omitted Omission
	ref     int32
	prev    int32
	_       [recordPad]byte
}

type object struct {
	id      ObjectID
	kind    Kind
	uidLen  uint8
	nameLen uint16
	alias   int32
	last    int32
	uid     [maxUID]byte
	name    [maxName]byte
	_       [objectPad]byte
}

func (o *object) hasUID(uid string) bool {
	return string(o.uid[:o.uidLen]) == uid
}

func (o *object) sameName(p projection) bool {
	n := len(p.name)
	if p.namespace != "" {
		n += len(p.namespace) + 1
	}
	if n != int(o.nameLen) {
		return false
	}
	if p.namespace == "" {
		return string(o.name[:n]) == p.name
	}
	ns := len(p.namespace)
	return string(o.name[:ns]) == p.namespace && o.name[ns] == '/' && string(o.name[ns+1:n]) == p.name
}

func (o *object) rename(p projection) {
	if p.name == "" || o.sameName(p) {
		return
	}
	n := 0
	if p.namespace != "" {
		n = copy(o.name[:], p.namespace)
		o.name[n] = '/'
		n++
	}
	n += copy(o.name[n:], p.name)
	o.nameLen = uint16(n)
}

type Options struct {
	Synthetic bool
}

type Usage struct {
	Budget      int64
	Used        int64
	Peak        int64
	Classes     Cost
	Warning     bool
	Records     int
	Objects     int
	Synthetic   bool
	Paused      bool
	PausedAt    time.Time
	Reason      PauseReason
	Retaining   bool
	Dropped     uint64
	DroppedBy   [kindSlots]uint64
	Forbidden   uint64
	Unsupported uint64
	Invalid     uint64
}

type Journal struct {
	mu        sync.Mutex
	clock     Clock
	proj      projector
	synthetic bool
	ledger    *Ledger
	account   *Account
	seq       uint64
	ids       idTable
	objects   []*[chunkObjects]object
	nobjects  int
	aliases   [kindSlots]int32
	chunks    []*[chunkRecords]Record
	count     int
	paused    bool
	pausedAt  time.Time
	reason    PauseReason
	closed    bool
	retained  int
	session   uint64
	slots     [readSlots]*slot
	consumers [maxConsumers]*Consumer
	horizon   int64
	seqBase   uint64
	tallies   [tallyHours]tally
	seen      shown
}

const (
	tallyHours = 25
	hourNanos  = int64(time.Hour)
	seqSpread  = 1 << 62
	seqFloor   = 1 << 32
)

type tally struct {
	hour    int64
	set     bool
	dropped [kindSlots]uint64
	refused [3]uint64
}

type shown struct {
	valid   bool
	count   int
	oldest  int64
	records int
	objects int
}

var (
	recordChunkCost = int64(unsafe.Sizeof([chunkRecords]Record{}))
	objectChunkCost = int64(unsafe.Sizeof([chunkObjects]object{}))
	recordCharge    = recordChunkCost + cleanupCost
	objectCharge    = objectChunkCost + cleanupCost
	workCost        = allocCost(int64(unsafe.Sizeof(Journal{}))) + macCost + allocCost(int64(unsafe.Sizeof(Account{}))) + closureCost + 2*cleanupCost
	lossCost        = recordCharge
)

func allocCost(n int64) int64 {
	switch {
	case n <= 0:
		return 0
	case n > smallAlloc:
		return (n + allocPage - 1) &^ (allocPage - 1)
	}
	return 1 << bits.Len64(uint64(n-1))
}

func indexes(limit int64) (int, int) {
	return int(limit/recordChunkCost) + 1, int(limit/objectChunkCost) + 1
}

func openCost(limit int64) Cost {
	records, objects := indexes(limit)
	return Cost{
		ClassRecords: allocCost(int64(records)*pointerCost) + cleanupCost,
		ClassObjects: allocCost(int64(objects)*pointerCost) + cleanupCost,
		ClassRead:    readSlots * slotCost,
		ClassLoss:    lossCost,
	}
}

func firstUseCost() int64 {
	step, _ := stepCost(firstStep)
	return recordCharge + objectCharge + step
}

func MinBudget() int64 {
	limit := MeasureAllowance + firstUseCost()
	for range 4 {
		open, _ := openCost(limit).sum()
		limit = MeasureAllowance + firstUseCost() + open + workCost
	}
	return limit
}

func NewJournal(clock Clock, opts Options) (*Journal, error) {
	ledger, err := processLedger()
	if err != nil {
		return nil, err
	}
	return openJournal(clock, opts, ledger)
}

func openJournal(clock Clock, opts Options, ledger *Ledger) (*Journal, error) {
	if clock == nil || ledger == nil {
		return nil, ErrInvalid
	}
	if ledger.limit < MinBudget() {
		return nil, ErrBudgetSmall
	}
	account := ledger.open()
	work, err := account.Reserve(Cost{ClassWork: workCost})
	if err != nil {
		return nil, err
	}
	defer work.Rollback()
	j := &Journal{clock: clock, synthetic: opts.Synthetic, ledger: ledger, account: account}
	if _, err := rand.Read(j.proj.key[:]); err != nil {
		return nil, err
	}
	var sip [16]byte
	if _, err := rand.Read(sip[:]); err != nil {
		return nil, err
	}
	key := sipKey{binary.LittleEndian.Uint64(sip[:8]), binary.LittleEndian.Uint64(sip[8:])}
	var origin [8]byte
	if _, err := rand.Read(origin[:]); err != nil {
		return nil, err
	}
	j.seqBase = binary.LittleEndian.Uint64(origin[:])%seqSpread + seqFloor
	var session [8]byte
	if _, err := rand.Read(session[:]); err != nil {
		return nil, err
	}
	j.session = binary.LittleEndian.Uint64(session[:]) | 1
	j.ids = idTable{hash: func(s string) uint64 { return siphash(key, s) }, match: j.matches}
	j.proj.ready()
	work.Commit()
	if err := hold(account, j, ClassWork, workCost); err != nil {
		return nil, err
	}
	runtime.AddCleanup(j, closeAbandoned, account)
	open := openCost(ledger.limit)
	r, err := account.Reserve(open)
	if err != nil {
		j.paused, j.pausedAt, j.reason = true, clock.Now(), PauseWaiting
		return j, nil
	}
	defer r.Rollback()
	records, objects := indexes(ledger.limit)
	j.chunks = make([]*[chunkRecords]Record, 0, records)
	j.objects = make([]*[chunkObjects]object, 0, objects)
	for i := range j.slots {
		j.slots[i] = &slot{busy: make(chan struct{}, 1)}
	}
	r.Commit()
	held := []error{
		hold(account, unsafe.SliceData(j.chunks), ClassRecords, open[ClassRecords]),
		hold(account, unsafe.SliceData(j.objects), ClassObjects, open[ClassObjects]),
	}
	for _, s := range j.slots {
		held = append(held, hold(account, s, ClassRead, slotCost))
	}
	if err := errors.Join(held...); err != nil {
		return nil, err
	}
	return j, nil
}

func closeAbandoned(a *Account) {
	a.close()
}

func (j *Journal) keep(chunk *[chunkRecords]Record, class Class) error {
	j.chunks = append(j.chunks, chunk)
	return hold(j.account, chunk, class, recordCharge)
}

func (j *Journal) matches(ref int32, uid string) bool {
	return j.object(ref).hasUID(uid)
}

func (j *Journal) object(ref int32) *object {
	return &j.objects[ref/chunkObjects][ref%chunkObjects]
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
		t := j.tally()
		t.refused[0] = saturate(t.refused[0])
	case errors.Is(err, ErrUnsupported):
		t := j.tally()
		t.refused[1] = saturate(t.refused[1])
	default:
		t := j.tally()
		t.refused[2] = saturate(t.refused[2])
	}
	return err
}

func (j *Journal) tally() *tally {
	cutoff := j.cutoffLocked()
	hour := max(floorHour(j.clock.Now().UnixNano()), floorHour(cutoff-1)+1)
	t := &j.tallies[(hour%tallyHours+tallyHours)%tallyHours]
	if !t.set || t.hour != hour {
		*t = tally{hour: hour, set: true}
	}
	return t
}

func floorHour(ns int64) int64 {
	hour := ns / hourNanos
	if ns < 0 && ns%hourNanos != 0 {
		hour--
	}
	return hour
}

func add(a, b uint64) uint64 {
	if a > math.MaxUint64-b {
		return math.MaxUint64
	}
	return a + b
}

func saturate(n uint64) uint64 {
	if n == math.MaxUint64 {
		return n
	}
	return n + 1
}

func (j *Journal) stopped(kind Kind) error {
	if j.closed {
		j.drop(kind)
		return ErrClosed
	}
	if j.paused {
		j.drop(kind)
		return ErrPaused
	}
	return nil
}

func (j *Journal) drop(kind Kind) {
	i := int(kind)
	if i >= kindSlots {
		i = int(KindUnknown)
	}
	t := j.tally()
	t.dropped[i] = saturate(t.dropped[i])
}

func (j *Journal) observe(op Op, p projection) error {
	if err := j.stopped(p.kind); err != nil {
		return err
	}
	ref, known := j.ids.lookup(p.uid)
	if known {
		o := j.object(ref)
		last := j.record(o.last)
		if last.At >= j.cutoffLocked() && last.Op == op && last.Facts == p.facts && last.Omitted == p.omitted && o.kind == p.kind && p.omitted&OmitTruncated == 0 {
			o.rename(p)
			return nil
		}
	}
	var cost Cost
	if !known && j.nobjects%chunkObjects == 0 {
		cost[ClassObjects] = objectCharge
	}
	if j.count%chunkRecords == 0 {
		cost[ClassRecords] = recordCharge
	}
	if (cost[ClassObjects] > 0 && len(j.objects) == cap(j.objects)) || (cost[ClassRecords] > 0 && len(j.chunks) == cap(j.chunks)) {
		return j.pause(PauseBudget, p.kind)
	}
	r, err := j.account.Reserve(cost)
	if err != nil {
		return j.pause(PauseBudget, p.kind)
	}
	defer r.Rollback()
	var id ObjectID
	if !known {
		if _, err := rand.Read(id[:]); err != nil {
			return j.pause(PauseBudget, p.kind)
		}
		ref = int32(j.nobjects)
		switch err := j.ids.admit(j.account, p.uid, ref); {
		case errors.Is(err, errTableFull):
			return j.pause(PauseIdentity, p.kind)
		case err != nil:
			return j.pause(PauseBudget, p.kind)
		}
		if cost[ClassObjects] > 0 {
			chunk := new([chunkObjects]object)
			j.objects = append(j.objects, chunk)
			r.Commit()
			if err := hold(j.account, chunk, ClassObjects, objectCharge); err != nil {
				return j.pause(PauseBudget, p.kind)
			}
		}
		j.aliases[p.kind]++
		o := j.object(ref)
		*o = object{id: id, kind: p.kind, alias: j.aliases[p.kind], last: -1}
		o.uidLen = uint8(copy(o.uid[:], p.uid))
		j.nobjects++
	}
	o := j.object(ref)
	o.rename(p)
	r.Commit()
	if cost[ClassRecords] > 0 {
		if err := j.keep(new([chunkRecords]Record), ClassRecords); err != nil {
			return j.pause(PauseBudget, p.kind)
		}
	}
	j.seq++
	*j.slot(j.count) = Record{Seq: j.seq, At: j.clock.Now().UnixNano(), Object: o.id, Kind: p.kind, Op: op, Facts: p.facts, Omitted: p.omitted, ref: ref, prev: o.last}
	o.last = int32(j.count)
	j.count++
	return nil
}

func (j *Journal) gap() error {
	if err := j.stopped(KindUnknown); err != nil {
		return err
	}
	var cost Cost
	if j.count%chunkRecords == 0 {
		if len(j.chunks) == cap(j.chunks) {
			return j.pause(PauseBudget, KindUnknown)
		}
		cost[ClassRecords] = recordCharge
	}
	r, err := j.account.Reserve(cost)
	if err != nil {
		return j.pause(PauseBudget, KindUnknown)
	}
	r.Commit()
	if cost[ClassRecords] > 0 {
		if err := j.keep(new([chunkRecords]Record), ClassRecords); err != nil {
			return j.pause(PauseBudget, KindUnknown)
		}
	}
	j.seq++
	*j.slot(j.count) = Record{Seq: j.seq, At: j.clock.Now().UnixNano(), Op: OpGap, ref: -1, prev: -1}
	j.count++
	return nil
}

func (j *Journal) pause(reason PauseReason, kind Kind) error {
	j.paused, j.pausedAt, j.reason = true, j.clock.Now(), reason
	j.drop(kind)
	if j.count%chunkRecords == 0 {
		if len(j.chunks) == cap(j.chunks) {
			return ErrPaused
		}
		if err := j.keep(new([chunkRecords]Record), ClassLoss); err != nil {
			return ErrPaused
		}
	}
	j.seq++
	*j.slot(j.count) = Record{Seq: j.seq, At: j.pausedAt.UnixNano(), Op: OpPause, ref: -1, prev: -1}
	j.count++
	return ErrPaused
}

func (j *Journal) slot(i int) *Record {
	return &j.chunks[i/chunkRecords][i%chunkRecords]
}

func (j *Journal) record(i int32) Record {
	if i < 0 {
		return Record{}
	}
	return *j.slot(int(i))
}

func (j *Journal) Close(ctx context.Context) error {
	j.mu.Lock()
	closed, retained := j.closed, j.retained
	j.mu.Unlock()
	if closed {
		if retained > 0 {
			return ErrRetention
		}
		return nil
	}
	if err := j.ledger.beginClose(ctx); err != nil {
		return err
	}
	j.mu.Lock()
	if j.closed {
		j.mu.Unlock()
		j.ledger.endClose()
		return nil
	}
	j.closed, j.paused, j.reason = true, true, PauseClosed
	j.pausedAt = j.clock.Now()
	j.chunks, j.objects, j.ids.entries = nil, nil, nil
	j.count, j.nobjects, j.ids.live, j.ids.dead = 0, 0, 0, 0
	j.seen = shown{}
	var leases []*ReadLease
	for _, s := range j.slots {
		if s != nil && s.owner != nil {
			leases = append(leases, s.owner)
		}
	}
	consumers := j.consumers
	j.consumers = [maxConsumers]*Consumer{}
	j.retained = len(leases) + 1
	j.mu.Unlock()
	var retention error
	for _, l := range leases {
		if err := l.Close(ctx); err != nil {
			retention = ErrRetention
		}
	}
	for _, c := range consumers {
		if c != nil {
			c.drop()
		}
	}
	j.settleClose(true)
	return retention
}

func (j *Journal) settleClose(wait bool) {
	j.mu.Lock()
	j.retained--
	last := j.retained == 0
	if last {
		j.slots = [readSlots]*slot{}
	}
	j.mu.Unlock()
	if !last {
		return
	}
	if wait {
		j.account.waitCollected(collectWait, historyClasses...)
	}
	j.account.close()
	j.ledger.endClose()
}

func (j *Journal) returnSlot(l *ReadLease, s *slot) {
	j.mu.Lock()
	closing := j.closed
	if s.owner == l {
		s.owner = nil
	}
	j.mu.Unlock()
	if closing {
		j.settleClose(false)
	}
}

func (j *Journal) cutoff() int64 {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.cutoffLocked()
}

func (j *Journal) cutoffLocked() int64 {
	now := j.clock.Now().UnixNano()
	if now > math.MinInt64+int64(QueryHorizon) {
		j.horizon = max(j.horizon, now-int64(QueryHorizon))
	}
	return j.horizon
}

func (j *Journal) fill(s *slot, req ReadRequest) uint64 {
	j.mu.Lock()
	defer j.mu.Unlock()
	cutoff := j.cutoffLocked()
	for side, page := range [sidesPerSlot]Page{req.A, req.B} {
		limit := min(max(page.Limit, 0), MaxPage)
		top := j.count
		if page.Before > 0 {
			top = 0
			if page.Before > j.seqBase {
				top = int(min(page.Before-j.seqBase-1, uint64(j.count)))
			}
		}
		n := 0
		for i := top - 1; i >= 0 && n < limit; i-- {
			if j.slot(i).At < cutoff {
				break
			}
			j.fillRow(int32(i), &s.rows[side][n], cutoff)
			n++
		}
		s.n[side] = n
	}
	return j.session
}

func (j *Journal) Usage() Usage {
	j.mu.Lock()
	defer j.mu.Unlock()
	classes, used, peak := j.account.snapshot()
	budget := j.ledger.limit - MeasureAllowance
	cutoff := j.cutoffLocked()
	records, objects := j.visibleLocked(cutoff)
	u := Usage{Budget: budget, Used: used, Peak: peak, Classes: classes, Warning: used >= budget/5*4, Records: records, Objects: objects, Synthetic: j.synthetic,
		Paused: j.paused, PausedAt: j.pausedAt, Reason: j.reason, Retaining: j.closed && j.retained > 0}
	for _, t := range j.tallies {
		if !t.set || t.hour*hourNanos < cutoff {
			continue
		}
		for k, n := range t.dropped {
			u.DroppedBy[k] = add(u.DroppedBy[k], n)
			u.Dropped = add(u.Dropped, n)
		}
		u.Forbidden, u.Unsupported, u.Invalid = add(u.Forbidden, t.refused[0]), add(u.Unsupported, t.refused[1]), add(u.Invalid, t.refused[2])
	}
	return u
}

func (j *Journal) visibleLocked(cutoff int64) (records, objects int) {
	if j.seen.valid && j.seen.count == j.count && cutoff <= j.seen.oldest {
		return j.seen.records, j.seen.objects
	}
	from, oldest := j.count, int64(math.MaxInt64)
	for from > 0 {
		at := j.slot(from - 1).At
		if at < cutoff {
			break
		}
		oldest = min(oldest, at)
		from--
	}
	for ref := range j.nobjects {
		if int(j.object(int32(ref)).last) >= from {
			objects++
		}
	}
	j.seen = shown{valid: true, count: j.count, oldest: oldest, records: j.count - from, objects: objects}
	return j.seen.records, j.seen.objects
}
