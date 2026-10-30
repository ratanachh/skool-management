package domain

import "context"

// CommunicationRepository defines persistence operations for announcements, events, messages, and class streams
type CommunicationRepository interface {
	// 1. Announcements & Noticeboard
	CreateAnnouncement(ctx context.Context, ann *Announcement) error
	GetAnnouncement(ctx context.Context, schoolID string, id string) (*Announcement, error)
	ListAnnouncements(ctx context.Context, schoolID string, audience string, classID string, priority string) ([]*Announcement, error)
	UpdateAnnouncement(ctx context.Context, ann *Announcement) error
	DeleteAnnouncement(ctx context.Context, schoolID string, id string) error

	// 2. Calendar Events
	CreateCalendarEvent(ctx context.Context, event *CalendarEvent) error
	GetCalendarEvent(ctx context.Context, schoolID string, id string) (*CalendarEvent, error)
	ListCalendarEvents(ctx context.Context, schoolID string, eventType string, startDate string, endDate string) ([]*CalendarEvent, error)
	UpdateCalendarEvent(ctx context.Context, event *CalendarEvent) error
	DeleteCalendarEvent(ctx context.Context, schoolID string, id string) error

	// 3. Direct Messaging (Teacher <-> Parent)
	SendMessage(ctx context.Context, msg *DirectMessage) error
	GetMessage(ctx context.Context, schoolID string, id string) (*DirectMessage, error)
	ListConversation(ctx context.Context, schoolID string, user1ID string, user2ID string) ([]*DirectMessage, error)
	ListUserInbox(ctx context.Context, schoolID string, userID string) ([]*DirectMessage, error)
	MarkMessageAsRead(ctx context.Context, schoolID string, id string, recipientID string) error

	// 4. Class Stream Posts
	CreateStreamPost(ctx context.Context, post *ClassStreamPost) error
	GetStreamPost(ctx context.Context, schoolID string, id string) (*ClassStreamPost, error)
	ListStreamPosts(ctx context.Context, schoolID string, classID string, sectionID string) ([]*ClassStreamPost, error)
	DeleteStreamPost(ctx context.Context, schoolID string, id string) error
}
