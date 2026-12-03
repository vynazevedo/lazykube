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

var slotCost = allocCost(int64(unsafe.Sizeof(slot{}))) + allocCost(int64(unsafe.Sizeof(ReadLease{}))) + allocCost(int64(unsafe.Sizeof(View{}))) + chanCost

type View struct {
	s       *slot
	gen     uint64
	session uint64
}

func (v *View) Valid() bool {
	v.s.mu.RLock()
	defer v.s.mu.RUnlock()
	return v.s.gen.Load() == v.gen
}

func (v *View) Session() uint64 {
	if !v.Valid() {
		return 0
	}
	return v.session
}

func (v *View) Len(side Side) int {
	v.s.mu.RLock()
	defer v.s.mu.RUnlock()
	if v.s.gen.Load() != v.gen || side >= sidesPerSlot {
		return 0
	}
	return v.s.n[side]
}

func (v *View) Row(side Side, i int) (Row, bool) {
	v.s.mu.RLock()
	defer v.s.mu.RUnlock()
	if v.s.gen.Load() != v.gen || side >= sidesPerSlot || i < 0 || i >= v.s.n[side] {
		return Row{}, false
	}
	return v.s.rows[side][i], true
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

func (s ConsumerSpec) charge() int64 {
	n, _ := s.cost()
	return allocCost(n) + allocCost(int64(unsafe.Sizeof(Consumer{}))) + allocCost(readSlots*pointerCost)
}

type Consumer struct {
	j       *Journal
	cost    int64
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
	charge := spec.charge()
	r, err := j.account.Reserve(Cost{ClassConsumers: charge})
	if err != nil {
		return nil, err
	}
	defer r.Rollback()
	c := &Consumer{j: j, cost: charge, buf: make([]byte, cost), leases: make([]*ReadLease, 0, readSlots)}
	r.Commit()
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
			l := &ReadLease{j: j, c: c, s: s}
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
	if !c.j.closed {
		err = errors.Join(err, c.j.account.Release(Cost{ClassConsumers: c.cost}))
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
	s        *slot
	closed   atomic.Bool
	done     atomic.Bool
	released bool
}

func (l *ReadLease) Read(ctx context.Context, req ReadRequest, fn func(*View) error) error {
	if l.closed.Load() {
		return ErrLeaseClosed
	}
	select {
	case l.s.busy <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err()
	}
	defer l.leave()
	if l.closed.Load() || l.released {
		return ErrLeaseClosed
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	l.s.mu.Lock()
	gen := l.s.gen.Load()
	session := l.j.fill(l.s, req)
	l.s.mu.Unlock()
	defer l.expire()
	return fn(&View{s: l.s, gen: gen, session: session})
}

func (l *ReadLease) expire() {
	l.s.mu.Lock()
	defer l.s.mu.Unlock()
	l.s.gen.Add(1)
	if poisonViews {
		poison(l.s)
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

func (l *ReadLease) leave() {
	if l.closed.Load() && !l.released {
		l.release()
	}
	<-l.s.busy
}

func (l *ReadLease) release() {
	l.released = true
	l.s.mu.Lock()
	l.s.gen.Add(1)
	l.s.n = [sidesPerSlot]int{}
	clear(l.s.rows[SideA][:])
	clear(l.s.rows[SideB][:])
	l.s.mu.Unlock()
	l.done.Store(true)
	l.j.returnSlot(l)
}

func (l *ReadLease) Close(ctx context.Context) error {
	l.closed.Store(true)
	if l.done.Load() {
		return nil
	}
	wait, cancel := context.WithTimeout(ctx, leaseWait)
	defer cancel()
	select {
	case l.s.busy <- struct{}{}:
	case <-wait.Done():
		return ErrRetention
	}
	if !l.released {
		l.release()
	}
	<-l.s.busy
	return nil
}
