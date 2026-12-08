package handler

import (
	"context"
	"io"
	"time"
)

// NewAssetBody is newAssetBody.
func NewAssetBody(object io.ReadCloser, length int64, cancel context.CancelFunc, release func()) io.ReadCloser {
	return newAssetBody(object, length, cancel, release)
}

// Range outcomes of ByteRange.
const (
	RangeIgnored       = int(rangeIgnored)
	RangePartial       = int(rangePartial)
	RangeUnsatisfiable = int(rangeUnsatisfiable)
)

// ByteRange is byteRange.
func ByteRange(header string, size int64) (start int64, end int64, outcome int) {
	start, end, o := byteRange(header, size)
	return start, end, int(o)
}

// AddressKey is addressKey.
func AddressKey(ip string) string { return addressKey(ip) }

// SlotPool is a slotPool for tests.
type SlotPool struct{ p *slotPool }

// NewSlotPool is newSlotPool.
func NewSlotPool(total int, perKey int) SlotPool { return SlotPool{newSlotPool(total, perKey)} }

// Acquire is acquire.
func (s SlotPool) Acquire(key string) (func(), bool) { return s.p.acquire(key) }

// InUse is inUse.
func (s SlotPool) InUse() int { return s.p.inUse() }

// Keys is how many keys the pool holds.
func (s SlotPool) Keys() int {
	s.p.mu.Lock()
	defer s.p.mu.Unlock()
	return len(s.p.byKey)
}

// SlotsInUse is how many public and private slots h holds.
func SlotsInUse(h *AssetHandler) (public int, private int) {
	return h.public.inUse(), h.private.inUse()
}

// OccupySlots takes n slots of h for key, public or private, and returns how to give them back.
func OccupySlots(h *AssetHandler, private bool, key string, n int) (release func()) {
	pool := h.public
	if private {
		pool = h.private
	}
	var releases []func()
	for range n {
		r, ok := pool.acquire(key)
		if !ok {
			break
		}
		releases = append(releases, r)
	}
	return func() {
		for _, r := range releases {
			r()
		}
	}
}

// Delivery limits.
const (
	PublicSlots         = publicSlots
	PublicSlotsPerAddr  = publicSlotsPerAddr
	PrivateSlots        = privateSlots
	PrivateSlotsPerUser = privateSlotsPerUser
)

// SetStatTimeout shortens the metadata read's limit for a test, and returns its undo.
func SetStatTimeout(d time.Duration) (restore func()) {
	before := statTimeout
	statTimeout = d
	return func() { statTimeout = before }
}
