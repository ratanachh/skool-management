package client

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/ratanachh/skool-management/client/web/internal/domain"
)

const (
	eventsPath       = "/api/v1/events"
	calendarFeedPath = eventsPath + "/calendar.ics"

	// calendarFeedMaxBytes caps the feed the web client relays: a school's calendar is a few KB.
	calendarFeedMaxBytes = 4 << 20
)

// ListEvents returns the events the signed-in user may read that overlap [from, to], via
// GET /api/v1/events. The notification service decides the audience and school from the token.
func (c *GatewayClient) ListEvents(ctx context.Context, token string, from time.Time, to time.Time) ([]domain.CalendarEvent, error) {
	query := url.Values{}
	query.Set("start_date", from.UTC().Format(time.RFC3339))
	query.Set("end_date", to.UTC().Format(time.RFC3339))
	var events []domain.CalendarEvent
	if err := c.callJSON(ctx, token, http.MethodGet, eventsPath+"?"+query.Encode(), nil, &events, nil); err != nil {
		return nil, err
	}
	return events, nil
}

// GetEvent returns one event the signed-in user may read via GET /api/v1/events/{id}.
func (c *GatewayClient) GetEvent(ctx context.Context, token string, id string) (*domain.CalendarEvent, error) {
	var event domain.CalendarEvent
	if err := c.callJSON(ctx, token, http.MethodGet, eventsPath+"/"+url.PathEscape(id), nil, &event, nil); err != nil {
		return nil, err
	}
	return &event, nil
}

// CreateEvent adds an event (school admin only) via POST /api/v1/events.
func (c *GatewayClient) CreateEvent(ctx context.Context, token string, req domain.SaveEventRequest) error {
	return c.callJSON(ctx, token, http.MethodPost, eventsPath, req, nil, nil)
}

// UpdateEvent changes an event (school admin only) via PUT /api/v1/events/{id}.
func (c *GatewayClient) UpdateEvent(ctx context.Context, token string, id string, req domain.SaveEventRequest) error {
	return c.callJSON(ctx, token, http.MethodPut, eventsPath+"/"+url.PathEscape(id), req, nil, nil)
}

// DeleteEvent deletes an event (school admin only) via DELETE /api/v1/events/{id}.
func (c *GatewayClient) DeleteEvent(ctx context.Context, token string, id string) error {
	return c.callJSON(ctx, token, http.MethodDelete, eventsPath+"/"+url.PathEscape(id), nil, nil, nil)
}

// CalendarFeed returns the iCalendar feed of the signed-in user's own events and school via
// GET /api/v1/events/calendar.ics. It sends no school or audience: both come from the token.
func (c *GatewayClient) CalendarFeed(ctx context.Context, token string) ([]byte, error) {
	reqCtx, cancel := context.WithTimeout(ctx, adminRequestTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, c.gatewayBaseURL()+calendarFeedPath, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create request for %s: %w", calendarFeedPath, err)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+strings.TrimPrefix(token, "Bearer "))
	}
	req.Header.Set("Accept", "text/calendar")
	resp, err := c.Do(req)
	if err != nil {
		return nil, fmt.Errorf("gateway call to %s failed: %w", calendarFeedPath, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, &APIError{Status: resp.StatusCode}
	}
	if !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/calendar") {
		return nil, fmt.Errorf("%s answered %q, not a calendar", calendarFeedPath, resp.Header.Get("Content-Type"))
	}
	feed, err := io.ReadAll(io.LimitReader(resp.Body, calendarFeedMaxBytes+1))
	if err != nil {
		return nil, fmt.Errorf("failed to read %s: %w", calendarFeedPath, err)
	}
	if len(feed) > calendarFeedMaxBytes {
		return nil, fmt.Errorf("%s is larger than %d bytes", calendarFeedPath, calendarFeedMaxBytes)
	}
	return feed, nil
}
