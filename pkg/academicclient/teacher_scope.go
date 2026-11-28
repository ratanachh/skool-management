package academicclient

import (
	"context"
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
