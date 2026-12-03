package timemachine

import (
	"context"
	"errors"
	"math"
	"runtime"
	"testing"
	"time"
)

func testLedger(t *testing.T, limit int64) *Ledger {
	t.Helper()
	l, err := newLedger(limit)
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func settles(t *testing.T, what string, got func() int64, want int64) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for got() != want {
		if time.Now().After(deadline) {
			t.Fatalf("%s: %d, want %d", what, got(), want)
		}
		runtime.GC()
		time.Sleep(time.Millisecond)
	}
}

func historyHeld(a *Account) func() int64 {
	return func() int64 {
		used, _, _ := a.snapshot()
		var n int64
		for _, k := range historyClasses {
			n += used[k]
		}
		return n
	}
}

func ledgerUsed(l *Ledger) func() int64 {
	return func() int64 { return l.Usage().Used }
}

func ledgerIntact(t *testing.T, l *Ledger, a *Account, want int64) {
	t.Helper()
	_, total, _ := a.snapshot()
	if total != want || l.Usage().Used != MeasureAllowance+want {
		t.Fatalf("account %d, ledger %d, want %d", total, l.Usage().Used, want)
	}
}

func TestMeasureAllowanceIsInsideTheLimit(t *testing.T) {
	for _, limit := range []int64{8 << 20, 64 << 20} {
		l := testLedger(t, limit)
		a := l.open()
		if u := l.Usage(); u.Used != MeasureAllowance || u.Limit != limit {
			t.Fatalf("%+v", u)
		}
		if _, err := a.Reserve(Cost{ClassRecords: limit - MeasureAllowance + 1}); !errors.Is(err, ErrLedgerFull) {
			t.Fatal("the allowance is taken from the limit, not added on top of it", err)
		}
		r, err := a.Reserve(Cost{ClassRecords: limit - MeasureAllowance})
		if err != nil {
			t.Fatal(err)
		}
		r.Commit()
		if u := l.Usage(); u.Used != limit || u.Peak != limit {
			t.Fatalf("%+v", u)
		}
	}
	for _, limit := range []int64{0, -1, MeasureAllowance} {
		if _, err := newLedger(limit); !errors.Is(err, ErrLimitSmall) {
			t.Fatal(limit, err)
		}
	}
}

func TestInvalidCostsLeaveTheLedgerUnchanged(t *testing.T) {
	l := testLedger(t, 8<<20)
	a := l.open()
	r, err := a.Reserve(Cost{ClassObjects: 100})
	if err != nil {
		t.Fatal(err)
	}
	r.Commit()
	for name, c := range map[string]Cost{
		"negative":          {ClassRecords: -1},
		"negative hidden":   {ClassRecords: 10, ClassObjects: -5},
		"overflow":          {ClassRecords: math.MaxInt64, ClassObjects: 1},
		"overflow by parts": {ClassRecords: math.MaxInt64 / 2, ClassObjects: math.MaxInt64 / 2, ClassIdentity: 2},
		"measure":           {ClassMeasure: 1},
	} {
		if _, err := a.Reserve(c); !errors.Is(err, ErrCost) {
			t.Fatal(name, err)
		}
		if err := a.Release(c); !errors.Is(err, ErrCost) {
			t.Fatal(name, err)
		}
		ledgerIntact(t, l, a, 100)
	}
	for name, c := range map[string]Cost{
		"above the limit":      {ClassRecords: 8 << 20},
		"max":                  {ClassRecords: math.MaxInt64},
		"each fits, sum not":   {ClassRecords: 4 << 20, ClassObjects: 3<<20 + 1},
		"above what is left":   {ClassRead: 7<<20 - 99},
		"release more than in": {},
	} {
		if name == "release more than in" {
			if err := a.Release(Cost{ClassObjects: 101}); !errors.Is(err, ErrCost) {
				t.Fatal(err)
			}
			if err := a.Release(Cost{ClassObjects: 50, ClassRecords: 1}); !errors.Is(err, ErrCost) {
				t.Fatal("a release is all or nothing", err)
			}
			ledgerIntact(t, l, a, 100)
			continue
		}
		if _, err := a.Reserve(c); !errors.Is(err, ErrLedgerFull) {
			t.Fatal(name, err)
		}
		ledgerIntact(t, l, a, 100)
	}
}

func TestReservationIsTransactional(t *testing.T) {
	l := testLedger(t, 8<<20)
	a := l.open()
	r, err := a.Reserve(Cost{ClassRecords: 10, ClassObjects: 20, ClassIdentity: 30})
	if err != nil {
		t.Fatal(err)
	}
	ledgerIntact(t, l, a, 60)
	r.Rollback()
	r.Rollback()
	ledgerIntact(t, l, a, 0)
	r, err = a.Reserve(Cost{ClassRecords: 10, ClassObjects: 20})
	if err != nil {
		t.Fatal(err)
	}
	r.Commit()
	r.Rollback()
	ledgerIntact(t, l, a, 30)
	if used, _, _ := a.snapshot(); used[ClassRecords] != 10 || used[ClassObjects] != 20 {
		t.Fatal(used)
	}
	if err := a.Release(Cost{ClassRecords: 10, ClassObjects: 20}); err != nil {
		t.Fatal(err)
	}
	ledgerIntact(t, l, a, 0)
	var zero Reservation
	zero.Rollback()
	zero.Commit()
}

func reserveThen(a *Account, work func()) error {
	r, err := a.Reserve(Cost{ClassWork: 4096, ClassRecords: 512})
	if err != nil {
		return err
	}
	defer r.Rollback()
	work()
	r.Commit()
	return nil
}

func TestRollbackOnPanicAndCancel(t *testing.T) {
	l := testLedger(t, 8<<20)
	a := l.open()
	func() {
		defer func() { _ = recover() }()
		_ = reserveThen(a, func() { panic("projection") })
	}()
	ledgerIntact(t, l, a, 0)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := func() error {
		r, err := a.Reserve(Cost{ClassRead: 1 << 10})
		if err != nil {
			return err
		}
		defer r.Rollback()
		if err := ctx.Err(); err != nil {
			return err
		}
		r.Commit()
		return nil
	}(); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	ledgerIntact(t, l, a, 0)
	if u := l.Usage(); u.Peak != MeasureAllowance+4096+512 {
		t.Fatal("the peak keeps the reserved high mark", u)
	}
}

func TestSessionsShareTheProcessLimit(t *testing.T) {
	l := testLedger(t, 8<<20)
	a, b := l.open(), l.open()
	ra, err := a.Reserve(Cost{ClassRecords: 5 << 20})
	if err != nil {
		t.Fatal(err)
	}
	ra.Commit()
	if _, err := b.Reserve(Cost{ClassRecords: 2<<20 + 1}); !errors.Is(err, ErrLedgerFull) {
		t.Fatal("the sum of sessions never passes the limit", err)
	}
	rb, err := b.Reserve(Cost{ClassRecords: 2 << 20})
	if err != nil {
		t.Fatal(err)
	}
	rb.Commit()
	a.close()
	a.close()
	if _, err := a.Reserve(Cost{ClassRecords: 1}); !errors.Is(err, ErrLedgerClosed) {
		t.Fatal(err)
	}
	if u := l.Usage(); u.Used != MeasureAllowance+2<<20 {
		t.Fatal("closing gives back everything the session held", u)
	}
	pending, err := b.Reserve(Cost{ClassObjects: 7})
	if err != nil {
		t.Fatal(err)
	}
	b.close()
	pending.Rollback()
	if u := l.Usage(); u.Used != MeasureAllowance {
		t.Fatal("a rollback after the close does not give back twice", u)
	}
}

func TestOnlyOneSessionClosesAtATime(t *testing.T) {
	l := testLedger(t, 8<<20)
	if err := l.beginClose(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !l.Usage().Closing {
		t.Fatal("closing is visible")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if err := l.beginClose(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal("a second close waits for the first", err)
	}
	second := make(chan error, 1)
	go func() { second <- l.beginClose(context.Background()) }()
	select {
	case err := <-second:
		t.Fatal("started before the first close ended", err)
	case <-time.After(20 * time.Millisecond):
	}
	l.endClose()
	if err := <-second; err != nil {
		t.Fatal(err)
	}
	l.endClose()
	l.endClose()
	if l.Usage().Closing {
		t.Fatal("ended")
	}
}

func TestClassNames(t *testing.T) {
	for c := ClassRecords; c <= classCount; c++ {
		if c.String() == "" {
			t.Fatal(c)
		}
	}
	if Class(200).String() != "classe desconhecida" || ClassLoss.String() != "perda" {
		t.Fatal(Class(200).String())
	}
}

func TestAwaitedCostStaysChargedPastCloseUntilCollected(t *testing.T) {
	l, err := newLedger(8 << 20)
	if err != nil {
		t.Fatal(err)
	}
	a := l.open()
	r, err := a.Reserve(Cost{ClassIdentity: 4096, ClassRecords: 1024})
	if err != nil {
		t.Fatal(err)
	}
	r.Commit()
	if err := a.await(Cost{ClassIdentity: 4097}); !errors.Is(err, ErrCost) {
		t.Fatal(err)
	}
	if err := a.await(Cost{ClassIdentity: 4096}); err != nil {
		t.Fatal(err)
	}
	if err := a.await(Cost{ClassIdentity: 1}); !errors.Is(err, ErrCost) {
		t.Fatal("awaited bytes are awaited once", err)
	}
	a.close()
	if got := l.Usage().Used; got != MeasureAllowance+4096 {
		t.Fatalf("an old step the collector has not freed stays charged after close: %d", got)
	}
	a.collected(Cost{ClassIdentity: 4096})
	a.collected(Cost{ClassIdentity: 4096})
	if got := l.Usage().Used; got != MeasureAllowance {
		t.Fatalf("collected once, given back once: %d", got)
	}
}

func TestCloseWaitsForTheCollectorOnlyWithinItsLimit(t *testing.T) {
	a := testLedger(t, 8<<20).open()
	r, err := a.Reserve(Cost{ClassIdentity: 4096})
	if err != nil {
		t.Fatal(err)
	}
	r.Commit()
	if !a.waitCollected(0, ClassIdentity) {
		t.Fatal("nothing awaited is already settled")
	}
	if err := a.await(Cost{ClassIdentity: 4096}); err != nil {
		t.Fatal(err)
	}
	began := time.Now()
	if a.waitCollected(30*time.Millisecond, ClassIdentity) {
		t.Fatal("bytes nobody collects are never settled")
	}
	if took := time.Since(began); took > time.Second {
		t.Fatalf("the wait is bounded: %v", took)
	}
	go func() {
		time.Sleep(20 * time.Millisecond)
		a.collected(Cost{ClassIdentity: 4096})
	}()
	if !a.waitCollected(5*time.Second, ClassIdentity) {
		t.Fatal("collected bytes settle the wait")
	}
}
