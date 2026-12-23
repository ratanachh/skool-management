// Package billingclient reads subscription plan limits from billing-service's internal route
// (ADR-007). tenant-service gives a new school its plan's quota with it.
package billingclient

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"time"

	"github.com/ratanachh/skool-management/pkg/internalhttp"
	"github.com/ratanachh/skool-management/pkg/servicetoken"
)

const (
	billingServiceAudience = "billing-service"
	attemptTimeout         = 2 * time.Second
	totalTimeout           = 5 * time.Second
)

// ErrUnknownPlan means billing-service has no such plan, or no longer offers it: a school can't
// join it. Any other failure is a different error (internalhttp.ErrUnavailable when billing-service
// can't be reached), which a caller may treat as "can't tell".
var ErrUnknownPlan = errors.New("unknown or inactive subscription plan")

// PlanLimits are the quotas a plan grants a school.
type PlanLimits struct {
	MaxStudents  int   `json:"max_students"`
	MaxTeachers  int   `json:"max_teachers"`
	MaxStorageMB int64 `json:"max_storage_mb"`
}

// Client reads plan limits. Retries, timeouts and the circuit breaker come from pkg/internalhttp.
type Client struct {
	http *internalhttp.Client
}

// NewClient creates a Client for the billing-service at baseURL.
func NewClient(baseURL string, signer *servicetoken.Signer, opts ...internalhttp.Option) *Client {
	opts = append([]internalhttp.Option{internalhttp.WithTimeouts(attemptTimeout, totalTimeout)}, opts...)
	return &Client{http: internalhttp.New(billingServiceAudience, baseURL, signer, opts...)}
}

// PlanLimits returns the limits of planID, read for schoolID (the school the token names; the answer
// does not depend on it). A missing or inactive plan is ErrUnknownPlan.
func (c *Client) PlanLimits(ctx context.Context, schoolID string, planID string) (*PlanLimits, error) {
	if planID == "" {
		return nil, ErrUnknownPlan
	}
	resp, err := c.http.Get(ctx, schoolID, "/plans/"+url.PathEscape(planID)+"/limits", nil)
	if err != nil {
		return nil, fmt.Errorf("failed to read limits of plan %s: %w", planID, err)
	}
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusNotFound:
		return nil, ErrUnknownPlan
	default:
		return nil, fmt.Errorf("billing-service returned status %d for the limits of plan %s", resp.StatusCode, planID)
	}
	var limits PlanLimits
	if err := resp.DecodeData(&limits); err != nil {
		return nil, fmt.Errorf("failed to read limits of plan %s: %w", planID, err)
	}
	return &limits, nil
}
