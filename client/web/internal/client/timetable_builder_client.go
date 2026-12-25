package client

import (
	"context"
	"net/http"
	"net/url"

	"github.com/ratanachh/skool-management/client/web/internal/domain"
)

// Calls of the school admin's timetable builder over the academic service's /timetable/grid and
// /timetable/slots routes. Every rule (a teacher, room or class booked twice, an archived subject, a
// period of another day) is the backend's; a refusal keeps its status and message for the page.

const (
	timetableGridPath  = "/api/v1/academic/timetable/grid"
	timetableSlotsPath = "/api/v1/academic/timetable/slots"
)

// GetTimetableGrid returns the week of filter's class (and section) in its year and term.
func (c *GatewayClient) GetTimetableGrid(ctx context.Context, token string, filter domain.TimetableGridFilter) (*domain.TimetableGrid, error) {
	query := url.Values{"class_id": {filter.ClassID}}
	if filter.SectionID != "" {
		query.Set("section_id", filter.SectionID)
	}
	if filter.YearID != "" {
		query.Set("academic_year_id", filter.YearID)
	}
	if filter.TermID != "" {
		query.Set("academic_term_id", filter.TermID)
	}
	var grid domain.TimetableGrid
	if err := c.callJSON(ctx, token, http.MethodGet, timetableGridPath+"?"+query.Encode(), nil, &grid, nil); err != nil {
		return nil, err
	}
	return &grid, nil
}

// AssignTimetableSlot books a lesson via POST /api/v1/academic/timetable/slots; with ReplacesSlotID it
// replaces that lesson in the same step.
func (c *GatewayClient) AssignTimetableSlot(ctx context.Context, token string, req domain.TimetableSlotRequest) error {
	return c.callJSON(ctx, token, http.MethodPost, timetableSlotsPath, req, nil, nil)
}

// DeleteTimetableSlot removes a lesson via DELETE /api/v1/academic/timetable/slots/:id.
func (c *GatewayClient) DeleteTimetableSlot(ctx context.Context, token string, id string) error {
	return c.callJSON(ctx, token, http.MethodDelete, timetableSlotsPath+"/"+url.PathEscape(id), nil, nil, nil)
}
