// Package academicclient is the internal HTTP client other services use to read academic-service
// data they store only by ID. Today that is subject codes and names: assessment-service keeps a
// subject_id on assignments, exam schedules and results, and resolves the name at read time
// (docs/arch/adr/001-subject-names-read-time-lookup.md). Nothing is cached.
//
// Every call goes to academic-service's /api/v1/internal routes and carries a service token (see
// pkg/servicetoken) naming the calling service and the tenant; academic-service takes the school
// from that token.
package academicclient

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/ratanachh/skool-management/pkg/circuitbreaker"
	"github.com/ratanachh/skool-management/pkg/internalhttp"
	"github.com/ratanachh/skool-management/pkg/servicetoken"
)

// ErrUnavailable means academic-service couldn't be reached or kept failing: the request failed
// after its retries, or the circuit breaker is open and the call wasn't attempted.
var ErrUnavailable = internalhttp.ErrUnavailable

// MaxIDsPerCall is the most subject IDs academic-service answers in one call.
const MaxIDsPerCall = 100

// academicServiceAudience is the audience academic-service verifies service tokens against.
const academicServiceAudience = "academic-service"

// Subject is a subject's code, name and Khmer name, as academic-service sends them. NameKm is ""
// when the school has not entered one. Archived is true for an archived subject: its name still
// resolves, but a new assignment, exam paper, mark or period record must not use it (ADR-006
// section 2, FU-I3-3).
type Subject struct {
	Code     string
	Name     string
	NameKm   string
	Archived bool
}

// subjectDTO mirrors academic-service's handler.InternalSubject.
type subjectDTO struct {
	ID     string `json:"id"`
	Code   string `json:"code"`
	Name   string `json:"name"`
	NameKm string `json:"name_km"`
	// Archived is absent (false) from an academic-service older than FU-I3-3.
	Archived bool `json:"archived"`
}

// Client is a minimal HTTP client for academic-service's internal endpoints. Retries, timeouts
// and the circuit breaker come from pkg/internalhttp.
type Client struct {
	http *internalhttp.Client
}

// Option customizes a Client.
type Option = internalhttp.Option

// WithRetryDelays sets the waits between GET attempts; see internalhttp.WithRetryDelays.
func WithRetryDelays(delays ...time.Duration) Option {
	return internalhttp.WithRetryDelays(delays...)
}

// WithBreakerSettings configures the circuit breaker; see internalhttp.WithBreakerSettings.
func WithBreakerSettings(settings circuitbreaker.Settings) Option {
	return internalhttp.WithBreakerSettings(settings)
}

// NewClient builds a Client targeting academic-service's base URL (e.g.
// "http://academic-service:8083"). signer mints the service token sent with every call; with a
// nil or unconfigured signer every call fails rather than going out unauthenticated.
func NewClient(baseURL string, signer *servicetoken.Signer, opts ...Option) *Client {
	return &Client{http: internalhttp.New(academicServiceAudience, baseURL, signer, opts...)}
}

// SubjectNames returns the code, name and Khmer name of the school's subjects among ids, keyed by subject ID.
// Blank and repeated ids are dropped; with none left it makes no request and returns an empty map.
// Unknown ids are simply missing from the map. More than MaxIDsPerCall distinct ids are an error.
func (c *Client) SubjectNames(ctx context.Context, schoolID string, ids []string) (map[string]Subject, error) {
	distinct := make([]string, 0, len(ids))
	seen := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		id = strings.TrimSpace(id)
		if _, dup := seen[id]; id == "" || dup {
			continue
		}
		seen[id] = struct{}{}
		distinct = append(distinct, id)
	}
	names := make(map[string]Subject, len(distinct))
	if len(distinct) == 0 {
		return names, nil
	}
	if schoolID == "" {
		return nil, fmt.Errorf("school_id is required")
	}
	if len(distinct) > MaxIDsPerCall {
		return nil, fmt.Errorf("academic-service subject lookup: %d ids, at most %d per call", len(distinct), MaxIDsPerCall)
	}

	resp, err := c.http.Get(ctx, schoolID, "/subjects", url.Values{"ids": {strings.Join(distinct, ",")}})
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("academic-service subjects endpoint returned status %d", resp.StatusCode)
	}
	var subjects []subjectDTO
	if err := resp.DecodeData(&subjects); err != nil {
		return nil, fmt.Errorf("academic-service subject lookup failed: %w", err)
	}
	for _, s := range subjects {
		names[s.ID] = Subject{Code: s.Code, Name: s.Name, NameKm: s.NameKm, Archived: s.Archived}
	}
	return names, nil
}
