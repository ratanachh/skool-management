package domain

// Event type names published by notification-service. Framework-free, no eventbus/pgx imports.
const (
	EventAnnouncementCreated = "notification.announcement.created.v1"
	EventAnnouncementUpdated = "notification.announcement.updated.v1"
	EventAnnouncementDeleted = "notification.announcement.deleted.v1"
	// EventNoticePublished asks the push sender to notify a new notice's readers (only when the admin
	// turned "notify" on). It carries no title or body.
	EventNoticePublished = "notification.notice.posted.v1"

	EventCalendarEventCreated = "notification.calendar_event.created.v1"
	EventCalendarEventUpdated = "notification.calendar_event.updated.v1"
	EventCalendarEventDeleted = "notification.calendar_event.deleted.v1"

	EventDirectMessageSent = "notification.direct_message.sent.v1"
	EventMessageRead       = "notification.direct_message.read.v1"

	EventStreamPostCreated = "notification.stream_post.created.v1"
	EventStreamPostDeleted = "notification.stream_post.deleted.v1"
)

// AnnouncementChangedPayload backs EventAnnouncementCreated/Updated/Deleted.
type AnnouncementChangedPayload struct {
	AnnouncementID string `json:"announcement_id"`
	SchoolID       string `json:"school_id"`
	Title          string `json:"title,omitempty"`
	TargetAudience string `json:"target_audience,omitempty"`
}

// NoticePostedPayload backs EventNoticePublished: which notice and which reader groups.
type NoticePostedPayload struct {
	AnnouncementID string   `json:"announcement_id"`
	SchoolID       string   `json:"school_id"`
	Audiences      []string `json:"audiences"`
}

// CalendarEventChangedPayload backs EventCalendarEventCreated/Updated/Deleted.
type CalendarEventChangedPayload struct {
	EventID  string `json:"event_id"`
	SchoolID string `json:"school_id"`
	Title    string `json:"title,omitempty"`
}

// DirectMessageSentPayload backs EventDirectMessageSent.
type DirectMessageSentPayload struct {
	MessageID   string `json:"message_id"`
	SchoolID    string `json:"school_id"`
	SenderID    string `json:"sender_id"`
	RecipientID string `json:"recipient_id"`
}

// MessageReadPayload backs EventMessageRead.
type MessageReadPayload struct {
	MessageID   string `json:"message_id"`
	SchoolID    string `json:"school_id"`
	RecipientID string `json:"recipient_id"`
}

// StreamPostChangedPayload backs EventStreamPostCreated/Deleted.
type StreamPostChangedPayload struct {
	PostID    string `json:"post_id"`
	SchoolID  string `json:"school_id"`
	ClassID   string `json:"class_id,omitempty"`
	TeacherID string `json:"teacher_id,omitempty"`
}
