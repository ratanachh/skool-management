package client

import (
	"context"
	"net/http"
	"net/url"

	"github.com/ratanachh/skool-management/client/web/internal/domain"
)

// Calls of the school admin guardians page (INC5-10).

// ListStudentGuardians returns a student's guardians via GET /api/v1/students/:id/guardians.
func (c *GatewayClient) ListStudentGuardians(ctx context.Context, token string, studentID string) ([]domain.Guardian, error) {
	var guardians []domain.Guardian
	if err := c.callJSON(ctx, token, http.MethodGet, "/api/v1/students/"+url.PathEscape(studentID)+"/guardians", nil, &guardians, nil); err != nil {
		return nil, err
	}
	return guardians, nil
}

// ListStudentSiblings returns the pupils sharing a guardian with the student via
// GET /api/v1/students/:id/siblings.
func (c *GatewayClient) ListStudentSiblings(ctx context.Context, token string, studentID string) ([]domain.Student, error) {
	var siblings []domain.Student
	if err := c.callJSON(ctx, token, http.MethodGet, "/api/v1/students/"+url.PathEscape(studentID)+"/siblings", nil, &siblings, nil); err != nil {
		return nil, err
	}
	return siblings, nil
}

// ListGuardians returns the school's guardians via GET /api/v1/guardians, for linking one.
func (c *GatewayClient) ListGuardians(ctx context.Context, token string) ([]domain.Guardian, error) {
	var guardians []domain.Guardian
	if err := c.callJSON(ctx, token, http.MethodGet, "/api/v1/guardians", nil, &guardians, nil); err != nil {
		return nil, err
	}
	return guardians, nil
}

// CreateGuardian creates a guardian via POST /api/v1/guardians and returns it.
func (c *GatewayClient) CreateGuardian(ctx context.Context, token string, details domain.GuardianDetails) (*domain.Guardian, error) {
	var guardian domain.Guardian
	if err := c.callJSON(ctx, token, http.MethodPost, "/api/v1/guardians", details, &guardian, nil); err != nil {
		return nil, err
	}
	return &guardian, nil
}

// UpdateGuardian replaces a guardian's details via PUT /api/v1/guardians/:id.
func (c *GatewayClient) UpdateGuardian(ctx context.Context, token string, guardianID string, details domain.GuardianDetails) error {
	return c.callJSON(ctx, token, http.MethodPut, "/api/v1/guardians/"+url.PathEscape(guardianID), details, nil, nil)
}

// LinkGuardian links a guardian to a student, or changes the link, via POST /api/v1/students/:id/guardians.
func (c *GatewayClient) LinkGuardian(ctx context.Context, token string, studentID string, req domain.LinkGuardianRequest) error {
	return c.callJSON(ctx, token, http.MethodPost, "/api/v1/students/"+url.PathEscape(studentID)+"/guardians", req, nil, nil)
}

// UnlinkGuardian removes a guardian from a student via DELETE /api/v1/students/:id/guardians/:guardianId.
// A parent account of the guardian loses access to the student.
func (c *GatewayClient) UnlinkGuardian(ctx context.Context, token string, studentID string, guardianID string) error {
	return c.callJSON(ctx, token, http.MethodDelete, "/api/v1/students/"+url.PathEscape(studentID)+"/guardians/"+url.PathEscape(guardianID), nil, nil, nil)
}
