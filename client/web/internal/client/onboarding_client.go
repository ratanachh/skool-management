package client

import (
	"context"
	"net/http"
	"net/url"
	"strings"

	"github.com/ratanachh/skool-management/client/web/internal/domain"
)

// CreateAcademicYear registers an academic year session via POST /api/v1/academic/years.
func (c *GatewayClient) CreateAcademicYear(ctx context.Context, token string, req domain.CreateAcademicYearRequest) (*domain.AcademicYear, error) {
	var year domain.AcademicYear
	if err := c.callJSON(ctx, token, http.MethodPost, "/api/v1/academic/years", req, &year, nil); err != nil {
		return nil, err
	}
	return &year, nil
}

// UpdateAcademicYear replaces a year's name and dates via PUT /api/v1/academic/years/:id.
func (c *GatewayClient) UpdateAcademicYear(ctx context.Context, token string, yearID string, req domain.UpdateAcademicYearRequest) (*domain.AcademicYear, error) {
	var year domain.AcademicYear
	path := "/api/v1/academic/years/" + url.PathEscape(yearID)
	if err := c.callJSON(ctx, token, http.MethodPut, path, req, &year, nil); err != nil {
		return nil, err
	}
	return &year, nil
}

// SetActiveAcademicYear activates an academic year via POST /api/v1/academic/years/:id/set-active.
func (c *GatewayClient) SetActiveAcademicYear(ctx context.Context, token string, yearID string) error {
	path := "/api/v1/academic/years/" + url.PathEscape(yearID) + "/set-active"
	return c.callJSON(ctx, token, http.MethodPost, path, nil, nil, nil)
}

// CreateAcademicTerm creates an academic term via POST /api/v1/academic/terms.
func (c *GatewayClient) CreateAcademicTerm(ctx context.Context, token string, req domain.CreateAcademicTermRequest) (*domain.AcademicTerm, error) {
	var term domain.AcademicTerm
	if err := c.callJSON(ctx, token, http.MethodPost, "/api/v1/academic/terms", req, &term, nil); err != nil {
		return nil, err
	}
	return &term, nil
}

// CompleteOnboardingStep advances or records a completed onboarding step via POST /api/v1/tenants/:id/onboarding.
// Drops the school's cached public data on success so changes to status and onboarding_step are visible immediately.
func (c *GatewayClient) CompleteOnboardingStep(ctx context.Context, token string, tenantID string, step int) (*domain.SchoolTenant, error) {
	var school domain.SchoolTenant
	body := domain.CompleteOnboardingStepRequest{Step: step}
	path := "/api/v1/tenants/" + url.PathEscape(tenantID) + "/onboarding"
	if err := c.callJSON(ctx, token, http.MethodPost, path, body, &school, nil); err != nil {
		return nil, err
	}
	if school.Subdomain != "" {
		c.tenantCache.Delete(strings.ToLower(school.Subdomain))
	}
	return &school, nil
}
