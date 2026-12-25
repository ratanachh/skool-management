package domain

import "time"

// Event types, as the notification service names them, in the order the pages show them.
var EventTypes = []string{"ACADEMIC", "EXAM", "HOLIDAY", "MEETING", "SPORTS", "ACTIVITY"}

// Event audiences the pages offer. The notification service decides who reads an event from its
// audience: ALL is every role, the others one group; staff (admins and teachers) read every event.
const (
	EventAudienceAll      = "ALL"
	EventAudienceParents  = "PARENTS"
	EventAudienceStudents = "STUDENTS"
	EventAudienceTeachers = "TEACHERS"
)

// EventAudiences are the audiences an admin may pick, in the order the form shows them.
var EventAudiences = []string{EventAudienceAll, EventAudienceParents, EventAudienceStudents, EventAudienceTeachers}

// Event limits: title and location are VARCHAR(255) in the notification service; the description is
// capped here so a pasted document cannot make a feed or page huge.
const (
	EventTitleMaxLength       = 255
	EventLocationMaxLength    = 255
	EventDescriptionMaxLength = 5000
)

// CalendarEvent is one school event (GET /api/v1/events). The description is plain text and is only
// ever rendered escaped. An all-day event's dates are calendar dates kept at midnight UTC.
type CalendarEvent struct {
	ID             string    `json:"id"`
	Title          string    `json:"title"`
	Description    string    `json:"description"`
	EventType      string    `json:"event_type"`
	StartDateTime  time.Time `json:"start_datetime"`
	EndDateTime    time.Time `json:"end_datetime"`
	Location       string    `json:"location"`
	IsAllDay       bool      `json:"is_all_day"`
	TargetAudience string    `json:"target_audience"`
}

// Days returns the first and last calendar day of the event: an all-day event's own dates, a timed
// event's dates in loc.
func (e CalendarEvent) Days(loc *time.Location) (time.Time, time.Time) {
	day := func(t time.Time) time.Time {
		if e.IsAllDay {
			t = t.UTC()
		} else if loc != nil {
			t = t.In(loc)
		}
		return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
	}
	return day(e.StartDateTime), day(e.EndDateTime)
}

// SaveEventRequest is POST /api/v1/events and PUT /api/v1/events/{id}. The author and the school
// come from the token. Description and location are always sent, so an edit that empties them
// clears them.
type SaveEventRequest struct {
	Title          string    `json:"title"`
	Description    string    `json:"description"`
	EventType      string    `json:"event_type"`
	StartDateTime  time.Time `json:"start_datetime"`
	EndDateTime    time.Time `json:"end_datetime"`
	Location       string    `json:"location"`
	IsAllDay       bool      `json:"is_all_day"`
	TargetAudience string    `json:"target_audience"`
}
