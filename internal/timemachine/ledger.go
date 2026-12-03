package timemachine

import (
	"context"
	"errors"
	"math"
	"runtime"
	"sync"
	"time"
)

var (
	ErrLedgerFull   = errors.New("timemachine: livro de memoria sem espaco")
	ErrCost         = errors.New("timemachine: custo de memoria invalido")
	ErrLedgerClosed = errors.New("timemachine: sessao do livro encerrada")
	ErrLimitSmall   = errors.New("timemachine: limite do livro abaixo da verba de medicao")
)

const (
	collectWait  = time.Second
	collectRetry = 10 * time.Millisecond
)

const MeasureAllowance int64 = 1 << 20

type Class uint8

const (
	ClassRecords Class = iota
	ClassObjects
	ClassIdentity
	ClassRead
	ClassConsumers
	ClassWork
	ClassLoss
	ClassMeasure
	classCount
)

func (c Class) String() string {
	return [...]string{"registros", "objetos", "identidade", "leitura", "consumidores", "trabalho", "perda", "medicao", "classe desconhecida"}[min(c, classCount)]
}

type Cost [classCount]int64

func (c Cost) sum() (int64, bool) {
	var total int64
	for _, n := range c {
		if n < 0 || n > math.MaxInt64-total {
			return 0, false
		}
		total += n
	}
	return total, true
}

type LedgerUsage struct {
	Limit   int64
	Used    int64
	Peak    int64
	Closing bool
}

type Ledger struct {
	mu      sync.Mutex
	limit   int64
	used    int64
	peak    int64
	closing chan struct{}
}

var processLedger = sync.OnceValues(func() (*Ledger, error) {
	return newLedger(DefaultBudget)
})

func ProcessUsage() (LedgerUsage, error) {
	l, err := processLedger()
	if err != nil {
		return LedgerUsage{}, err
	}
	return l.Usage(), nil
}

func newLedger(limit int64) (*Ledger, error) {
	if limit <= MeasureAllowance {
		return nil, ErrLimitSmall
	}
	return &Ledger{limit: limit, used: MeasureAllowance, peak: MeasureAllowance}, nil
}

func (l *Ledger) Usage() LedgerUsage {
	l.mu.Lock()
	defer l.mu.Unlock()
	return LedgerUsage{Limit: l.limit, Used: l.used, Peak: l.peak, Closing: l.closing != nil}
}

func (l *Ledger) open() *Account {
	return &Account{ledger: l}
}

func (l *Ledger) beginClose(ctx context.Context) error {
	for {
		l.mu.Lock()
		if l.closing == nil {
			l.closing = make(chan struct{})
			l.mu.Unlock()
			return nil
		}
		wait := l.closing
		l.mu.Unlock()
		select {
		case <-wait:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

func (l *Ledger) endClose() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closing != nil {
		close(l.closing)
		l.closing = nil
	}
}

type Account struct {
	ledger   *Ledger
	used     Cost
	total    int64
	peak     int64
	closed   bool
	awaiting Cost
}

type Reservation struct {
	account *Account
	cost    Cost
}

func (a *Account) Reserve(c Cost) (Reservation, error) {
	n, ok := c.sum()
	if !ok || c[ClassMeasure] != 0 {
		return Reservation{}, ErrCost
	}
	l := a.ledger
	l.mu.Lock()
	defer l.mu.Unlock()
	if a.closed {
		return Reservation{}, ErrLedgerClosed
	}
	if n > l.limit-l.used {
		return Reservation{}, ErrLedgerFull
	}
	for k, v := range c {
		a.used[k] += v
	}
	a.total += n
	a.peak = max(a.peak, a.total)
	l.used += n
	l.peak = max(l.peak, l.used)
	return Reservation{account: a, cost: c}, nil
}

func (r *Reservation) Commit() {
	r.account = nil
}

func (r *Reservation) Rollback() {
	a := r.account
	if a == nil {
		return
	}
	r.account = nil
	a.ledger.mu.Lock()
	defer a.ledger.mu.Unlock()
	if !a.closed {
		a.give(r.cost)
	}
}

func (a *Account) give(c Cost) {
	n, _ := c.sum()
	for k, v := range c {
		a.used[k] -= v
	}
	a.total -= n
	a.ledger.used -= n
}

func (a *Account) Release(c Cost) error {
	if _, ok := c.sum(); !ok {
		return ErrCost
	}
	a.ledger.mu.Lock()
	defer a.ledger.mu.Unlock()
	for k, v := range c {
		if v > a.used[k]-a.awaiting[k] {
			return ErrCost
		}
	}
	a.give(c)
	return nil
}

const cleanupCost = 64

var historyClasses = []Class{ClassRecords, ClassObjects, ClassIdentity, ClassRead, ClassLoss}

type held struct {
	account *Account
	amount  int64
	class   Class
}

func releaseHeld(h held) {
	var c Cost
	c[h.class] = h.amount
	h.account.collected(c)
}

func hold[T any](a *Account, p *T, class Class, amount int64) error {
	if class >= ClassMeasure {
		return ErrCost
	}
	var c Cost
	c[class] = amount
	if err := a.await(c); err != nil {
		return err
	}
	runtime.AddCleanup(p, releaseHeld, held{a, amount, class})
	return nil
}

func (a *Account) close() {
	a.ledger.mu.Lock()
	defer a.ledger.mu.Unlock()
	if a.closed {
		return
	}
	var free Cost
	for k := range a.used {
		free[k] = a.used[k] - a.awaiting[k]
	}
	a.give(free)
	a.closed = true
}

func (a *Account) await(c Cost) error {
	if _, ok := c.sum(); !ok {
		return ErrCost
	}
	a.ledger.mu.Lock()
	defer a.ledger.mu.Unlock()
	for k, v := range c {
		if v > a.used[k]-a.awaiting[k] {
			return ErrCost
		}
	}
	for k, v := range c {
		a.awaiting[k] += v
	}
	return nil
}

func (a *Account) collected(c Cost) {
	a.ledger.mu.Lock()
	defer a.ledger.mu.Unlock()
	for k, v := range c {
		v = min(v, a.awaiting[k])
		a.awaiting[k] -= v
		c[k] = v
	}
	a.give(c)
}

func (a *Account) settled(classes ...Class) bool {
	a.ledger.mu.Lock()
	defer a.ledger.mu.Unlock()
	for _, k := range classes {
		if a.awaiting[k] != 0 {
			return false
		}
	}
	return true
}

func (a *Account) waitCollected(limit time.Duration, classes ...Class) bool {
	deadline := time.Now().Add(limit)
	for !a.settled(classes...) {
		if time.Now().After(deadline) {
			return false
		}
		runtime.GC()
		time.Sleep(collectRetry)
	}
	return true
}

func (a *Account) snapshot() (Cost, int64, int64) {
	a.ledger.mu.Lock()
	defer a.ledger.mu.Unlock()
	return a.used, a.total, a.peak
}
