package handler_test

import (
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/ratanachh/skool-management/internal/asset/handler"
)

// One byte range is read against the file's size; anything else sends the whole file.
func TestByteRange(t *testing.T) {
	const size = 100
	tests := []struct {
		name      string
		header    string
		size      int64
		wantStart int64
		wantEnd   int64
		want      int
	}{
		{name: "closed range", header: "bytes=5-9", size: size, wantStart: 5, wantEnd: 9, want: handler.RangePartial},
		{name: "open end", header: "bytes=5-", size: size, wantStart: 5, wantEnd: 99, want: handler.RangePartial},
		{name: "suffix", header: "bytes=-5", size: size, wantStart: 95, wantEnd: 99, want: handler.RangePartial},
		{name: "suffix longer than the file", header: "bytes=-500", size: size, wantStart: 0, wantEnd: 99, want: handler.RangePartial},
		{name: "end clipped", header: "bytes=95-999", size: size, wantStart: 95, wantEnd: 99, want: handler.RangePartial},
		{name: "last byte", header: "bytes=99-99", size: size, wantStart: 99, wantEnd: 99, want: handler.RangePartial},
		{name: "start at the end", header: "bytes=100-", size: size, want: handler.RangeUnsatisfiable},
		{name: "start past the end", header: "bytes=200-300", size: size, want: handler.RangeUnsatisfiable},
		{name: "empty suffix", header: "bytes=-0", size: size, want: handler.RangeUnsatisfiable},
		{name: "first byte only", header: "bytes=0-0", size: size, want: handler.RangeIgnored},
		{name: "several ranges", header: "bytes=0-4,10-14", size: size, want: handler.RangeIgnored},
		{name: "other unit", header: "items=0-4", size: size, want: handler.RangeIgnored},
		{name: "unit in another case", header: "Bytes=0-4", size: size, want: handler.RangeIgnored},
		{name: "no dash", header: "bytes=5", size: size, want: handler.RangeIgnored},
		{name: "end before start", header: "bytes=9-5", size: size, want: handler.RangeIgnored},
		{name: "signed number", header: "bytes=+5-9", size: size, want: handler.RangeIgnored},
		{name: "spaces", header: "bytes= 5-9", size: size, want: handler.RangeIgnored},
		{name: "negative start", header: "bytes=--5", size: size, want: handler.RangeIgnored},
		{name: "overflow", header: "bytes=0-99999999999999999999", size: size, want: handler.RangeIgnored},
		{name: "empty", header: "", size: size, want: handler.RangeIgnored},
		{name: "empty file", header: "bytes=0-4", size: 0, want: handler.RangeIgnored},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			start, end, got := handler.ByteRange(tt.header, tt.size)
			if got != tt.want {
				t.Fatalf("outcome = %d, want %d", got, tt.want)
			}
			if got == handler.RangePartial && (start != tt.wantStart || end != tt.wantEnd) {
				t.Errorf("range = %d-%d, want %d-%d", start, end, tt.wantStart, tt.wantEnd)
			}
		})
	}
}

// An IPv4 address is its own key; an IPv6 address counts by its /64, which one host commonly holds.
func TestAddressKey(t *testing.T) {
	tests := []struct {
		a, b string
		same bool
	}{
		{a: "203.0.113.7", b: "203.0.113.7", same: true},
		{a: "203.0.113.7", b: "203.0.113.8", same: false},
		{a: "2001:db8:1:2::1", b: "2001:db8:1:2:ffff:ffff:ffff:ffff", same: true},
		{a: "2001:db8:1:2::1", b: "2001:db8:1:3::1", same: false},
		{a: "::ffff:203.0.113.7", b: "203.0.113.7", same: true},
	}
	for _, tt := range tests {
		if got := handler.AddressKey(tt.a) == handler.AddressKey(tt.b); got != tt.same {
			t.Errorf("%s and %s share a key: %v, want %v", tt.a, tt.b, got, tt.same)
		}
	}
}

// A pool holds a total and a share per key; a slot comes back once however often it is given back,
// and a key at zero is dropped, so the pool cannot grow.
func TestSlotPool(t *testing.T) {
	pool := handler.NewSlotPool(3, 2)
	a1, ok1 := pool.Acquire("a")
	_, ok2 := pool.Acquire("a")
	if _, ok := pool.Acquire("a"); !ok1 || !ok2 || ok {
		t.Fatalf("per key: got %v %v %v, want two and then a refusal", ok1, ok2, ok)
	}
	b1, ok := pool.Acquire("b")
	if !ok {
		t.Fatal("another key was refused below the total")
	}
	if _, ok := pool.Acquire("c"); ok {
		t.Fatal("a slot was given over the total")
	}
	a1()
	a1()
	if got := pool.InUse(); got != 2 {
		t.Fatalf("in use after giving one back twice = %d, want 2", got)
	}
	b1()
	if got := pool.Keys(); got != 1 {
		t.Errorf("keys held = %d, want 1: a key at zero is dropped", got)
	}
	if _, ok := pool.Acquire("c"); !ok {
		t.Error("a slot given back could not be taken again")
	}
}

// fileObject is a stored object's body that records how it was closed.
type fileObject struct {
	io.Reader
	closes     int
	closePanic bool
	order      *[]string
}

func (o *fileObject) Close() error {
	o.closes++
	*o.order = append(*o.order, "object")
	if o.closePanic {
		panic("close failed")
	}
	return nil
}

// A body sends at most its length, offers nothing but Read and Close, and its Close runs once: slot,
// then context, then object, also when closing the object panics.
func TestAssetBody(t *testing.T) {
	newBody := func(closePanic bool) (io.ReadCloser, *fileObject, *[]string) {
		order := &[]string{}
		object := &fileObject{Reader: strings.NewReader("0123456789-more-than-the-length"), closePanic: closePanic, order: order}
		body := handler.NewAssetBody(object, 10,
			func() { *order = append(*order, "cancel") },
			func() { *order = append(*order, "slot") })
		return body, object, order
	}

	body, object, order := newBody(false)
	if _, ok := body.(io.WriterTo); ok {
		t.Error("the body offers WriteTo, which would go round its length")
	}
	got, err := io.ReadAll(body)
	if err != nil || string(got) != "0123456789" {
		t.Errorf("body = %q, %v; want its 10 bytes", got, err)
	}
	_ = body.Close()
	_ = body.Close()
	if object.closes != 1 || strings.Join(*order, ",") != "slot,cancel,object" {
		t.Errorf("closes = %d, order %v; want one close: slot, cancel, object", object.closes, *order)
	}

	body, _, order = newBody(true)
	func() {
		defer func() { _ = recover() }()
		_ = body.Close()
	}()
	if strings.Join(*order, ",") != "slot,cancel,object" {
		t.Errorf("order when closing the object panics = %v, want slot, cancel, object", *order)
	}
	if err := body.Close(); err != nil && !errors.Is(err, io.EOF) {
		t.Errorf("second close = %v", err)
	}
	if strings.Join(*order, ",") != "slot,cancel,object" {
		t.Errorf("a second close ran again: %v", *order)
	}
}
