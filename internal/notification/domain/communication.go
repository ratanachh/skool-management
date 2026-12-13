package domain

import (
	"fmt"
	"strings"
	"time"

	"github.com/ratanachh/skool-management/pkg/apperr"
)

var (
	ErrAnnouncementNotFound  = apperr.New("announcement not found")
	ErrEventNotFound         = apperr.New("calendar event not found")
	ErrDirectMessageNotFound = apperr.New("direct message not found")
	ErrStreamPostNotFound    = apperr.New("class stream post not found")
	ErrInvalidAnnouncement   = apperr.New("announcement title and content are required")
	ErrInvalidEventDates     = apperr.New("event end time cannot be before start time")
	ErrInvalidDirectMessage  = apperr.New("message recipient and content are required")
	ErrInvalidStreamPost     = apperr.New("class, title and content are required")
	ErrInvalidPriority       = apperr.New("priority must be NORMAL, IMPORTANT or URGENT")
	ErrInvalidAudience       = apperr.New("target_audience must be ALL, TEACHERS, PARENTS, STUDENTS or SPECIFIC_CLASSES")
	ErrInvalidEventType      = apperr.New("event_type must be HOLIDAY, ACADEMIC, SPORTS, MEETING, EXAM or ACTIVITY")
)

type Priority string

const (
	PriorityNormal    Priority = "NORMAL"
	PriorityImportant Priority = "IMPORTANT"
	PriorityUrgent    Priority = "URGENT"
)

// Valid reports whether p is one of the defined priorities.
func (p Priority) Valid() bool {
	switch p {
	case PriorityNormal, PriorityImportant, PriorityUrgent:
		return true
	}
	return false
}

type TargetAudience string

const (
	AudienceAll             TargetAudience = "ALL"
	AudienceTeachers        TargetAudience = "TEACHERS"
	AudienceParents         TargetAudience = "PARENTS"
	AudienceStudents        TargetAudience = "STUDENTS"
	AudienceSpecificClasses TargetAudience = "SPECIFIC_CLASSES"
)

// Valid reports whether a is one of the defined audiences.
func (a TargetAudience) Valid() bool {
	switch a {
	case AudienceAll, AudienceTeachers, AudienceParents, AudienceStudents, AudienceSpecificClasses:
		return true
	}
	return false
}

type EventType string

const (
	EventTypeHoliday  EventType = "HOLIDAY"
	EventTypeAcademic EventType = "ACADEMIC"
	EventTypeSports   EventType = "SPORTS"
	EventTypeMeeting  EventType = "MEETING"
	EventTypeExam     EventType = "EXAM"
	EventTypeActivity EventType = "ACTIVITY"
)

// Valid reports whether t is one of the defined event types.
func (t EventType) Valid() bool {
	switch t {
	case EventTypeHoliday, EventTypeAcademic, EventTypeSports, EventTypeMeeting, EventTypeExam, EventTypeActivity:
		return true
	}
	return false
}

// Announcement represents a school-wide or targeted bulletin announcement
type Announcement struct {
	ID                string         `json:"id"`
	SchoolID          string         `json:"school_id"`
	Title             string         `json:"title"`
	Content           string         `json:"content"`
	Priority          Priority       `json:"priority"`
	TargetAudience    TargetAudience `json:"target_audience"`
	ClassIDs          []string       `json:"class_ids"`
	AttachmentURLs    []string       `json:"attachment_urls"`
	PublishedByUserID string         `json:"published_by_user_id"`
	PublisherName     string         `json:"publisher_name,omitempty"`
	IsPinned          bool           `json:"is_pinned"`
	ExpiresAt         *time.Time     `json:"expires_at,omitempty"`
	PublishedAt       time.Time      `json:"published_at"`
	CreatedAt         time.Time      `json:"created_at"`
	UpdatedAt         time.Time      `json:"updated_at"`
}

func (a *Announcement) Validate() error {
	if strings.TrimSpace(a.SchoolID) == "" {
		return apperr.New("school_id is required")
	}
	if strings.TrimSpace(a.Title) == "" || strings.TrimSpace(a.Content) == "" {
		return ErrInvalidAnnouncement
	}
	if a.Priority == "" {
		a.Priority = PriorityNormal
	}
	if a.TargetAudience == "" {
		a.TargetAudience = AudienceAll
	}
	if !a.Priority.Valid() {
		return ErrInvalidPriority
	}
	if !a.TargetAudience.Valid() {
		return ErrInvalidAudience
	}
	if a.ClassIDs == nil {
		a.ClassIDs = []string{}
	}
	if a.AttachmentURLs == nil {
		a.AttachmentURLs = []string{}
	}
	return nil
}

// CalendarEvent represents an entry in the school-wide events & academic calendar
type CalendarEvent struct {
	ID              string         `json:"id"`
	SchoolID        string         `json:"school_id"`
	Title           string         `json:"title"`
	Description     string         `json:"description,omitempty"`
	EventType       EventType      `json:"event_type"`
	StartDateTime   time.Time      `json:"start_datetime"`
	EndDateTime     time.Time      `json:"end_datetime"`
	Location        string         `json:"location,omitempty"`
	IsAllDay        bool           `json:"is_all_day"`
	TargetAudience  TargetAudience `json:"target_audience"`
	CreatedByUserID string         `json:"created_by_user_id"`
	CreatedAt       time.Time      `json:"created_at"`
	UpdatedAt       time.Time      `json:"updated_at"`
}

func (e *CalendarEvent) Validate() error {
	if strings.TrimSpace(e.SchoolID) == "" {
		return apperr.New("school_id is required")
	}
	if strings.TrimSpace(e.Title) == "" {
		return apperr.New("event title is required")
	}
	if e.EndDateTime.Before(e.StartDateTime) {
		return ErrInvalidEventDates
	}
	if e.EventType == "" {
		e.EventType = EventTypeAcademic
	}
	if e.TargetAudience == "" {
		e.TargetAudience = AudienceAll
	}
	if !e.EventType.Valid() {
		return ErrInvalidEventType
	}
	if !e.TargetAudience.Valid() {
		return ErrInvalidAudience
	}
	return nil
}

// GenerateICalFeed converts a slice of CalendarEvents to standard RFC 5545 iCalendar (.ics) format
func GenerateICalFeed(schoolName string, events []*CalendarEvent) string {
	var sb strings.Builder
	sb.WriteString("BEGIN:VCALENDAR\r\n")
	sb.WriteString("VERSION:2.0\r\n")
	sb.WriteString("PRODID:-//Skool Management Platform//Calendar//EN\r\n")
	sb.WriteString(fmt.Sprintf("X-WR-CALNAME:%s Academic Calendar\r\n", escapeICalText(schoolName)))
	sb.WriteString("CALSCALE:GREGORIAN\r\n")
	sb.WriteString("METHOD:PUBLISH\r\n")

	for _, ev := range events {
		sb.WriteString("BEGIN:VEVENT\r\n")
		sb.WriteString(fmt.Sprintf("UID:%s@skool.management\r\n", ev.ID))
		sb.WriteString(fmt.Sprintf("DTSTAMP:%s\r\n", time.Now().UTC().Format("20060102T150405Z")))
		if ev.IsAllDay {
			sb.WriteString(fmt.Sprintf("DTSTART;VALUE=DATE:%s\r\n", ev.StartDateTime.Format("20060102")))
			sb.WriteString(fmt.Sprintf("DTEND;VALUE=DATE:%s\r\n", ev.EndDateTime.AddDate(0, 0, 1).Format("20060102")))
		} else {
			sb.WriteString(fmt.Sprintf("DTSTART:%s\r\n", ev.StartDateTime.UTC().Format("20060102T150405Z")))
			sb.WriteString(fmt.Sprintf("DTEND:%s\r\n", ev.EndDateTime.UTC().Format("20060102T150405Z")))
		}
		sb.WriteString(fmt.Sprintf("SUMMARY:%s\r\n", escapeICalText(ev.Title)))
		if ev.Description != "" {
			sb.WriteString(fmt.Sprintf("DESCRIPTION:%s\r\n", escapeICalText(ev.Description)))
		}
		if ev.Location != "" {
			sb.WriteString(fmt.Sprintf("LOCATION:%s\r\n", escapeICalText(ev.Location)))
		}
		sb.WriteString(fmt.Sprintf("CATEGORIES:%s\r\n", escapeICalText(string(ev.EventType))))
		sb.WriteString("END:VEVENT\r\n")
	}

	sb.WriteString("END:VCALENDAR\r\n")
	return sb.String()
}

// icalEscaper escapes TEXT values as RFC 5545 section 3.3.11 requires: backslash, semicolon and
// comma get a backslash, and every line break becomes the two characters \n, so a value can never
// end its line and start a property (or a VEVENT) of its own.
var icalEscaper = strings.NewReplacer(`\`, `\\`, ";", `\;`, ",", `\,`, "\r\n", `\n`, "\n", `\n`, "\r", `\n`)

func escapeICalText(value string) string {
	return icalEscaper.Replace(value)
}

// DirectMessage represents a 1-to-1 in-app message between a Teacher and a Parent
type DirectMessage struct {
	ID            string     `json:"id"`
	SchoolID      string     `json:"school_id"`
	SenderID      string     `json:"sender_id"`
	SenderName    string     `json:"sender_name,omitempty"`
	SenderRole    string     `json:"sender_role"`
	RecipientID   string     `json:"recipient_id"`
	RecipientName string     `json:"recipient_name,omitempty"`
	RecipientRole string     `json:"recipient_role"`
	Subject       string     `json:"subject,omitempty"`
	Content       string     `json:"content"`
	AttachmentURL string     `json:"attachment_url,omitempty"`
	IsRead        bool       `json:"is_read"`
	ReadAt        *time.Time `json:"read_at,omitempty"`
	CreatedAt     time.Time  `json:"created_at"`
}

// ClassStreamPost represents a teacher update, reminder, or homework announcement in a classroom stream
type ClassStreamPost struct {
	ID             string    `json:"id"`
	SchoolID       string    `json:"school_id"`
	ClassID        string    `json:"class_id"`
	SectionID      string    `json:"section_id,omitempty"`
	TeacherID      string    `json:"teacher_id"`
	TeacherName    string    `json:"teacher_name,omitempty"`
	Title          string    `json:"title"`
	Content        string    `json:"content"`
	AttachmentURLs []string  `json:"attachment_urls"`
	IsPinned       bool      `json:"is_pinned"`
	CreatedAt      time.Time `json:"created_at"`
	UpdatedAt      time.Time `json:"updated_at"`
}
