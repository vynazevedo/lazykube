package timemachine

import (
	"context"
	"errors"
	"slices"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"
)

var (
	ErrReaders        = errors.New("timemachine: leitura do historico ocupada")
	ErrLeaseClosed    = errors.New("timemachine: leitura encerrada")
	ErrRetention      = errors.New("timemachine: retencao atrasada: leitor ativo")
	ErrConsumerClosed = errors.New("timemachine: consumidor encerrado")
	ErrRenderSize     = errors.New("timemachine: buffer de render fora dos limites")
	ErrConsumers      = errors.New("timemachine: consumidores demais registrados")
)

const (
	readSlots       = 2
	maxConsumers    = 4
	leaseWait       = 5 * time.Second
	maxRenderLines  = 512
	maxRenderWidth  = 1024
	maxSerialize    = 1 << 20
	renderUTF8      = 4
	renderEscape    = 2
	renderPerLine   = maxRenderWidth * renderUTF8 * renderEscape
	sidesPerSlot    = 2
	poisonSeq       = 0xDEADDEADDEADDEAD
	poisonLabelText = "VENENO"
)

var poisonViews bool

type Side uint8

const (
	SideA Side = iota
	SideB
)

type Page struct {
	Before uint64
	Limit  int
}

type ReadRequest struct {
	A Page
	B Page
}

type slot struct {
	mu    sync.RWMutex
	busy  chan struct{}
	gen   atomic.Uint64
	owner *ReadLease
	n     [sidesPerSlot]int
	rows  [sidesPerSlot][MaxPage]Row
}

var (
	slotCost   = allocCost(int64(unsafe.Sizeof(slot{}))) + chanCost + cleanupCost
	leaseCost  = allocCost(int64(unsafe.Sizeof(ReadLease{}))) + cleanupCost
	handleCost = allocCost(int64(unsafe.Sizeof(Consumer{}))) + allocCost(readSlots*pointerCost) + cleanupCost
)

const minBuffer = 16

type View struct {
	l       *ReadLease
	gen     uint64
	session uint64
}

func (v View) slot() *slot {
	if v.l == nil {
		return nil
	}
	return v.l.s.Load()
}

func (v View) Valid() bool {
	s := v.slot()
	if s == nil {
		return false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.gen.Load() == v.gen
}

func (v View) Session() uint64 {
	if !v.Valid() {
		return 0
	}
	return v.session
}

func (v View) Len(side Side) int {
	s := v.slot()
	if s == nil {
		return 0
	}
	cutoff := v.l.j.cutoff()
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.gen.Load() != v.gen || side >= sidesPerSlot {
		return 0
	}
	return recent(s, side, cutoff)
}

func (v View) Row(side Side, i int) (Row, bool) {
	s := v.slot()
	if s == nil {
		return Row{}, false
	}
	cutoff := v.l.j.cutoff()
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.gen.Load() != v.gen || side >= sidesPerSlot || i < 0 || i >= recent(s, side, cutoff) {
		return Row{}, false
	}
	r := s.rows[side][i]
	r.expire(cutoff)
	return r, true
}

func recent(s *slot, side Side, cutoff int64) int {
	for i, r := range s.rows[side][:s.n[side]] {
		if r.At < cutoff {
			return i
		}
	}
	return s.n[side]
}

type Message struct {
	Generation uint64
	Cursor     uint64
}

type ConsumerSpec struct {
	Lines     int
	Width     int
	Serialize int
}

func (s ConsumerSpec) cost() (int64, bool) {
	if s.Lines <= 0 || s.Lines > maxRenderLines || s.Width <= 0 || s.Width > maxRenderWidth || s.Serialize < 0 || s.Serialize > maxSerialize {
		return 0, false
	}
	return int64(s.Lines)*int64(s.Width)*renderUTF8*renderEscape + int64(s.Serialize), true
}

func (s ConsumerSpec) bufferCost() int64 {
	n, _ := s.cost()
	return allocCost(max(n, minBuffer)) + cleanupCost
}

func (s ConsumerSpec) charge() int64 {
	return s.bufferCost() + handleCost
}

type Consumer struct {
	j       *Journal
	buf     []byte
	mu      sync.Mutex
	closed  bool
	leases  []*ReadLease
	pending Message
	posted  bool
}

func (j *Journal) Register(spec ConsumerSpec) (*Consumer, error) {
	cost, ok := spec.cost()
	if !ok {
		return nil, ErrRenderSize
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.closed {
		return nil, ErrClosed
	}
	free := slices.Index(j.consumers[:], nil)
	if free < 0 {
		return nil, ErrConsumers
	}
	r, err := j.account.Reserve(Cost{ClassConsumers: spec.charge()})
	if err != nil {
		return nil, err
	}
	defer r.Rollback()
	c := &Consumer{j: j, buf: make([]byte, cost, max(cost, minBuffer)), leases: make([]*ReadLease, 0, readSlots)}
	r.Commit()
	if err := hold(j.account, c, ClassConsumers, handleCost); err != nil {
		return nil, err
	}
	if err := hold(j.account, unsafe.SliceData(c.buf), ClassConsumers, spec.bufferCost()); err != nil {
		return nil, err
	}
	j.consumers[free] = c
	return c, nil
}

func (c *Consumer) Buffer() []byte {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return nil
	}
	return c.buf
}

func (c *Consumer) Post(m Message) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.closed {
		c.pending, c.posted = m, true
	}
}

func (c *Consumer) Take() (Message, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	m, ok := c.pending, c.posted
	c.pending, c.posted = Message{}, false
	return m, ok
}

func (c *Consumer) Open() (*ReadLease, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return nil, ErrConsumerClosed
	}
	j := c.j
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.closed {
		return nil, ErrClosed
	}
	for _, s := range j.slots {
		if s != nil && s.owner == nil {
			r, err := j.account.Reserve(Cost{ClassConsumers: leaseCost})
			if err != nil {
				return nil, err
			}
			defer r.Rollback()
			l := &ReadLease{j: j, c: c}
			l.s.Store(s)
			r.Commit()
			if err := hold(j.account, l, ClassConsumers, leaseCost); err != nil {
				return nil, err
			}
			s.owner = l
			c.leases = append(c.forget(nil), l)
			return l, nil
		}
	}
	return nil, ErrReaders
}

func (c *Consumer) forget(l *ReadLease) []*ReadLease {
	kept := c.leases[:0]
	for _, x := range c.leases {
		if x != l && !x.done.Load() {
			kept = append(kept, x)
		}
	}
	return kept
}

func (c *Consumer) Close(ctx context.Context) error {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil
	}
	c.closed = true
	leases := c.forget(nil)
	c.leases = nil
	c.pending, c.posted = Message{}, false
	c.mu.Unlock()
	var err error
	for _, l := range leases {
		err = errors.Join(err, l.Close(ctx))
	}
	c.j.mu.Lock()
	defer c.j.mu.Unlock()
	c.mu.Lock()
	c.buf = nil
	c.mu.Unlock()
	if i := slices.Index(c.j.consumers[:], c); i >= 0 {
		c.j.consumers[i] = nil
	}
	return err
}

func (c *Consumer) drop() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.closed, c.buf, c.leases = true, nil, nil
	c.pending, c.posted = Message{}, false
}

type ReadLease struct {
	j        *Journal
	c        *Consumer
	s        atomic.Pointer[slot]
	closed   atomic.Bool
	done     atomic.Bool
	released bool
}

func (l *ReadLease) Read(ctx context.Context, req ReadRequest, fn func(View) error) error {
	s := l.s.Load()
	if l.closed.Load() || s == nil {
		return ErrLeaseClosed
	}
	select {
	case s.busy <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err()
	}
	defer l.leave(s)
	if l.closed.Load() || l.released {
		return ErrLeaseClosed
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	s.mu.Lock()
	gen := s.gen.Load()
	session := l.j.fill(s, req)
	s.mu.Unlock()
	defer expire(s)
	return fn(View{l: l, gen: gen, session: session})
}

func expire(s *slot) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.gen.Add(1)
	if poisonViews {
		poison(s)
	}
}

func poison(s *slot) {
	for side := range s.rows {
		for i := range s.rows[side] {
			r := &s.rows[side][i]
			*r = Row{Seq: poisonSeq, Kind: KindUnknown, Op: OpGap}
			r.NameLen = uint16(copy(r.Name[:], poisonLabelText))
		}
		s.n[side] = MaxPage
	}
}

func (l *ReadLease) leave(s *slot) {
	if l.closed.Load() && !l.released {
		l.release(s)
	}
	<-s.busy
}

func (l *ReadLease) release(s *slot) {
	l.released = true
	s.mu.Lock()
	s.gen.Add(1)
	s.n = [sidesPerSlot]int{}
	clear(s.rows[SideA][:])
	clear(s.rows[SideB][:])
	s.mu.Unlock()
	l.s.Store(nil)
	l.done.Store(true)
	l.j.returnSlot(l, s)
}

func (l *ReadLease) Close(ctx context.Context) error {
	l.closed.Store(true)
	s := l.s.Load()
	if l.done.Load() || s == nil {
		return nil
	}
	wait, cancel := context.WithTimeout(ctx, leaseWait)
	defer cancel()
	select {
	case s.busy <- struct{}{}:
	case <-wait.Done():
		return ErrRetention
	}
	if !l.released {
		l.release(s)
	}
	<-s.busy
	return nil
}
