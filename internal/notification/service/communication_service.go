package service

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/ratanachh/skool-management/internal/notification/domain"
	"github.com/ratanachh/skool-management/pkg/eventbus"
)

// TxRunner is satisfied by *infrastructure.PostgresCommunicationRepository.RunInTx. Declared
// here, not in domain/, because pgx.Tx is an infrastructure concern and domain/ must stay
// framework-free.
type TxRunner interface {
	RunInTx(ctx context.Context, fn func(ctx context.Context, txRepo domain.CommunicationRepository, tx pgx.Tx) error) error
}

// OutboxAppender is satisfied by *outbox.Store.Append.
type OutboxAppender interface {
	Append(ctx context.Context, tx pgx.Tx, evt eventbus.Event) error
}

// DTOs for Announcements
type CreateAnnouncementDTO struct {
	Title          string                `json:"title"`
	Content        string                `json:"content"`
	Priority       domain.Priority       `json:"priority"`
	TargetAudience domain.TargetAudience `json:"target_audience"`
	// Audiences names the reader groups (PARENTS, STUDENTS, TEACHERS, any mix); given, it replaces
	// target_audience.
	Audiences      []domain.TargetAudience `json:"audiences,omitempty"`
	ClassIDs       []string                `json:"class_ids,omitempty"`
	AttachmentURLs []string                `json:"attachment_urls,omitempty"`
	// Notify sends one generic push to the subscribed readers of the audience when the notice is
	// posted. Editing a notice never sends one.
	Notify bool `json:"notify"`
	// PublishedByUserID and PublisherName are set by the server (the caller, or the system for
	// event-driven notices), never read from a request body.
	PublishedByUserID string     `json:"-"`
	PublisherName     string     `json:"-"`
	IsPinned          bool       `json:"is_pinned"`
	ExpiresAt         *time.Time `json:"expires_at,omitempty"`
}

type UpdateAnnouncementDTO struct {
	Title          string                `json:"title,omitempty"`
	Content        string                `json:"content,omitempty"`
	Priority       domain.Priority       `json:"priority,omitempty"`
	TargetAudience domain.TargetAudience `json:"target_audience,omitempty"`
	// Audiences, when given, replaces the reader groups (and target_audience).
	Audiences      []domain.TargetAudience `json:"audiences,omitempty"`
	ClassIDs       []string                `json:"class_ids,omitempty"`
	AttachmentURLs []string                `json:"attachment_urls,omitempty"`
	// IsPinned is a pointer so an update that leaves it out keeps the current value.
	IsPinned  *bool      `json:"is_pinned,omitempty"`
	ExpiresAt *time.Time `json:"expires_at,omitempty"`
}

// DTOs for Calendar Events
type CreateCalendarEventDTO struct {
	Title          string                `json:"title"`
	Description    string                `json:"description,omitempty"`
	EventType      domain.EventType      `json:"event_type"`
	StartDateTime  time.Time             `json:"start_datetime"`
	EndDateTime    time.Time             `json:"end_datetime"`
	Location       string                `json:"location,omitempty"`
	IsAllDay       bool                  `json:"is_all_day"`
	TargetAudience domain.TargetAudience `json:"target_audience"`
	// CreatedByUserID is the caller, set by the server, never read from a request body.
	CreatedByUserID string `json:"-"`
}

type UpdateCalendarEventDTO struct {
	Title string `json:"title,omitempty"`
	// Description and Location are pointers so an update that leaves them out keeps the current
	// value, while an empty string sent on purpose clears it.
	Description   *string          `json:"description,omitempty"`
	EventType     domain.EventType `json:"event_type,omitempty"`
	StartDateTime time.Time        `json:"start_datetime"`
	EndDateTime   time.Time        `json:"end_datetime"`
	Location      *string          `json:"location,omitempty"`
	// IsAllDay is a pointer so an update that leaves it out keeps the current value.
	IsAllDay       *bool                 `json:"is_all_day,omitempty"`
	TargetAudience domain.TargetAudience `json:"target_audience,omitempty"`
}

// DTOs for Direct Messaging
type SendDirectMessageDTO struct {
	RecipientID string `json:"recipient_id"`
	// RecipientName and RecipientRole are looked up by the server, never read from a request body.
	RecipientName string `json:"-"`
	RecipientRole string `json:"-"`
	Subject       string `json:"subject,omitempty"`
	Content       string `json:"content"`
	AttachmentURL string `json:"attachment_url,omitempty"`
}

// DTOs for Class Stream Posts
type CreateStreamPostDTO struct {
	ClassID   string `json:"class_id"`
	SectionID string `json:"section_id,omitempty"`
	// TeacherID and TeacherName are the caller, set by the server, never read from a request body.
	TeacherID      string   `json:"-"`
	TeacherName    string   `json:"-"`
	Title          string   `json:"title"`
	Content        string   `json:"content"`
	AttachmentURLs []string `json:"attachment_urls,omitempty"`
	IsPinned       bool     `json:"is_pinned"`
}

type CommunicationService struct {
	repo   domain.CommunicationRepository
	txs    TxRunner
	outbox OutboxAppender
	source string
}

func NewCommunicationService(repo domain.CommunicationRepository, txs TxRunner, outboxStore OutboxAppender) *CommunicationService {
	return &CommunicationService{
		repo:   repo,
		txs:    txs,
		outbox: outboxStore,
		source: "notification-service",
	}
}

// publish builds an event and appends it to the outbox within tx — the standard tail call for
// every mutating method below.
func (s *CommunicationService) publish(ctx context.Context, tx pgx.Tx, eventType string, schoolID string, payload any) error {
	evt, err := eventbus.NewEvent(eventType, schoolID, s.source, payload)
	if err != nil {
		return fmt.Errorf("failed to build %s event: %w", eventType, err)
	}
	return s.outbox.Append(ctx, tx, evt)
}

// -------------------------------------------------------------
// 1. Announcements & Noticeboard
// -------------------------------------------------------------

func (s *CommunicationService) CreateAnnouncement(ctx context.Context, schoolID string, dto CreateAnnouncementDTO) (*domain.Announcement, error) {
	now := time.Now()
	ann := &domain.Announcement{
		ID:                uuid.New().String(),
		SchoolID:          schoolID,
		Title:             dto.Title,
		Content:           dto.Content,
		Priority:          dto.Priority,
		TargetAudience:    dto.TargetAudience,
		Audiences:         dto.Audiences,
		ClassIDs:          dto.ClassIDs,
		AttachmentURLs:    dto.AttachmentURLs,
		PublishedByUserID: dto.PublishedByUserID,
		PublisherName:     dto.PublisherName,
		Notify:            dto.Notify,
		IsPinned:          dto.IsPinned,
		ExpiresAt:         dto.ExpiresAt,
		PublishedAt:       now,
		CreatedAt:         now,
		UpdatedAt:         now,
	}

	if err := ann.Validate(); err != nil {
		return nil, err
	}
	if ann.Notify && len(ann.Audiences) == 0 {
		return nil, domain.ErrNotifyNeedsGroups
	}

	err := s.txs.RunInTx(ctx, func(ctx context.Context, txRepo domain.CommunicationRepository, tx pgx.Tx) error {
		if err := txRepo.CreateAnnouncement(ctx, ann); err != nil {
			return err
		}
		if err := s.publish(ctx, tx, domain.EventAnnouncementCreated, schoolID, domain.AnnouncementChangedPayload{
			AnnouncementID: ann.ID, SchoolID: schoolID, Title: ann.Title, TargetAudience: string(ann.TargetAudience),
		}); err != nil {
			return err
		}
		if !ann.Notify {
			return nil
		}
		// The push goes out from the outbox, so it is sent only if the notice is saved, and the
		// sender's delivery claims keep a redelivered event from sending twice.
		groups := make([]string, 0, len(ann.Audiences))
		for _, g := range ann.Audiences {
			groups = append(groups, string(g))
		}
		return s.publish(ctx, tx, domain.EventNoticePublished, schoolID, domain.NoticePostedPayload{
			AnnouncementID: ann.ID, SchoolID: schoolID, Audiences: groups,
		})
	})
	if err != nil {
		return nil, err
	}
	return s.repo.GetAnnouncement(ctx, schoolID, ann.ID)
}

func (s *CommunicationService) GetAnnouncement(ctx context.Context, schoolID string, id string) (*domain.Announcement, error) {
	return s.repo.GetAnnouncement(ctx, schoolID, id)
}

func (s *CommunicationService) ListAnnouncements(ctx context.Context, schoolID string, audience string, classID string, priority string) ([]*domain.Announcement, error) {
	return s.repo.ListAnnouncements(ctx, schoolID, audience, classID, priority)
}

func (s *CommunicationService) UpdateAnnouncement(ctx context.Context, schoolID string, id string, dto UpdateAnnouncementDTO) (*domain.Announcement, error) {
	existing, err := s.repo.GetAnnouncement(ctx, schoolID, id)
	if err != nil {
		return nil, err
	}

	if dto.Title != "" {
		existing.Title = dto.Title
	}
	if dto.Content != "" {
		existing.Content = dto.Content
	}
	if dto.Priority != "" {
		existing.Priority = dto.Priority
	}
	switch {
	case dto.Audiences != nil:
		existing.Audiences = dto.Audiences
	case dto.TargetAudience != "":
		existing.TargetAudience = dto.TargetAudience
		existing.Audiences = nil
	}
	if dto.ClassIDs != nil {
		existing.ClassIDs = dto.ClassIDs
	}
	if dto.AttachmentURLs != nil {
		existing.AttachmentURLs = dto.AttachmentURLs
	}
	if dto.IsPinned != nil {
		existing.IsPinned = *dto.IsPinned
	}
	if dto.ExpiresAt != nil {
		existing.ExpiresAt = dto.ExpiresAt
	}
	existing.UpdatedAt = time.Now()
	if err := existing.Validate(); err != nil {
		return nil, err
	}

	err = s.txs.RunInTx(ctx, func(ctx context.Context, txRepo domain.CommunicationRepository, tx pgx.Tx) error {
		if err := txRepo.UpdateAnnouncement(ctx, existing); err != nil {
			return err
		}
		return s.publish(ctx, tx, domain.EventAnnouncementUpdated, schoolID, domain.AnnouncementChangedPayload{
			AnnouncementID: existing.ID, SchoolID: schoolID, Title: existing.Title, TargetAudience: string(existing.TargetAudience),
		})
	})
	if err != nil {
		return nil, err
	}
	return s.repo.GetAnnouncement(ctx, schoolID, id)
}

func (s *CommunicationService) DeleteAnnouncement(ctx context.Context, schoolID string, id string) error {
	return s.txs.RunInTx(ctx, func(ctx context.Context, txRepo domain.CommunicationRepository, tx pgx.Tx) error {
		if err := txRepo.DeleteAnnouncement(ctx, schoolID, id); err != nil {
			return err
		}
		return s.publish(ctx, tx, domain.EventAnnouncementDeleted, schoolID, domain.AnnouncementChangedPayload{
			AnnouncementID: id, SchoolID: schoolID,
		})
	})
}

// -------------------------------------------------------------
// 2. Events & Academic Calendar
// -------------------------------------------------------------

func (s *CommunicationService) CreateCalendarEvent(ctx context.Context, schoolID string, dto CreateCalendarEventDTO) (*domain.CalendarEvent, error) {
	now := time.Now()
	event := &domain.CalendarEvent{
		ID:              uuid.New().String(),
		SchoolID:        schoolID,
		Title:           dto.Title,
		Description:     dto.Description,
		EventType:       dto.EventType,
		StartDateTime:   dto.StartDateTime,
		EndDateTime:     dto.EndDateTime,
		Location:        dto.Location,
		IsAllDay:        dto.IsAllDay,
		TargetAudience:  dto.TargetAudience,
		CreatedByUserID: dto.CreatedByUserID,
		CreatedAt:       now,
		UpdatedAt:       now,
	}

	if err := event.Validate(); err != nil {
		return nil, err
	}

	err := s.txs.RunInTx(ctx, func(ctx context.Context, txRepo domain.CommunicationRepository, tx pgx.Tx) error {
		if err := txRepo.CreateCalendarEvent(ctx, event); err != nil {
			return err
		}
		return s.publish(ctx, tx, domain.EventCalendarEventCreated, schoolID, domain.CalendarEventChangedPayload{
			EventID: event.ID, SchoolID: schoolID, Title: event.Title,
		})
	})
	if err != nil {
		return nil, err
	}
	return s.repo.GetCalendarEvent(ctx, schoolID, event.ID)
}

func (s *CommunicationService) GetCalendarEvent(ctx context.Context, schoolID string, id string) (*domain.CalendarEvent, error) {
	return s.repo.GetCalendarEvent(ctx, schoolID, id)
}

func (s *CommunicationService) ListCalendarEvents(ctx context.Context, schoolID string, eventType string, startDate string, endDate string) ([]*domain.CalendarEvent, error) {
	return s.repo.ListCalendarEvents(ctx, schoolID, eventType, startDate, endDate)
}

func (s *CommunicationService) UpdateCalendarEvent(ctx context.Context, schoolID string, id string, dto UpdateCalendarEventDTO) (*domain.CalendarEvent, error) {
	existing, err := s.repo.GetCalendarEvent(ctx, schoolID, id)
	if err != nil {
		return nil, err
	}

	if dto.Title != "" {
		existing.Title = dto.Title
	}
	if dto.Description != nil {
		existing.Description = *dto.Description
	}
	if dto.EventType != "" {
		existing.EventType = dto.EventType
	}
	if !dto.StartDateTime.IsZero() {
		existing.StartDateTime = dto.StartDateTime
	}
	if !dto.EndDateTime.IsZero() {
		existing.EndDateTime = dto.EndDateTime
	}
	if dto.Location != nil {
		existing.Location = *dto.Location
	}
	if dto.IsAllDay != nil {
		existing.IsAllDay = *dto.IsAllDay
	}
	if dto.TargetAudience != "" {
		existing.TargetAudience = dto.TargetAudience
	}
	existing.UpdatedAt = time.Now()

	if err := existing.Validate(); err != nil {
		return nil, err
	}

	err = s.txs.RunInTx(ctx, func(ctx context.Context, txRepo domain.CommunicationRepository, tx pgx.Tx) error {
		if err := txRepo.UpdateCalendarEvent(ctx, existing); err != nil {
			return err
		}
		return s.publish(ctx, tx, domain.EventCalendarEventUpdated, schoolID, domain.CalendarEventChangedPayload{
			EventID: existing.ID, SchoolID: schoolID, Title: existing.Title,
		})
	})
	if err != nil {
		return nil, err
	}
	return s.repo.GetCalendarEvent(ctx, schoolID, id)
}

func (s *CommunicationService) DeleteCalendarEvent(ctx context.Context, schoolID string, id string) error {
	return s.txs.RunInTx(ctx, func(ctx context.Context, txRepo domain.CommunicationRepository, tx pgx.Tx) error {
		if err := txRepo.DeleteCalendarEvent(ctx, schoolID, id); err != nil {
			return err
		}
		return s.publish(ctx, tx, domain.EventCalendarEventDeleted, schoolID, domain.CalendarEventChangedPayload{
			EventID: id, SchoolID: schoolID,
		})
	})
}

func (s *CommunicationService) ExportICalFeed(ctx context.Context, schoolID string, schoolName string) (string, error) {
	events, err := s.repo.ListCalendarEvents(ctx, schoolID, "", "", "")
	if err != nil {
		return "", err
	}
	return s.icalFeed(schoolName, events), nil
}

// icalFeed renders events as the school's iCalendar feed, named "Skool" when the school has no name.
func (s *CommunicationService) icalFeed(schoolName string, events []*domain.CalendarEvent) string {
	if schoolName == "" {
		schoolName = "Skool"
	}
	return domain.GenerateICalFeed(schoolName, events)
}

// -------------------------------------------------------------
// 3. Direct Messaging (Teacher <-> Parent)
// -------------------------------------------------------------

func (s *CommunicationService) SendDirectMessage(ctx context.Context, schoolID string, senderID string, senderName string, senderRole string, dto SendDirectMessageDTO) (*domain.DirectMessage, error) {
	msg := &domain.DirectMessage{
		ID:            uuid.New().String(),
		SchoolID:      schoolID,
		SenderID:      senderID,
		SenderName:    senderName,
		SenderRole:    senderRole,
		RecipientID:   dto.RecipientID,
		RecipientName: dto.RecipientName,
		RecipientRole: dto.RecipientRole,
		Subject:       dto.Subject,
		Content:       dto.Content,
		AttachmentURL: dto.AttachmentURL,
		IsRead:        false,
		CreatedAt:     time.Now(),
	}
	if strings.TrimSpace(msg.RecipientID) == "" || strings.TrimSpace(msg.Content) == "" {
		return nil, domain.ErrInvalidDirectMessage
	}

	err := s.txs.RunInTx(ctx, func(ctx context.Context, txRepo domain.CommunicationRepository, tx pgx.Tx) error {
		if err := txRepo.SendMessage(ctx, msg); err != nil {
			return err
		}
		return s.publish(ctx, tx, domain.EventDirectMessageSent, schoolID, domain.DirectMessageSentPayload{
			MessageID: msg.ID, SchoolID: schoolID, SenderID: msg.SenderID, RecipientID: msg.RecipientID,
		})
	})
	if err != nil {
		return nil, err
	}
	return s.repo.GetMessage(ctx, schoolID, msg.ID)
}

func (s *CommunicationService) ListConversation(ctx context.Context, schoolID string, user1ID string, user2ID string) ([]*domain.DirectMessage, error) {
	return s.repo.ListConversation(ctx, schoolID, user1ID, user2ID)
}

func (s *CommunicationService) ListUserInbox(ctx context.Context, schoolID string, userID string) ([]*domain.DirectMessage, error) {
	return s.repo.ListUserInbox(ctx, schoolID, userID)
}

// MarkMessageAsRead marks a message read by its recipient. Marking it again changes nothing and
// records no second read event; a message that is not the recipient's is not found.
func (s *CommunicationService) MarkMessageAsRead(ctx context.Context, schoolID string, messageID string, recipientID string) error {
	return s.txs.RunInTx(ctx, func(ctx context.Context, txRepo domain.CommunicationRepository, tx pgx.Tx) error {
		current, err := txRepo.GetMessage(ctx, schoolID, messageID)
		if err != nil {
			return err
		}
		if current.RecipientID != recipientID {
			return domain.ErrDirectMessageNotFound
		}
		if current.IsRead {
			return nil
		}
		if err := txRepo.MarkMessageAsRead(ctx, schoolID, messageID, recipientID); err != nil {
			return err
		}
		return s.publish(ctx, tx, domain.EventMessageRead, schoolID, domain.MessageReadPayload{
			MessageID: messageID, SchoolID: schoolID, RecipientID: recipientID,
		})
	})
}

// -------------------------------------------------------------
// 4. Class Stream Posts
// -------------------------------------------------------------

func (s *CommunicationService) CreateStreamPost(ctx context.Context, schoolID string, dto CreateStreamPostDTO) (*domain.ClassStreamPost, error) {
	now := time.Now()
	post := &domain.ClassStreamPost{
		ID:             uuid.New().String(),
		SchoolID:       schoolID,
		ClassID:        dto.ClassID,
		SectionID:      dto.SectionID,
		TeacherID:      dto.TeacherID,
		TeacherName:    dto.TeacherName,
		Title:          dto.Title,
		Content:        dto.Content,
		AttachmentURLs: dto.AttachmentURLs,
		IsPinned:       dto.IsPinned,
		CreatedAt:      now,
		UpdatedAt:      now,
	}
	if strings.TrimSpace(post.ClassID) == "" || strings.TrimSpace(post.Title) == "" || strings.TrimSpace(post.Content) == "" {
		return nil, domain.ErrInvalidStreamPost
	}
	if post.AttachmentURLs == nil {
		post.AttachmentURLs = []string{}
	}

	err := s.txs.RunInTx(ctx, func(ctx context.Context, txRepo domain.CommunicationRepository, tx pgx.Tx) error {
		if err := txRepo.CreateStreamPost(ctx, post); err != nil {
			return err
		}
		return s.publish(ctx, tx, domain.EventStreamPostCreated, schoolID, domain.StreamPostChangedPayload{
			PostID: post.ID, SchoolID: schoolID, ClassID: post.ClassID, TeacherID: post.TeacherID,
		})
	})
	if err != nil {
		return nil, err
	}
	return s.repo.GetStreamPost(ctx, schoolID, post.ID)
}

func (s *CommunicationService) GetStreamPost(ctx context.Context, schoolID string, id string) (*domain.ClassStreamPost, error) {
	return s.repo.GetStreamPost(ctx, schoolID, id)
}

func (s *CommunicationService) ListStreamPosts(ctx context.Context, schoolID string, classID string, sectionID string) ([]*domain.ClassStreamPost, error) {
	return s.repo.ListStreamPosts(ctx, schoolID, classID, sectionID)
}

func (s *CommunicationService) DeleteStreamPost(ctx context.Context, schoolID string, id string) error {
	return s.txs.RunInTx(ctx, func(ctx context.Context, txRepo domain.CommunicationRepository, tx pgx.Tx) error {
		if err := txRepo.DeleteStreamPost(ctx, schoolID, id); err != nil {
			return err
		}
		return s.publish(ctx, tx, domain.EventStreamPostDeleted, schoolID, domain.StreamPostChangedPayload{
			PostID: id, SchoolID: schoolID,
		})
	})
}
