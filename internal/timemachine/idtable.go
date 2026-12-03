package timemachine

import (
	"errors"
	"math"
	"unsafe"
)

var (
	errProbe     = errors.New("timemachine: sonda da tabela de identidade alem do limite")
	errTableFull = errors.New("timemachine: tabela de identidade no ultimo degrau")
)

const (
	firstStep  = 256
	lastStep   = 1 << 20
	probeLimit = 64
)

const (
	entryEmpty uint8 = iota
	entryLive
	entryDead
)

type tableEntry struct {
	hash  uint64
	ref   int32
	state uint8
}

var entryCost = int64(unsafe.Sizeof(tableEntry{}))

func stepCost(capacity int) (int64, bool) {
	if capacity <= 0 || capacity > lastStep || int64(capacity) > math.MaxInt64/entryCost {
		return 0, false
	}
	return int64(capacity)*entryCost + cleanupCost, true
}

type idTable struct {
	entries    []tableEntry
	live       int
	dead       int
	hash       func(string) uint64
	match      func(ref int32, uid string) bool
	collisions uint64
}

func (t *idTable) capacity() int { return len(t.entries) }

func (t *idTable) lookup(uid string) (int32, bool) {
	if len(t.entries) == 0 {
		return 0, false
	}
	h := t.hash(uid)
	mask := uint64(len(t.entries) - 1)
	for i := uint64(0); i < probeLimit; i++ {
		e := &t.entries[(h+i)&mask]
		switch {
		case e.state == entryEmpty:
			return 0, false
		case e.state == entryLive && e.hash == h && t.match(e.ref, uid):
			return e.ref, true
		}
	}
	return 0, false
}

func (t *idTable) next(probed bool) (int, bool) {
	n := t.capacity()
	switch {
	case n == 0:
		return firstStep, true
	case n >= lastStep:
		return 0, false
	case !probed && t.live*4 < n:
		return n, true
	}
	return n * 2, true
}

func (t *idTable) crowded() bool {
	n := t.capacity()
	return n == 0 || (t.live+t.dead+1)*2 > n
}

func (t *idTable) insert(uid string, ref int32) error {
	if t.crowded() {
		return errTableFull
	}
	h := t.hash(uid)
	mask := uint64(len(t.entries) - 1)
	for i := uint64(0); i < probeLimit; i++ {
		e := &t.entries[(h+i)&mask]
		if e.state != entryLive {
			if e.state == entryDead {
				t.dead--
			}
			*e = tableEntry{hash: h, ref: ref, state: entryLive}
			t.live++
			return nil
		}
	}
	t.collisions = min(t.collisions+1, math.MaxUint64-1)
	return errProbe
}

func (t *idTable) remove(uid string) bool {
	if len(t.entries) == 0 {
		return false
	}
	h := t.hash(uid)
	mask := uint64(len(t.entries) - 1)
	for i := uint64(0); i < probeLimit; i++ {
		e := &t.entries[(h+i)&mask]
		switch {
		case e.state == entryEmpty:
			return false
		case e.state == entryLive && e.hash == h && t.match(e.ref, uid):
			e.state = entryDead
			t.live--
			t.dead++
			return true
		}
	}
	return false
}

func place(entries []tableEntry, e tableEntry) bool {
	mask := uint64(len(entries) - 1)
	for i := uint64(0); i < probeLimit; i++ {
		slot := &entries[(e.hash+i)&mask]
		if slot.state == entryEmpty {
			*slot = e
			return true
		}
	}
	return false
}

func (t *idTable) rehash(entries []tableEntry) bool {
	live := 0
	for _, e := range t.entries {
		if e.state != entryLive {
			continue
		}
		if !place(entries, e) {
			t.collisions = min(t.collisions+1, math.MaxUint64-1)
			return false
		}
		live++
	}
	t.entries, t.live, t.dead = entries, live, 0
	return true
}

var tableProbe = func() {}

func (t *idTable) grow(a *Account, probed bool) error {
	capacity, ok := t.next(probed)
	for ok {
		cost, valid := stepCost(capacity)
		if !valid {
			return errTableFull
		}
		r, err := a.Reserve(Cost{ClassIdentity: cost})
		if err != nil {
			return err
		}
		entries := make([]tableEntry, capacity)
		r.Commit()
		if err := hold(a, &entries[0], ClassIdentity, cost); err != nil {
			return err
		}
		tableProbe()
		placed := t.rehash(entries)
		tableProbe()
		if placed {
			return nil
		}
		capacity, ok = capacity*2, capacity < lastStep
	}
	return errTableFull
}

func (t *idTable) admit(a *Account, uid string, ref int32) error {
	for {
		err := t.insert(uid, ref)
		if err == nil {
			return nil
		}
		if err := t.grow(a, errors.Is(err, errProbe)); err != nil {
			return err
		}
	}
}
