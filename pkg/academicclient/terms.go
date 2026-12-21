package academicclient

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Term is a term's first and last day, as academic-service sends them (both inclusive, midnight UTC).
type Term struct {
	StartDate time.Time
	EndDate   time.Time
}

// Contains reports whether the calendar day d lies within the term, both ends inclusive.
func (t Term) Contains(d time.Time) bool {
	return !d.Before(t.StartDate) && !d.After(t.EndDate)
}

// termDTO mirrors academic-service's handler.InternalTerm.
type termDTO struct {
	ID        string `json:"id"`
	StartDate string `json:"start_date"`
	EndDate   string `json:"end_date"`
}

// TermDates returns the dates of the school's terms among ids, keyed by term ID. Blank and repeated
// ids are dropped; with none left it makes no request and returns an empty map. Unknown ids and other
// schools' terms are missing from the map. More than MaxIDsPerCall distinct ids, a non-200 answer (a
// 404 from an academic-service without the route included) and a term without valid dates are errors.
func (c *Client) TermDates(ctx context.Context, schoolID string, ids []string) (map[string]Term, error) {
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
	terms := make(map[string]Term, len(distinct))
	if len(distinct) == 0 {
		return terms, nil
	}
	if schoolID == "" {
		return nil, fmt.Errorf("school_id is required")
	}
	if len(distinct) > MaxIDsPerCall {
		return nil, fmt.Errorf("academic-service term lookup: %d ids, at most %d per call", len(distinct), MaxIDsPerCall)
	}

	resp, err := c.http.Get(ctx, schoolID, "/terms", url.Values{"ids": {strings.Join(distinct, ",")}})
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("academic-service terms endpoint returned status %d", resp.StatusCode)
	}
	var dtos []termDTO
	if err := resp.DecodeData(&dtos); err != nil {
		return nil, fmt.Errorf("academic-service term lookup failed: %w", err)
	}
	for _, dto := range dtos {
		start, err := time.Parse(time.DateOnly, dto.StartDate)
		if err != nil {
			return nil, fmt.Errorf("academic-service term lookup: term %q start date: %w", dto.ID, err)
		}
		end, err := time.Parse(time.DateOnly, dto.EndDate)
		if err != nil {
			return nil, fmt.Errorf("academic-service term lookup: term %q end date: %w", dto.ID, err)
		}
		terms[dto.ID] = Term{StartDate: start, EndDate: end}
	}
	return terms, nil
}
