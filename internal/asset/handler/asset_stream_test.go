package handler_test

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/internal/asset/handler"
	"github.com/ratanachh/skool-management/pkg/storage"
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

// Every way a delivery ends gives its slot back, closes its body once and ends the body's context.
func TestFileDelivery_SlotsComeBackOnEveryPath(t *testing.T) {
	replaceBody := func(c *fiber.Ctx) error {
		err := c.Next()
		c.Response().SetBodyString("replaced")
		return err
	}
	failAfterHandler := func(c *fiber.Ctx) error {
		_ = c.Next()
		return fiber.ErrBadGateway
	}
	tests := []struct {
		name   string
		file   func(f *storedFile)
		after  fiber.Handler
		method string
		path   string
		header map[string]string
	}{
		{name: "public full read", path: publicFile},
		{name: "private full read", path: privateFile},
		{name: "private range", path: privateFile, header: map[string]string{"Range": "bytes=2-5"}},
		{name: "public HEAD", method: http.MethodHead, path: publicFile},
		{name: "private HEAD", method: http.MethodHead, path: privateFile},
		{name: "public 304", path: publicFile, header: map[string]string{"If-None-Match": `"v2-storage-etag-1"`}},
		{name: "not found", path: publicFile, file: func(f *storedFile) { f.statErr = storage.ErrObjectNotFound }},
		{name: "public too large", path: publicFile, file: func(f *storedFile) { f.data, f.size = nil, 10<<20+1 }},
		{name: "private too large", path: privateFile, file: func(f *storedFile) { f.data, f.size = nil, 10<<20+1 }},
		{name: "range not satisfiable", path: privateFile, header: map[string]string{"Range": "bytes=999-"}},
		{name: "stat fails", path: publicFile, file: func(f *storedFile) { f.statErr = errors.New("storage down") }},
		{name: "stat panics", path: publicFile, file: func(f *storedFile) { f.statPanic = true }},
		{name: "open fails", path: publicFile, file: func(f *storedFile) { f.openErr = errors.New("storage down") }},
		{name: "storage fails on the first byte", path: publicFile, file: func(f *storedFile) { f.failAt = 0 }},
		{name: "storage fails mid-file", path: privateFile, file: func(f *storedFile) { f.failAt = 5 }},
		{name: "object shorter than its stat", path: publicFile, file: func(f *storedFile) { f.short = true }},
		{name: "a later handler replaces the body", path: publicFile, after: replaceBody},
		{name: "a later handler fails", path: privateFile, after: failAfterHandler},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newStoredFile([]byte("0123456789abcdefghij"))
			if tt.file != nil {
				tt.file(f)
			}
			app, h := fileApp(f, 0, tt.after)
			method := tt.method
			if method == "" {
				method = http.MethodGet
			}
			_, _, _ = fetch(t, app, method, tt.path, tt.header)
			slotsFree(t, h, f)
			if f.closes.Load() > 1 {
				t.Errorf("body closed %d times", f.closes.Load())
			}
		})
	}
}

// A file whose limit is reached is answered 503 at once, without asking storage and without a
// file's headers; public and private files, addresses and users count apart.
func TestFileDelivery_BusyAnswers(t *testing.T) {
	tests := []struct {
		name     string
		occupy   func(h *handler.AssetHandler) func()
		path     string
		header   map[string]string
		wantBusy bool
	}{
		{name: "an address at its share", path: publicFile, header: map[string]string{"X-Real-IP": "203.0.113.7"}, wantBusy: true,
			occupy: func(h *handler.AssetHandler) func() {
				return handler.OccupySlots(h, false, "203.0.113.7", handler.PublicSlotsPerAddr)
			}},
		{name: "another address", path: publicFile, header: map[string]string{"X-Real-IP": "203.0.113.8"},
			occupy: func(h *handler.AssetHandler) func() {
				return handler.OccupySlots(h, false, "203.0.113.7", handler.PublicSlotsPerAddr)
			}},
		{name: "an IPv6 /64 at its share", path: publicFile, header: map[string]string{"X-Real-IP": "2001:db8:1:2::99"}, wantBusy: true,
			occupy: func(h *handler.AssetHandler) func() {
				return handler.OccupySlots(h, false, handler.AddressKey("2001:db8:1:2::1"), handler.PublicSlotsPerAddr)
			}},
		{name: "all public slots", path: publicFile, header: map[string]string{"X-Real-IP": "198.51.100.1"}, wantBusy: true,
			occupy: func(h *handler.AssetHandler) func() {
				var releases []func()
				for i := range handler.PublicSlots / handler.PublicSlotsPerAddr {
					releases = append(releases, handler.OccupySlots(h, false, fmt.Sprintf("10.0.0.%d", i), handler.PublicSlotsPerAddr))
				}
				return func() {
					for _, r := range releases {
						r()
					}
				}
			}},
		{name: "all public slots leave private free", path: privateFile,
			occupy: func(h *handler.AssetHandler) func() {
				var releases []func()
				for i := range handler.PublicSlots / handler.PublicSlotsPerAddr {
					releases = append(releases, handler.OccupySlots(h, false, fmt.Sprintf("10.0.0.%d", i), handler.PublicSlotsPerAddr))
				}
				return func() {
					for _, r := range releases {
						r()
					}
				}
			}},
		{name: "a user at their share", path: privateFile, header: map[string]string{"X-Test-User": "user-1"}, wantBusy: true,
			occupy: func(h *handler.AssetHandler) func() {
				return handler.OccupySlots(h, true, "user-1", handler.PrivateSlotsPerUser)
			}},
		{name: "another user", path: privateFile, header: map[string]string{"X-Test-User": "user-2"},
			occupy: func(h *handler.AssetHandler) func() {
				return handler.OccupySlots(h, true, "user-1", handler.PrivateSlotsPerUser)
			}},
		{name: "all private slots", path: privateFile, header: map[string]string{"X-Test-User": "user-99"}, wantBusy: true,
			occupy: func(h *handler.AssetHandler) func() {
				var releases []func()
				for i := range handler.PrivateSlots / handler.PrivateSlotsPerUser {
					releases = append(releases, handler.OccupySlots(h, true, fmt.Sprintf("user-%d", i), handler.PrivateSlotsPerUser))
				}
				return func() {
					for _, r := range releases {
						r()
					}
				}
			}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newStoredFile([]byte("file"))
			app, h := fileApp(f, 0, nil)
			defer tt.occupy(h)()
			resp, _, err := fetch(t, app, http.MethodGet, tt.path, tt.header)
			if err != nil {
				t.Fatal(err)
			}
			if !tt.wantBusy {
				if resp.StatusCode != http.StatusOK {
					t.Fatalf("status = %d, want 200", resp.StatusCode)
				}
				return
			}
			if resp.StatusCode != http.StatusServiceUnavailable {
				t.Fatalf("status = %d, want 503", resp.StatusCode)
			}
			for name, want := range map[string]string{"Retry-After": "5", "Cache-Control": "no-store", "X-Content-Type-Options": "nosniff", "ETag": "", "Content-Disposition": ""} {
				if got := resp.Header.Get(name); got != want {
					t.Errorf("%s = %q, want %q", name, got, want)
				}
			}
			if f.stats.Load() != 0 || f.opens.Load() != 0 {
				t.Errorf("storage asked: %d stats, %d opens; want none", f.stats.Load(), f.opens.Load())
			}
		})
	}
}

// One byte range of a private file is sent exactly; anything else sends the whole file.
func TestPrivateFileDelivery_Ranges(t *testing.T) {
	data := make([]byte, 100)
	for i := range data {
		data[i] = byte(i)
	}
	tests := []struct {
		name         string
		header       map[string]string
		wantStatus   int
		wantFrom     int
		wantTo       int // exclusive
		wantRangeHdr string
	}{
		{name: "closed", header: map[string]string{"Range": "bytes=5-9"}, wantStatus: 206, wantFrom: 5, wantTo: 10, wantRangeHdr: "bytes 5-9/100"},
		{name: "open end", header: map[string]string{"Range": "bytes=5-"}, wantStatus: 206, wantFrom: 5, wantTo: 100, wantRangeHdr: "bytes 5-99/100"},
		{name: "suffix", header: map[string]string{"Range": "bytes=-5"}, wantStatus: 206, wantFrom: 95, wantTo: 100, wantRangeHdr: "bytes 95-99/100"},
		{name: "clipped", header: map[string]string{"Range": "bytes=90-1000"}, wantStatus: 206, wantFrom: 90, wantTo: 100, wantRangeHdr: "bytes 90-99/100"},
		{name: "If-Range is the ETag", header: map[string]string{"Range": "bytes=5-9", "If-Range": `"v2-storage-etag-1"`}, wantStatus: 206, wantFrom: 5, wantTo: 10, wantRangeHdr: "bytes 5-9/100"},
		{name: "If-Range is another ETag", header: map[string]string{"Range": "bytes=5-9", "If-Range": `"v2-old"`}, wantStatus: 200, wantTo: 100},
		{name: "several ranges", header: map[string]string{"Range": "bytes=0-1,5-9"}, wantStatus: 200, wantTo: 100},
		{name: "first byte only", header: map[string]string{"Range": "bytes=0-0"}, wantStatus: 200, wantTo: 100},
		{name: "past the end", header: map[string]string{"Range": "bytes=100-"}, wantStatus: 416, wantRangeHdr: "bytes */100"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newStoredFile(data)
			app, _ := fileApp(f, 0, nil)
			resp, body, err := fetch(t, app, http.MethodGet, privateFile, tt.header)
			if err != nil {
				t.Fatal(err)
			}
			if resp.StatusCode != tt.wantStatus {
				t.Fatalf("status = %d, want %d", resp.StatusCode, tt.wantStatus)
			}
			if got := resp.Header.Get("Content-Range"); got != tt.wantRangeHdr {
				t.Errorf("Content-Range = %q, want %q", got, tt.wantRangeHdr)
			}
			if tt.wantStatus == 416 {
				if resp.Header.Get("Cache-Control") != "no-store" || resp.Header.Get("ETag") != "" {
					t.Errorf("416 carries file headers: %v", resp.Header)
				}
				return
			}
			if !bytes.Equal(body, data[tt.wantFrom:tt.wantTo]) {
				t.Errorf("body = %v, want bytes %d to %d", body, tt.wantFrom, tt.wantTo)
			}
			if got, want := resp.Header.Get("Content-Length"), fmt.Sprint(tt.wantTo-tt.wantFrom); got != want {
				t.Errorf("Content-Length = %s, want %s", got, want)
			}
		})
	}
}

// A stat that hangs holds its slot only until the stat's own limit, then gives it back.
func TestFileDelivery_HangingStatGivesItsSlotBack(t *testing.T) {
	defer handler.SetStatTimeout(200 * time.Millisecond)()
	f := newStoredFile([]byte("file"))
	f.statHangs = true
	app, h := fileApp(f, 0, nil)
	const n = 3
	statuses := make(chan int, n)
	for range n {
		go func() {
			resp, _, err := fetch(t, app, http.MethodGet, publicFile, nil)
			if err != nil {
				statuses <- 0
				return
			}
			statuses <- resp.StatusCode
		}()
	}
	deadline := time.Now().Add(2 * time.Second)
	for public, _ := handler.SlotsInUse(h); public != n; public, _ = handler.SlotsInUse(h) {
		if time.Now().After(deadline) {
			t.Fatalf("slots held during the stat = %d, want %d", public, n)
		}
		time.Sleep(5 * time.Millisecond)
	}
	for range n {
		if status := <-statuses; status != http.StatusInternalServerError {
			t.Errorf("status = %d, want 500", status)
		}
	}
	slotsFree(t, h, f)
}
