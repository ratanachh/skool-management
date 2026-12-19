package domain

import (
	"slices"
	"time"
)

// Notice reader groups, as the notification service names them.
const (
	NoticeAudienceParents  = "PARENTS"
	NoticeAudienceStudents = "STUDENTS"
	NoticeAudienceTeachers = "TEACHERS"
)

// NoticeAudiences are the groups a notice can be for, in the order the pages show them.
var NoticeAudiences = []string{NoticeAudienceParents, NoticeAudienceStudents, NoticeAudienceTeachers}

// Notice limits, the same as the notification service's.
const (
	NoticeTitleMaxLength = 255
	NoticeBodyMaxLength  = 5000
)

// Notice is one noticeboard entry (GET /api/v1/announcements). Content is plain text and is only
// ever rendered escaped.
type Notice struct {
	ID          string    `json:"id"`
	Title       string    `json:"title"`
	Content     string    `json:"content"`
	Audiences   []string  `json:"audiences"`
	Notify      bool      `json:"notify"`
	PublishedAt time.Time `json:"published_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

// IsFor reports whether the notice names group among its readers.
func (n Notice) IsFor(group string) bool {
	return slices.Contains(n.Audiences, group)
}

// CreateNoticeRequest is POST /api/v1/announcements. The author comes from the token.
type CreateNoticeRequest struct {
	Title     string   `json:"title"`
	Content   string   `json:"content"`
	Audiences []string `json:"audiences"`
	Notify    bool     `json:"notify"`
}

// UpdateNoticeRequest is PUT /api/v1/announcements/{id}: an edit never sends a notification.
type UpdateNoticeRequest struct {
	Title     string   `json:"title"`
	Content   string   `json:"content"`
	Audiences []string `json:"audiences"`
}
