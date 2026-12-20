package academicclient

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
)

// Grant sources, as academic-service reports them.
const (
	GrantSourceMapping     = "mapping"
	GrantSourceTimetable   = "timetable"
	GrantSourceHeadTeacher = "head_teacher"
)

// TeacherGrant is one thing a teacher may act on: a subject in a class section (SectionID "" means
// every section of the class), or, for a head teacher, a section with no subject.
type TeacherGrant struct {
	ClassID   string `json:"class_id"`
	SectionID string `json:"section_id"`
	SubjectID string `json:"subject_id"`
	Source    string `json:"source"`
}

// ClassSubject is a subject a teacher holds for a whole class (every section).
type ClassSubject struct {
	ClassID   string `json:"class_id"`
	SubjectID string `json:"subject_id"`
}

// TeacherScope is a platform user's teaching grants in one school (docs/arch/adr/004-teacher-scope.md).
// StaffID is "" when the user has no staff row in the school; Grants and ClassWide are then empty.
type TeacherScope struct {
	StaffID   string         `json:"staff_id"`
	Grants    []TeacherGrant `json:"grants"`
	ClassWide []ClassSubject `json:"class_wide"`
}

// TeacherScope returns what the platform user userID may teach in schoolID. userID must come from a
// verified token. Unlike SubjectNames there is no degrade and no cache: the answer authorizes
// writes, so every failure (unreachable, a non-200 status, a body that does not decode) is returned
// as an error and the caller must deny the request.
func (c *Client) TeacherScope(ctx context.Context, schoolID string, userID string) (*TeacherScope, error) {
	if schoolID == "" || userID == "" {
		return nil, fmt.Errorf("school_id and user_id are required")
	}

	resp, err := c.http.Get(ctx, schoolID, "/teachers/by-user/"+url.PathEscape(userID)+"/assignments", nil)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("academic-service teacher-scope endpoint returned status %d", resp.StatusCode)
	}

	var scope TeacherScope
	if err := resp.DecodeData(&scope); err != nil {
		return nil, fmt.Errorf("academic-service teacher-scope lookup failed: %w", err)
	}
	return &scope, nil
}

// PeriodSlot is one timetable slot of a period. TeacherID is "" when nobody is assigned.
type PeriodSlot struct {
	TeacherID string `json:"teacher_id"`
}

// PeriodSlots says who teaches a period in a class section on a date. PeriodExists is false for an
// unknown period and for another school's; empty Slots means the period is free there.
type PeriodSlots struct {
	PeriodExists bool         `json:"period_exists"`
	Slots        []PeriodSlot `json:"slots"`
}

// Reasons academic-service gives when it cannot decide whose lesson a period is (409).
const (
	PeriodNoCurrentYear       = "no_current_year"
	PeriodDateOutsideTerms    = "date_outside_terms"
	PeriodSlotOtherTermOrYear = "slot_other_term_or_year"
)

// ErrPeriodUndecided means academic-service answered that the timetable cannot decide whose lesson
// the period is on the date. It is a denial for a teacher, never "free".
var ErrPeriodUndecided = errors.New("academic-service cannot decide whose lesson the period is")

// PeriodUndecidedError carries academic-service's reason. Reason may be one this client does not
// know (a newer academic-service); the caller must still deny.
type PeriodUndecidedError struct {
	Reason string
}

func (e *PeriodUndecidedError) Error() string {
	return ErrPeriodUndecided.Error() + ": " + e.Reason
}

// Unwrap makes errors.Is(err, ErrPeriodUndecided) hold.
func (e *PeriodUndecidedError) Unwrap() error { return ErrPeriodUndecided }

// PeriodSlots returns who teaches periodID in the class section on date (YYYY-MM-DD) in schoolID.
// Like TeacherScope it authorizes writes: no degrade, no cache, and every failure is an error the
// caller must treat as a denial, including an answer without a slot list. A 409 is
// academic-service's "cannot decide" answer and comes back as a *PeriodUndecidedError.
func (c *Client) PeriodSlots(ctx context.Context, schoolID string, periodID string, classID string, sectionID string, date string) (*PeriodSlots, error) {
	if schoolID == "" || periodID == "" || classID == "" || date == "" {
		return nil, fmt.Errorf("school_id, period_id, class_id and date are required")
	}

	query := url.Values{"period_id": {periodID}, "class_id": {classID}, "section_id": {sectionID}, "date": {date}}
	resp, err := c.http.Get(ctx, schoolID, "/timetable/period-slots", query)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode == http.StatusConflict {
		var envelope struct {
			Data struct {
				Reason string `json:"reason"`
			} `json:"data"`
		}
		if err := json.Unmarshal(resp.Body, &envelope); err != nil {
			return nil, &PeriodUndecidedError{}
		}
		return nil, &PeriodUndecidedError{Reason: envelope.Data.Reason}
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("academic-service period-slots endpoint returned status %d", resp.StatusCode)
	}

	var slots PeriodSlots
	if err := resp.DecodeData(&slots); err != nil {
		return nil, fmt.Errorf("academic-service period-slots lookup failed: %w", err)
	}
	if slots.Slots == nil {
		return nil, fmt.Errorf("academic-service period-slots lookup answered without slots")
	}
	return &slots, nil
}
