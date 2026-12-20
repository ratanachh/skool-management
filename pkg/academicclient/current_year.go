package academicclient

import (
	"context"
	"errors"
	"fmt"
	"net/http"
)

// CurrentYear is a school's current academic year, dates as YYYY-MM-DD.
type CurrentYear struct {
	Exists    bool   `json:"exists"`
	StartDate string `json:"start_date"`
	EndDate   string `json:"end_date"`
}

// ErrNoCurrentYear means academic-service answered that the school has no current academic year: an
// answer, unlike a failure to reach it.
var ErrNoCurrentYear = errors.New("the school has no current academic year")

// CurrentYear returns schoolID's current academic year, ErrNoCurrentYear when academic-service answers
// that there is none. Every other failure, a 404 included (an academic-service without the route), is
// an error the caller must not read as "no limit" or as "no year".
func (c *Client) CurrentYear(ctx context.Context, schoolID string) (*CurrentYear, error) {
	if schoolID == "" {
		return nil, fmt.Errorf("school_id is required")
	}
	resp, err := c.http.Get(ctx, schoolID, "/academic-years/current", nil)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("academic-service current-year endpoint returned status %d", resp.StatusCode)
	}
	var year CurrentYear
	if err := resp.DecodeData(&year); err != nil {
		return nil, fmt.Errorf("academic-service current-year lookup failed: %w", err)
	}
	if !year.Exists {
		return nil, ErrNoCurrentYear
	}
	if year.StartDate == "" || year.EndDate == "" {
		return nil, fmt.Errorf("academic-service current-year lookup answered without dates")
	}
	return &year, nil
}
