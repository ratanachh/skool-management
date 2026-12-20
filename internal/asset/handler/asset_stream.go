package handler

import (
	"context"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"
)

// How many files are sent at once, per replica. Over a limit a request is answered 503 at once: a
// slot is never waited for. Public and private files have separate pools, so the public cannot
// starve staff.
const (
	publicSlots         = 256
	publicSlotsPerAddr  = 32
	privateSlots        = 64
	privateSlotsPerUser = 8
)

var (
	// statTimeout bounds the metadata read. A slot is held during it, so it is kept short.
	statTimeout = 5 * time.Second
	// bodyTimeout bounds sending one body, after the handler has returned. It is longer than the
	// server's 60 s write limit for these routes, so the write limit decides first.
	bodyTimeout = 75 * time.Second
)

// slotPool counts the files being sent: in total and per key (an address or a user). A key is
// dropped when its count falls to zero, so the map cannot grow beyond the total.
type slotPool struct {
	mu     sync.Mutex
	total  int
	perKey int
	used   int
	byKey  map[string]int
}

func newSlotPool(total int, perKey int) *slotPool {
	return &slotPool{total: total, perKey: perKey, byKey: make(map[string]int)}
}

// acquire takes a slot for key. The release it returns gives the slot back once, however often
// it is called.
func (p *slotPool) acquire(key string) (release func(), ok bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.used >= p.total || p.byKey[key] >= p.perKey {
		return nil, false
	}
	p.used++
	p.byKey[key]++
	var once sync.Once
	return func() {
		once.Do(func() {
			p.mu.Lock()
			defer p.mu.Unlock()
			p.used--
			if p.byKey[key]--; p.byKey[key] <= 0 {
				delete(p.byKey, key)
			}
		})
	}, true
}

// inUse is how many slots are taken.
func (p *slotPool) inUse() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.used
}

// addressKey is the slot key of a client address: an IPv4 address as it is, an IPv6 address by
// its /64, which one host commonly holds whole.
func addressKey(ip string) string {
	parsed := net.ParseIP(ip)
	if parsed == nil {
		return ip
	}
	if v4 := parsed.To4(); v4 != nil {
		return v4.String()
	}
	return parsed.Mask(net.CIDRMask(64, 128)).String() + "/64"
}

// assetBody is the body of one delivered file. It has only Read and Close: a WriteTo of the stored
// object would be preferred by the server and would go round the length limit.
type assetBody struct {
	reader  io.Reader
	object  io.Closer
	cancel  context.CancelFunc
	release func()
	once    sync.Once
}

// newAssetBody reads at most length bytes of object. Close gives back the slot (release), ends the
// body's context (cancel) and closes object.
func newAssetBody(object io.ReadCloser, length int64, cancel context.CancelFunc, release func()) *assetBody {
	return &assetBody{reader: io.LimitReader(object, length), object: object, cancel: cancel, release: release}
}

func (b *assetBody) Read(p []byte) (int, error) {
	return b.reader.Read(p)
}

// Close runs once. The slot is given back first, then the context ends, then the object closes;
// each is deferred, so a panic in one does not skip the next.
func (b *assetBody) Close() (err error) {
	b.once.Do(func() {
		defer func() { err = b.object.Close() }()
		defer b.cancel()
		b.release()
	})
	return err
}

// rangeOutcome is what a Range header asks of a private file.
type rangeOutcome int

const (
	// rangeIgnored: send the whole file, 200.
	rangeIgnored rangeOutcome = iota
	// rangePartial: send bytes start to end, 206.
	rangePartial
	// rangeUnsatisfiable: 416.
	rangeUnsatisfiable
)

// byteRange reads one byte range ("a-b", "a-" or "-n") against a file of size bytes. Several
// ranges, other units, bad syntax, an empty file and the single byte 0-0 are ignored. A start past
// the end, or "-0", cannot be satisfied.
func byteRange(header string, size int64) (start int64, end int64, outcome rangeOutcome) {
	spec, ok := strings.CutPrefix(header, "bytes=")
	if !ok || size <= 0 {
		return 0, 0, rangeIgnored
	}
	first, last, ok := strings.Cut(spec, "-")
	if !ok {
		return 0, 0, rangeIgnored
	}
	switch {
	case first == "":
		n, ok := digits(last)
		if !ok {
			return 0, 0, rangeIgnored
		}
		if n == 0 {
			return 0, 0, rangeUnsatisfiable
		}
		start, end = max(size-n, 0), size-1
	default:
		a, ok := digits(first)
		if !ok {
			return 0, 0, rangeIgnored
		}
		end = size - 1
		if last != "" {
			b, ok := digits(last)
			if !ok || b < a {
				return 0, 0, rangeIgnored
			}
			end = min(b, size-1)
		}
		if a >= size {
			return 0, 0, rangeUnsatisfiable
		}
		start = a
	}
	// Storage reads 0,0 as the whole object.
	if start == 0 && end == 0 {
		return 0, 0, rangeIgnored
	}
	return start, end, rangePartial
}

// digits reads a non-negative decimal number of digits only; an overflow is not a number.
func digits(s string) (int64, bool) {
	if s == "" {
		return 0, false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return 0, false
		}
	}
	n, err := strconv.ParseInt(s, 10, 64)
	return n, err == nil
}
