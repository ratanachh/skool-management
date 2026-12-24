package client

import (
	"context"
	"net/http"
	"net/url"

	"github.com/ratanachh/skool-management/client/web/internal/domain"
)

// Calls of the school admin's teacher mapping page over the academic service's
// /api/v1/academic/curriculum/mappings routes. Every rule (a section of another class, an archived
// subject, an unknown teacher) is the backend's; a refusal keeps its status and message for the page.

const curriculumMappingsPath = "/api/v1/academic/curriculum/mappings"

// ListClassSubjectMappings returns the school's mappings, narrowed by filter's class and section.
func (c *GatewayClient) ListClassSubjectMappings(ctx context.Context, token string, filter domain.ClassSubjectMappingFilter) ([]domain.ClassSubjectMapping, error) {
	path := curriculumMappingsPath
	query := url.Values{}
	if filter.ClassID != "" {
		query.Set("class_id", filter.ClassID)
	}
	if filter.SectionID != "" {
		query.Set("section_id", filter.SectionID)
	}
	if len(query) > 0 {
		path += "?" + query.Encode()
	}
	var mappings []domain.ClassSubjectMapping
	if err := c.callJSON(ctx, token, http.MethodGet, path, nil, &mappings, nil); err != nil {
		return nil, err
	}
	return mappings, nil
}

// CreateClassSubjectMapping maps a teacher to a class's subject via POST
// /api/v1/academic/curriculum/mappings.
func (c *GatewayClient) CreateClassSubjectMapping(ctx context.Context, token string, req domain.ClassSubjectMappingRequest) error {
	return c.callJSON(ctx, token, http.MethodPost, curriculumMappingsPath, req, nil, nil)
}

// DeleteClassSubjectMapping removes a mapping via DELETE /api/v1/academic/curriculum/mappings/:id.
func (c *GatewayClient) DeleteClassSubjectMapping(ctx context.Context, token string, id string) error {
	return c.callJSON(ctx, token, http.MethodDelete, curriculumMappingsPath+"/"+url.PathEscape(id), nil, nil, nil)
}
