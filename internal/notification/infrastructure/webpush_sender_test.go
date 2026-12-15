package infrastructure_test

import (
	"bytes"
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"testing"

	"github.com/ratanachh/skool-management/internal/notification/domain"
	"github.com/ratanachh/skool-management/internal/notification/infrastructure"
	"github.com/ratanachh/skool-management/pkg/config"
	"github.com/ratanachh/skool-management/pkg/netguard"
)

// testVAPIDConfig returns a fresh VAPID key pair as the environment would hold it.
func testVAPIDConfig(t *testing.T) config.WebPushConfig {
	t.Helper()
	key, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return config.WebPushConfig{
		VAPIDPublicKey:  base64.RawURLEncoding.EncodeToString(key.PublicKey().Bytes()),
		VAPIDPrivateKey: base64.RawURLEncoding.EncodeToString(key.Bytes()),
		Subject:         "mailto:ops@example.test",
	}
}

// testSubscription returns a browser-like subscription on an allowlisted push host.
func testSubscription(t *testing.T, endpoint string) domain.PushSubscription {
	t.Helper()
	key, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	auth := make([]byte, 16)
	_, _ = rand.Read(auth)
	return domain.PushSubscription{
		ID: "ps-1", SchoolID: "school-a", UserID: "u-1", Endpoint: endpoint,
		P256dh: base64.RawURLEncoding.EncodeToString(key.PublicKey().Bytes()),
		Auth:   base64.RawURLEncoding.EncodeToString(auth),
	}
}

// fakePushService is a TLS push service on loopback. The sender reaches it through a test dialer,
// so the real host allowlist still runs against the subscription's endpoint.
type fakePushService struct {
	srv *httptest.Server

	mu       sync.Mutex
	requests []*http.Request
	bodies   [][]byte
	status   int
}

func newFakePushService(t *testing.T) *fakePushService {
	t.Helper()
	f := &fakePushService{status: http.StatusCreated}
	f.srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		f.mu.Lock()
		f.requests = append(f.requests, r)
		f.bodies = append(f.bodies, body)
		status := f.status
		f.mu.Unlock()
		if status == http.StatusFound {
			http.Redirect(w, r, "https://127.0.0.1/elsewhere", http.StatusFound)
			return
		}
		w.WriteHeader(status)
		_, _ = w.Write(bytes.Repeat([]byte("x"), 64<<10)) // more than the 4 KiB the sender reads
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakePushService) sender(t *testing.T, cfg config.WebPushConfig) *infrastructure.WebPushSender {
	t.Helper()
	addr := f.srv.Listener.Addr().String()
	roots := x509.NewCertPool()
	roots.AddCert(f.srv.Certificate())
	sender, err := infrastructure.NewWebPushSender(cfg,
		infrastructure.WithDialer(func(ctx context.Context, network string, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, network, addr)
		}),
		infrastructure.WithTLSConfig(&tls.Config{RootCAs: roots, ServerName: "example.com", MinVersion: tls.VersionTLS12}),
	)
	if err != nil {
		t.Fatalf("NewWebPushSender: %v", err)
	}
	return sender
}

func (f *fakePushService) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.requests)
}

// A push is encrypted (aes128gcm), VAPID signed, lives one day, has Urgency normal and the given
// opaque Topic; the answer's status comes back.
func TestWebPushSender_SendsEncryptedWithFixedHeaders(t *testing.T) {
	push := newFakePushService(t)
	cfg := testVAPIDConfig(t)
	sender := push.sender(t, cfg)
	payload := []byte(`{"type":"attendance.absent","url":"/parent/children/st1/attendance","title":"Attendance update","body":"x"}`)
	topic := domain.PushTopic([]byte("k"), "school-a", domain.EventAttendanceAbsent, "st1")

	status, err := sender.Send(context.Background(), testSubscription(t, "https://fcm.googleapis.com/fcm/send/abc"), domain.PushMessage{Payload: payload, Topic: topic})
	if err != nil || status != http.StatusCreated {
		t.Fatalf("Send = %d, %v; want 201", status, err)
	}
	req, body := push.requests[0], push.bodies[0]
	for header, want := range map[string]string{
		"Content-Encoding": "aes128gcm",
		"Ttl":              "86400",
		"Urgency":          "normal",
		"Topic":            topic,
	} {
		if got := req.Header.Get(header); got != want {
			t.Errorf("header %s = %q, want %q", header, got, want)
		}
	}
	if !regexp.MustCompile(`^[A-Za-z0-9_-]{1,32}$`).MatchString(req.Header.Get("Topic")) {
		t.Errorf("Topic %q is not a valid RFC 8030 topic", req.Header.Get("Topic"))
	}
	auth := req.Header.Get("Authorization")
	if !strings.HasPrefix(auth, "vapid t=") || !strings.Contains(auth, "k="+cfg.VAPIDPublicKey) {
		t.Errorf("Authorization = %q, want a VAPID header with the public key", auth)
	}
	if req.URL.Path != "/fcm/send/abc" || req.Host != "fcm.googleapis.com" {
		t.Errorf("request went to %s%s", req.Host, req.URL.Path)
	}
	if bytes.Contains(body, []byte("attendance")) || bytes.Contains(body, []byte("Attendance update")) {
		t.Error("the request body carries the payload in clear text")
	}
}

func TestWebPushSender_ReturnsTheServiceStatus(t *testing.T) {
	for _, status := range []int{http.StatusNotFound, http.StatusGone, http.StatusTooManyRequests, http.StatusInternalServerError} {
		push := newFakePushService(t)
		push.status = status
		got, err := push.sender(t, testVAPIDConfig(t)).Send(context.Background(),
			testSubscription(t, "https://updates.push.services.mozilla.com/wpush/v2/x"), domain.PushMessage{Payload: []byte(`{}`)})
		if err != nil || got != status {
			t.Errorf("Send with a %d answer = %d, %v", status, got, err)
		}
	}
}

// The allowlist is checked again at send time, a redirect is never followed, and errors never carry
// the endpoint.
func TestWebPushSender_RefusesWhatLeavesTheAllowlist(t *testing.T) {
	push := newFakePushService(t)
	sender := push.sender(t, testVAPIDConfig(t))
	for _, endpoint := range []string{
		"https://127.0.0.1/push",
		"https://evil.example/push",
		"http://fcm.googleapis.com/fcm/send/abc",
		"https://fcm.googleapis.com:8443/fcm/send/abc",
		"https://fcm.googleapis.com.evil.example/x",
	} {
		status, err := sender.Send(context.Background(), testSubscription(t, endpoint), domain.PushMessage{Payload: []byte(`{}`)})
		if !errors.Is(err, infrastructure.ErrPushEndpointNotAllowed) || status != 0 {
			t.Errorf("Send to %s = %d, %v; want ErrPushEndpointNotAllowed", endpoint, status, err)
		}
	}
	if push.count() != 0 {
		t.Fatalf("%d requests left the allowlist", push.count())
	}

	push.status = http.StatusFound
	endpoint := "https://fcm.googleapis.com/fcm/send/secret-capability"
	status, err := sender.Send(context.Background(), testSubscription(t, endpoint), domain.PushMessage{Payload: []byte(`{}`)})
	if err == nil || status != 0 || push.count() != 1 {
		t.Fatalf("redirect: status %d, err %v, requests %d; want an error after one request", status, err, push.count())
	}
	if strings.Contains(err.Error(), "secret-capability") || strings.Contains(err.Error(), "fcm.googleapis.com") {
		t.Errorf("error %q carries the endpoint", err)
	}
}

// Without the test dialer the sender dials through netguard, which refuses loopback and private
// addresses.
func TestWebPushSender_DialsOnlyPublicAddresses(t *testing.T) {
	sender, err := infrastructure.NewWebPushSender(testVAPIDConfig(t))
	if err != nil {
		t.Fatal(err)
	}
	for _, addr := range []string{"127.0.0.1:443", "10.0.0.8:443", "169.254.169.254:443", "[::1]:443"} {
		if err := infrastructure.DialForTest(context.Background(), sender, addr); !errors.Is(err, netguard.ErrBlockedAddress) {
			t.Errorf("dial %s = %v, want netguard.ErrBlockedAddress", addr, err)
		}
	}
}

func TestNewWebPushSender_RefusesBadKeys(t *testing.T) {
	good := testVAPIDConfig(t)
	other := testVAPIDConfig(t)
	for name, cfg := range map[string]config.WebPushConfig{
		"private key of another pair": {VAPIDPublicKey: good.VAPIDPublicKey, VAPIDPrivateKey: other.VAPIDPrivateKey, Subject: good.Subject},
		"unreadable private key":      {VAPIDPublicKey: good.VAPIDPublicKey, VAPIDPrivateKey: "!!", Subject: good.Subject},
		"no subject":                  {VAPIDPublicKey: good.VAPIDPublicKey, VAPIDPrivateKey: good.VAPIDPrivateKey},
	} {
		_, err := infrastructure.NewWebPushSender(cfg)
		if err == nil {
			t.Errorf("%s: sender built", name)
			continue
		}
		if strings.Contains(err.Error(), other.VAPIDPrivateKey) || strings.Contains(err.Error(), good.VAPIDPrivateKey) {
			t.Errorf("%s: error %q carries the private key", name, err)
		}
	}
}
