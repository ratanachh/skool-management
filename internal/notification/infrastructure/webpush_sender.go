package infrastructure

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"time"

	webpush "github.com/ergochat/webpush-go/v2"
	"github.com/ratanachh/skool-management/internal/notification/domain"
	"github.com/ratanachh/skool-management/pkg/config"
	"github.com/ratanachh/skool-management/pkg/netguard"
)

// maxPushResponseBytes caps how much of a push service's answer is read (and discarded).
const maxPushResponseBytes = 4 << 10

var (
	// ErrPushEndpointNotAllowed means a stored endpoint failed the send-time allowlist check.
	ErrPushEndpointNotAllowed = errors.New("push endpoint is not on the allowlist")
	// errPushRedirect stops the client from following a redirect out of the allowlist.
	errPushRedirect = errors.New("push service answered with a redirect")
)

// WebPushSender sends RFC 8291 encrypted, VAPID signed Web Push messages (ADR-002). It is the only
// user of the Web Push library. Its HTTP client dials through pkg/netguard (no private, loopback or
// link-local address after DNS), uses no proxy, never follows a redirect and reads at most 4 KiB of
// an answer. It never logs; its errors carry neither the endpoint nor any key.
type WebPushSender struct {
	client  *http.Client
	keys    *webpush.VAPIDKeys
	subject string
}

// SenderOption changes how a WebPushSender connects. Options exist only for tests (a fake push server
// on loopback, which netguard refuses); they are code, never configuration or env (F-19e).
type SenderOption func(*senderOptions)

type senderOptions struct {
	dial      func(ctx context.Context, network string, addr string) (net.Conn, error)
	tlsConfig *tls.Config
}

// WithDialer replaces the netguard dialer. Tests only.
func WithDialer(dial func(ctx context.Context, network string, addr string) (net.Conn, error)) SenderOption {
	return func(o *senderOptions) { o.dial = dial }
}

// WithTLSConfig replaces the TLS client settings, e.g. to trust a fake server's certificate. Tests only.
func WithTLSConfig(cfg *tls.Config) SenderOption {
	return func(o *senderOptions) { o.tlsConfig = cfg }
}

// NewWebPushSender builds a sender from the environment's VAPID settings. It fails when the private key
// is unreadable or does not belong to the public key the browsers subscribed with.
func NewWebPushSender(cfg config.WebPushConfig, opts ...SenderOption) (*WebPushSender, error) {
	keys, err := webpush.DecodeLegacyVAPIDPrivateKey(cfg.VAPIDPrivateKey)
	if err != nil {
		return nil, errors.New("web push sender: the VAPID private key is invalid")
	}
	if keys.PublicKeyString() != cfg.VAPIDPublicKey {
		return nil, errors.New("web push sender: the VAPID private key does not match the public key")
	}
	if cfg.Subject == "" {
		return nil, errors.New("web push sender: the VAPID subject is empty")
	}

	options := senderOptions{}
	for _, opt := range opts {
		opt(&options)
	}
	dial := options.dial
	if dial == nil {
		dialer := &net.Dialer{Timeout: 5 * time.Second, KeepAlive: 30 * time.Second, Control: netguard.PublicOnlyControl}
		dial = dialer.DialContext
	}
	tlsConfig := options.tlsConfig
	if tlsConfig == nil {
		tlsConfig = &tls.Config{MinVersion: tls.VersionTLS12}
	}
	transport := &http.Transport{
		Proxy:                 nil, // a proxy would dial for us and bypass netguard
		DialContext:           dial,
		TLSClientConfig:       tlsConfig,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          32,
		MaxIdleConnsPerHost:   8,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   5 * time.Second,
		ResponseHeaderTimeout: 10 * time.Second,
	}
	client := &http.Client{
		Transport: transport,
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
			return errPushRedirect
		},
	}
	return &WebPushSender{client: client, keys: keys, subject: cfg.Subject}, nil
}

// Send encrypts msg for sub and posts it to the subscription's push service with TTL one day,
// Urgency normal for every type and the opaque Topic of msg. It returns the push service's status,
// or 0 and an error when there was no answer.
func (s *WebPushSender) Send(ctx context.Context, sub domain.PushSubscription, msg domain.PushMessage) (int, error) {
	if err := domain.ValidatePushEndpoint(sub.Endpoint); err != nil {
		return 0, ErrPushEndpointNotAllowed
	}
	keys, err := webpush.DecodeSubscriptionKeys(sub.Auth, sub.P256dh)
	if err != nil {
		return 0, errors.New("web push: stored subscription keys are invalid")
	}
	resp, err := webpush.SendNotification(ctx, msg.Payload, &webpush.Subscription{Endpoint: sub.Endpoint, Keys: keys}, &webpush.Options{
		HTTPClient: s.client,
		Subscriber: s.subject,
		Topic:      msg.Topic,
		TTL:        domain.PushTTLSeconds,
		Urgency:    webpush.UrgencyNormal,
		VAPIDKeys:  s.keys,
	})
	if err != nil {
		return 0, withoutURL(err)
	}
	defer func() { _ = resp.Body.Close() }()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxPushResponseBytes))
	return resp.StatusCode, nil
}

// withoutURL drops the request URL (the subscription endpoint, a capability) from a client error.
func withoutURL(err error) error {
	var urlErr *url.Error
	if errors.As(err, &urlErr) {
		return fmt.Errorf("web push request failed: %w", urlErr.Err)
	}
	return fmt.Errorf("web push request failed: %w", err)
}
