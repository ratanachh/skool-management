// Package internalhttp is the client services use to call each other's /api/v1/internal routes.
// Every call carries a service token (see pkg/servicetoken) naming the calling service and the
// tenant, and is bounded per attempt and overall. GETs are retried on transient failures, and a
// circuit breaker fails calls fast while the other service is down, so a failing dependency can't
// make every request wait out the timeouts and retries.
package internalhttp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/ratanachh/skool-management/pkg/apperr"
	"github.com/ratanachh/skool-management/pkg/circuitbreaker"
	"github.com/ratanachh/skool-management/pkg/logger"
	"github.com/ratanachh/skool-management/pkg/servicetoken"
	"go.uber.org/zap"
)

// ErrUnavailable means the service couldn't be reached or kept failing: the call failed after its
// retries, or the circuit breaker is open and it wasn't attempted. Its message is safe for clients;
// the detail is in the wrapped error.
var ErrUnavailable = apperr.New("a required service is temporarily unavailable, please try again")

const (
	internalPrefix = "/api/v1/internal"

	// Together these stay under the API gateway's proxy timeout (12s by default), so a caller gets
	// this client's error rather than the gateway giving up first.
	defaultAttemptTimeout = 5 * time.Second
	defaultTotalTimeout   = 10 * time.Second

	maxResponseSize = 64 << 20
)

// defaultRetryDelays are the waits before the second and third attempts of a GET, before jitter.
var defaultRetryDelays = []time.Duration{100 * time.Millisecond, 400 * time.Millisecond}

// Client calls one service's internal routes. It is safe for concurrent use.
type Client struct {
	audience       string
	baseURL        string
	signer         *servicetoken.Signer
	httpClient     *http.Client
	breaker        *circuitbreaker.Breaker
	retryDelays    []time.Duration
	attemptTimeout time.Duration
	totalTimeout   time.Duration
}

// Option customizes a Client.
type Option func(*Client)

// WithRetryDelays sets the waits between GET attempts; its length is the number of retries. No
// delays disables retrying.
func WithRetryDelays(delays ...time.Duration) Option {
	return func(c *Client) { c.retryDelays = delays }
}

// WithBreakerSettings configures the circuit breaker (defaults: open after 5 consecutive failed
// calls, try again after 30s).
func WithBreakerSettings(settings circuitbreaker.Settings) Option {
	return func(c *Client) {
		if settings.Name == "" {
			settings.Name = c.audience
		}
		c.breaker = circuitbreaker.New(settings)
	}
}

// WithTimeouts bounds each attempt and the whole call, including retries and their waits.
func WithTimeouts(attempt time.Duration, total time.Duration) Option {
	return func(c *Client) {
		c.attemptTimeout = attempt
		c.totalTimeout = total
	}
}

// New builds a Client for the service named audience (e.g. "member-service") at baseURL. signer
// mints the token sent with every call; with a nil or unconfigured signer every call fails rather
// than going out unauthenticated.
func New(audience string, baseURL string, signer *servicetoken.Signer, opts ...Option) *Client {
	c := &Client{
		audience:       audience,
		baseURL:        strings.TrimRight(baseURL, "/"),
		signer:         signer,
		httpClient:     &http.Client{}, // Timeouts come from each attempt's context.
		retryDelays:    defaultRetryDelays,
		attemptTimeout: defaultAttemptTimeout,
		totalTimeout:   defaultTotalTimeout,
		breaker: circuitbreaker.New(circuitbreaker.Settings{
			Name: audience,
			OnStateChange: func(name string, from circuitbreaker.State, to circuitbreaker.State) {
				logger.Warn("Internal service circuit breaker changed state",
					zap.String("service", name), zap.String("from", from.String()), zap.String("to", to.String()))
			},
		}),
	}
	for _, opt := range opts {
		opt(c)
	}
	return c
}

// Response is a completed call. The body is read before the call returns, within its deadline.
type Response struct {
	StatusCode int
	Body       []byte
}

// DecodeData decodes the standard API envelope's data into out. A body that says it failed is an
// error, and out may be nil to only check that.
func (r *Response) DecodeData(out any) error {
	var envelope struct {
		Success bool            `json:"success"`
		Data    json.RawMessage `json:"data"`
		Error   string          `json:"error"`
	}
	if err := json.Unmarshal(r.Body, &envelope); err != nil {
		return fmt.Errorf("failed to decode response: %w", err)
	}
	if !envelope.Success {
		return fmt.Errorf("service reported a failure: %s", envelope.Error)
	}
	if out == nil || len(envelope.Data) == 0 {
		return nil
	}
	if err := json.Unmarshal(envelope.Data, out); err != nil {
		return fmt.Errorf("failed to decode response data: %w", err)
	}
	return nil
}

// Get calls an internal path (e.g. "/students") for tenantID. A network error, a 5xx or a 429 is
// retried, and if it persists the error wraps ErrUnavailable. Any other status, a 4xx included, is
// an answer returned for the caller to interpret.
func (c *Client) Get(ctx context.Context, tenantID string, path string, query url.Values) (*Response, error) {
	token, err := c.sign(tenantID)
	if err != nil {
		return nil, err
	}
	endpoint := c.baseURL + internalPrefix + path
	if len(query) > 0 {
		endpoint += "?" + query.Encode()
	}

	done, err := c.breaker.Allow()
	if err != nil {
		return nil, fmt.Errorf("%w: not calling %s%s: %w", ErrUnavailable, c.audience, path, err)
	}
	callCtx, cancel := context.WithTimeout(ctx, c.totalTimeout)
	defer cancel()

	resp, err := c.getWithRetries(callCtx, endpoint, token)
	if err != nil {
		// The caller giving up says nothing about the service's health; running out of this
		// client's own time budget does.
		done(ctx.Err() != nil)
		return nil, fmt.Errorf("%w: call to %s%s failed: %w", ErrUnavailable, c.audience, path, err)
	}
	if isTransientStatus(resp.StatusCode) {
		done(false)
		return nil, fmt.Errorf("%w: %s%s returned status %d", ErrUnavailable, c.audience, path, resp.StatusCode)
	}
	done(true)
	return resp, nil
}

func (c *Client) getWithRetries(ctx context.Context, endpoint string, token string) (*Response, error) {
	for attempt := 0; ; attempt++ {
		resp, err := c.attempt(ctx, http.MethodGet, endpoint, token, nil)

		retryable := (err != nil && ctx.Err() == nil) || (err == nil && isTransientStatus(resp.StatusCode))
		if !retryable || attempt >= len(c.retryDelays) {
			return resp, err
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(withJitter(c.retryDelays[attempt])):
		}
	}
}

// Post calls an internal path for tenantID with body encoded as JSON. It isn't retried, because the
// call changes data. A network error wraps ErrUnavailable; any status is returned to the caller.
func (c *Client) Post(ctx context.Context, tenantID string, path string, body any) (*Response, error) {
	token, err := c.sign(tenantID)
	if err != nil {
		return nil, err
	}
	encoded, err := json.Marshal(body)
	if err != nil {
		return nil, fmt.Errorf("failed to encode request to %s%s: %w", c.audience, path, err)
	}

	done, err := c.breaker.Allow()
	if err != nil {
		return nil, fmt.Errorf("%w: not calling %s%s: %w", ErrUnavailable, c.audience, path, err)
	}
	callCtx, cancel := context.WithTimeout(ctx, c.totalTimeout)
	defer cancel()

	resp, err := c.attempt(callCtx, http.MethodPost, c.baseURL+internalPrefix+path, token, encoded)
	if err != nil {
		done(ctx.Err() != nil)
		return nil, fmt.Errorf("%w: call to %s%s failed: %w", ErrUnavailable, c.audience, path, err)
	}
	done(!isTransientStatus(resp.StatusCode))
	return resp, nil
}

func (c *Client) sign(tenantID string) (string, error) {
	token, err := c.signer.Sign(c.audience, tenantID)
	if err != nil {
		return "", fmt.Errorf("failed to authenticate call to %s: %w", c.audience, err)
	}
	return token, nil
}

// attempt makes one request and reads its whole body within the attempt's deadline.
func (c *Client) attempt(ctx context.Context, method string, endpoint string, token string, body []byte) (*Response, error) {
	ctx, cancel := context.WithTimeout(ctx, c.attemptTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, method, endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("failed to build request: %w", err)
	}
	req.Header.Set(servicetoken.Header, token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	data, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseSize+1))
	if err != nil {
		return nil, fmt.Errorf("failed to read response: %w", err)
	}
	if len(data) > maxResponseSize {
		return nil, errors.New("response is too large")
	}
	return &Response{StatusCode: resp.StatusCode, Body: data}, nil
}

func isTransientStatus(status int) bool {
	return status >= http.StatusInternalServerError || status == http.StatusTooManyRequests
}

// withJitter spreads retries by up to a quarter of delay, so callers that failed together don't all
// come back together.
func withJitter(delay time.Duration) time.Duration {
	if delay <= 0 {
		return delay
	}
	return delay + rand.N(delay/4+1)
}
