package infrastructure

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/ratanachh/skool-management/internal/notification/domain"
)

// Querier is the subset of *pgxpool.Pool's execution methods this repository needs. Both
// *pgxpool.Pool and pgx.Tx satisfy it, which is what lets RunInTx swap in a transaction without
// touching any SQL statement in this file.
type Querier interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

type PostgresCommunicationRepository struct {
	db   Querier
	pool *pgxpool.Pool
}

func NewPostgresCommunicationRepository(pool *pgxpool.Pool) (*PostgresCommunicationRepository, error) {
	if pool == nil {
		return nil, errors.New("postgres connection pool is nil")
	}
	return &PostgresCommunicationRepository{db: pool, pool: pool}, nil
}

// RunInTx begins a transaction, hands fn a repository bound to that transaction plus the raw
// pgx.Tx, so an outbox.Store can append an event row in the same transaction as the business
// write. Commits on success, rolls back on any error returned by fn.
func (r *PostgresCommunicationRepository) RunInTx(ctx context.Context, fn func(ctx context.Context, txRepo domain.CommunicationRepository, tx pgx.Tx) error) error {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("failed to begin transaction: %w", err)
	}
	txRepo := &PostgresCommunicationRepository{db: tx, pool: r.pool}
	if err := fn(ctx, txRepo, tx); err != nil {
		if rbErr := tx.Rollback(ctx); rbErr != nil {
			return fmt.Errorf("failed to roll back after error %q: %w", err, rbErr)
		}
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("failed to commit transaction: %w", err)
	}
	return nil
}

// -------------------------------------------------------------
// 1. Announcements & Noticeboard
// -------------------------------------------------------------

func (r *PostgresCommunicationRepository) CreateAnnouncement(ctx context.Context, ann *domain.Announcement) error {
	classIDsJSON, err := json.Marshal(ann.ClassIDs)
	if err != nil {
		return fmt.Errorf("failed serializing class_ids: %w", err)
	}
	attachmentURLsJSON, err := json.Marshal(ann.AttachmentURLs)
	if err != nil {
		return fmt.Errorf("failed serializing attachment_urls: %w", err)
	}

	query := `
		INSERT INTO announcements (
			id, school_id, title, content, priority, target_audience,
			class_ids, attachment_urls, published_by_user_id, publisher_name,
			is_pinned, expires_at, published_at, created_at, updated_at,
			audiences, notify
		)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17)
	`
	_, err = r.db.Exec(ctx, query,
		ann.ID, ann.SchoolID, ann.Title, ann.Content, string(ann.Priority), string(ann.TargetAudience),
		classIDsJSON, attachmentURLsJSON, ann.PublishedByUserID, ann.PublisherName,
		ann.IsPinned, ann.ExpiresAt, ann.PublishedAt, ann.CreatedAt, ann.UpdatedAt,
		audienceStrings(ann.Audiences), ann.Notify,
	)
	if err != nil {
		return fmt.Errorf("failed inserting announcement: %w", err)
	}
	return nil
}

func (r *PostgresCommunicationRepository) GetAnnouncement(ctx context.Context, schoolID string, id string) (*domain.Announcement, error) {
	query := `
		SELECT 
			id, school_id, title, content, priority, target_audience,
			class_ids, attachment_urls, published_by_user_id, COALESCE(publisher_name, ''),
			is_pinned, expires_at, published_at, created_at, updated_at,
			audiences, notify
		FROM announcements
		WHERE id = $1 AND school_id = $2
	`
	var a domain.Announcement
	var prioStr, audStr string
	var classIDsJSON, attachmentsJSON []byte
	var audiences []string

	err := r.db.QueryRow(ctx, query, id, schoolID).Scan(
		&a.ID, &a.SchoolID, &a.Title, &a.Content, &prioStr, &audStr,
		&classIDsJSON, &attachmentsJSON, &a.PublishedByUserID, &a.PublisherName,
		&a.IsPinned, &a.ExpiresAt, &a.PublishedAt, &a.CreatedAt, &a.UpdatedAt,
		&audiences, &a.Notify,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, domain.ErrAnnouncementNotFound
		}
		return nil, fmt.Errorf("failed getting announcement: %w", err)
	}
	a.Priority = domain.Priority(prioStr)
	a.TargetAudience = domain.TargetAudience(audStr)
	a.Audiences = audienceGroups(audiences)
	_ = json.Unmarshal(classIDsJSON, &a.ClassIDs)
	_ = json.Unmarshal(attachmentsJSON, &a.AttachmentURLs)
	return &a, nil
}

func (r *PostgresCommunicationRepository) ListAnnouncements(ctx context.Context, schoolID string, audience string, classID string, priority string) ([]*domain.Announcement, error) {
	query := `
		SELECT 
			id, school_id, title, content, priority, target_audience,
			class_ids, attachment_urls, published_by_user_id, COALESCE(publisher_name, ''),
			is_pinned, expires_at, published_at, created_at, updated_at,
			audiences, notify
		FROM announcements
		WHERE school_id = $1
		  AND ($2 = '' OR target_audience = 'ALL' OR target_audience = $2 OR $2 = ANY(audiences))
		  AND ($3 = '' OR target_audience = 'ALL' OR class_ids @> to_jsonb($3::text))
		  AND ($4 = '' OR priority = $4)
		  AND (expires_at IS NULL OR expires_at > NOW())
		ORDER BY is_pinned DESC, published_at DESC, id DESC
	`
	rows, err := r.db.Query(ctx, query, schoolID, audience, classID, priority)
	if err != nil {
		return nil, fmt.Errorf("failed listing announcements: %w", err)
	}
	defer rows.Close()

	var list []*domain.Announcement
	for rows.Next() {
		var a domain.Announcement
		var prioStr, audStr string
		var classIDsJSON, attachmentsJSON []byte
		var audiences []string
		if err := rows.Scan(
			&a.ID, &a.SchoolID, &a.Title, &a.Content, &prioStr, &audStr,
			&classIDsJSON, &attachmentsJSON, &a.PublishedByUserID, &a.PublisherName,
			&a.IsPinned, &a.ExpiresAt, &a.PublishedAt, &a.CreatedAt, &a.UpdatedAt,
			&audiences, &a.Notify,
		); err != nil {
			return nil, err
		}
		a.Priority = domain.Priority(prioStr)
		a.TargetAudience = domain.TargetAudience(audStr)
		a.Audiences = audienceGroups(audiences)
		_ = json.Unmarshal(classIDsJSON, &a.ClassIDs)
		_ = json.Unmarshal(attachmentsJSON, &a.AttachmentURLs)
		list = append(list, &a)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("failed reading rows: %w", err)
	}
	return list, nil
}

func (r *PostgresCommunicationRepository) UpdateAnnouncement(ctx context.Context, ann *domain.Announcement) error {
	classIDsJSON, _ := json.Marshal(ann.ClassIDs)
	attachmentURLsJSON, _ := json.Marshal(ann.AttachmentURLs)

	query := `
		UPDATE announcements
		SET title = $2, content = $3, priority = $4, target_audience = $5,
		    class_ids = $6, attachment_urls = $7, is_pinned = $8, expires_at = $9,
		    audiences = $11, updated_at = NOW()
		WHERE id = $1 AND school_id = $10
	`
	tag, err := r.db.Exec(ctx, query,
		ann.ID, ann.Title, ann.Content, string(ann.Priority), string(ann.TargetAudience),
		classIDsJSON, attachmentURLsJSON, ann.IsPinned, ann.ExpiresAt, ann.SchoolID,
		audienceStrings(ann.Audiences),
	)
	if err != nil {
		return fmt.Errorf("failed updating announcement: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return domain.ErrAnnouncementNotFound
	}
	return nil
}

// audienceStrings stores reader groups as text[]; nil becomes an empty array.
func audienceStrings(groups []domain.TargetAudience) []string {
	out := make([]string, 0, len(groups))
	for _, g := range groups {
		out = append(out, string(g))
	}
	return out
}

// audienceGroups reads a text[] column back into reader groups.
func audienceGroups(values []string) []domain.TargetAudience {
	out := make([]domain.TargetAudience, 0, len(values))
	for _, v := range values {
		out = append(out, domain.TargetAudience(v))
	}
	return out
}

func (r *PostgresCommunicationRepository) DeleteAnnouncement(ctx context.Context, schoolID string, id string) error {
	tag, err := r.db.Exec(ctx, `DELETE FROM announcements WHERE id = $1 AND school_id = $2`, id, schoolID)
	if err != nil {
		return fmt.Errorf("failed deleting announcement: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return domain.ErrAnnouncementNotFound
	}
	return nil
}

// -------------------------------------------------------------
// 2. Calendar Events
// -------------------------------------------------------------

func (r *PostgresCommunicationRepository) CreateCalendarEvent(ctx context.Context, event *domain.CalendarEvent) error {
	query := `
		INSERT INTO calendar_events (
			id, school_id, title, description, event_type, start_datetime,
			end_datetime, location, is_all_day, target_audience, created_by_user_id,
			created_at, updated_at
		)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13)
	`
	_, err := r.db.Exec(ctx, query,
		event.ID, event.SchoolID, event.Title, event.Description, string(event.EventType),
		event.StartDateTime, event.EndDateTime, event.Location, event.IsAllDay,
		string(event.TargetAudience), event.CreatedByUserID, event.CreatedAt, event.UpdatedAt,
	)
	if err != nil {
		return fmt.Errorf("failed inserting calendar event: %w", err)
	}
	return nil
}

func (r *PostgresCommunicationRepository) GetCalendarEvent(ctx context.Context, schoolID string, id string) (*domain.CalendarEvent, error) {
	query := `
		SELECT 
			id, school_id, title, COALESCE(description, ''), event_type,
			start_datetime, end_datetime, COALESCE(location, ''), is_all_day,
			target_audience, created_by_user_id, created_at, updated_at
		FROM calendar_events
		WHERE id = $1 AND school_id = $2
	`
	var e domain.CalendarEvent
	var typeStr, audStr string

	err := r.db.QueryRow(ctx, query, id, schoolID).Scan(
		&e.ID, &e.SchoolID, &e.Title, &e.Description, &typeStr,
		&e.StartDateTime, &e.EndDateTime, &e.Location, &e.IsAllDay,
		&audStr, &e.CreatedByUserID, &e.CreatedAt, &e.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, domain.ErrEventNotFound
		}
		return nil, fmt.Errorf("failed getting calendar event: %w", err)
	}
	e.EventType = domain.EventType(typeStr)
	e.TargetAudience = domain.TargetAudience(audStr)
	return &e, nil
}

func (r *PostgresCommunicationRepository) ListCalendarEvents(ctx context.Context, schoolID string, eventType string, startDate string, endDate string) ([]*domain.CalendarEvent, error) {
	query := `
		SELECT 
			id, school_id, title, COALESCE(description, ''), event_type,
			start_datetime, end_datetime, COALESCE(location, ''), is_all_day,
			target_audience, created_by_user_id, created_at, updated_at
		FROM calendar_events
		WHERE school_id = $1
		  AND ($2 = '' OR event_type = $2)
		  AND ($3 = '' OR end_datetime >= $3::timestamptz)
		  AND ($4 = '' OR start_datetime <= $4::timestamptz)
		ORDER BY start_datetime ASC
	`
	rows, err := r.db.Query(ctx, query, schoolID, eventType, startDate, endDate)
	if err != nil {
		return nil, fmt.Errorf("failed listing calendar events: %w", err)
	}
	defer rows.Close()

	var list []*domain.CalendarEvent
	for rows.Next() {
		var e domain.CalendarEvent
		var typeStr, audStr string
		if err := rows.Scan(
			&e.ID, &e.SchoolID, &e.Title, &e.Description, &typeStr,
			&e.StartDateTime, &e.EndDateTime, &e.Location, &e.IsAllDay,
			&audStr, &e.CreatedByUserID, &e.CreatedAt, &e.UpdatedAt,
		); err != nil {
			return nil, err
		}
		e.EventType = domain.EventType(typeStr)
		e.TargetAudience = domain.TargetAudience(audStr)
		list = append(list, &e)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("failed reading rows: %w", err)
	}
	return list, nil
}

func (r *PostgresCommunicationRepository) UpdateCalendarEvent(ctx context.Context, event *domain.CalendarEvent) error {
	query := `
		UPDATE calendar_events
		SET title = $2, description = $3, event_type = $4, start_datetime = $5,
		    end_datetime = $6, location = $7, is_all_day = $8, target_audience = $9,
		    updated_at = NOW()
		WHERE id = $1 AND school_id = $10
	`
	tag, err := r.db.Exec(ctx, query,
		event.ID, event.Title, event.Description, string(event.EventType), event.StartDateTime,
		event.EndDateTime, event.Location, event.IsAllDay, string(event.TargetAudience),
		event.SchoolID,
	)
	if err != nil {
		return fmt.Errorf("failed updating calendar event: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return domain.ErrEventNotFound
	}
	return nil
}

func (r *PostgresCommunicationRepository) DeleteCalendarEvent(ctx context.Context, schoolID string, id string) error {
	tag, err := r.db.Exec(ctx, `DELETE FROM calendar_events WHERE id = $1 AND school_id = $2`, id, schoolID)
	if err != nil {
		return fmt.Errorf("failed deleting calendar event: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return domain.ErrEventNotFound
	}
	return nil
}

// -------------------------------------------------------------
// 3. Direct Messaging (Teacher <-> Parent)
// -------------------------------------------------------------

func (r *PostgresCommunicationRepository) SendMessage(ctx context.Context, msg *domain.DirectMessage) error {
	query := `
		INSERT INTO direct_messages (
			id, school_id, sender_id, sender_name, sender_role,
			recipient_id, recipient_name, recipient_role, subject,
			content, attachment_url, is_read, created_at
		)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13)
	`
	_, err := r.db.Exec(ctx, query,
		msg.ID, msg.SchoolID, msg.SenderID, msg.SenderName, msg.SenderRole,
		msg.RecipientID, msg.RecipientName, msg.RecipientRole, msg.Subject,
		msg.Content, msg.AttachmentURL, msg.IsRead, msg.CreatedAt,
	)
	if err != nil {
		return fmt.Errorf("failed sending direct message: %w", err)
	}
	return nil
}

func (r *PostgresCommunicationRepository) GetMessage(ctx context.Context, schoolID string, id string) (*domain.DirectMessage, error) {
	query := `
		SELECT 
			id, school_id, sender_id, COALESCE(sender_name, ''), sender_role,
			recipient_id, COALESCE(recipient_name, ''), recipient_role,
			COALESCE(subject, ''), content, COALESCE(attachment_url, ''),
			is_read, read_at, created_at
		FROM direct_messages
		WHERE id = $1 AND school_id = $2
	`
	var m domain.DirectMessage
	err := r.db.QueryRow(ctx, query, id, schoolID).Scan(
		&m.ID, &m.SchoolID, &m.SenderID, &m.SenderName, &m.SenderRole,
		&m.RecipientID, &m.RecipientName, &m.RecipientRole,
		&m.Subject, &m.Content, &m.AttachmentURL,
		&m.IsRead, &m.ReadAt, &m.CreatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, domain.ErrDirectMessageNotFound
		}
		return nil, fmt.Errorf("failed getting direct message: %w", err)
	}
	return &m, nil
}

func (r *PostgresCommunicationRepository) ListConversation(ctx context.Context, schoolID string, user1ID string, user2ID string) ([]*domain.DirectMessage, error) {
	query := `
		SELECT 
			id, school_id, sender_id, COALESCE(sender_name, ''), sender_role,
			recipient_id, COALESCE(recipient_name, ''), recipient_role,
			COALESCE(subject, ''), content, COALESCE(attachment_url, ''),
			is_read, read_at, created_at
		FROM direct_messages
		WHERE school_id = $1
		  AND ((sender_id = $2 AND recipient_id = $3) OR (sender_id = $3 AND recipient_id = $2))
		ORDER BY created_at ASC
	`
	rows, err := r.db.Query(ctx, query, schoolID, user1ID, user2ID)
	if err != nil {
		return nil, fmt.Errorf("failed listing conversation messages: %w", err)
	}
	defer rows.Close()

	var list []*domain.DirectMessage
	for rows.Next() {
		var m domain.DirectMessage
		if err := rows.Scan(
			&m.ID, &m.SchoolID, &m.SenderID, &m.SenderName, &m.SenderRole,
			&m.RecipientID, &m.RecipientName, &m.RecipientRole,
			&m.Subject, &m.Content, &m.AttachmentURL,
			&m.IsRead, &m.ReadAt, &m.CreatedAt,
		); err != nil {
			return nil, err
		}
		list = append(list, &m)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("failed reading rows: %w", err)
	}
	return list, nil
}

func (r *PostgresCommunicationRepository) ListUserInbox(ctx context.Context, schoolID string, userID string) ([]*domain.DirectMessage, error) {
	query := `
		SELECT 
			id, school_id, sender_id, COALESCE(sender_name, ''), sender_role,
			recipient_id, COALESCE(recipient_name, ''), recipient_role,
			COALESCE(subject, ''), content, COALESCE(attachment_url, ''),
			is_read, read_at, created_at
		FROM direct_messages
		WHERE school_id = $1
		  AND (recipient_id = $2 OR sender_id = $2)
		ORDER BY created_at DESC
	`
	rows, err := r.db.Query(ctx, query, schoolID, userID)
	if err != nil {
		return nil, fmt.Errorf("failed listing user inbox: %w", err)
	}
	defer rows.Close()

	var list []*domain.DirectMessage
	for rows.Next() {
		var m domain.DirectMessage
		if err := rows.Scan(
			&m.ID, &m.SchoolID, &m.SenderID, &m.SenderName, &m.SenderRole,
			&m.RecipientID, &m.RecipientName, &m.RecipientRole,
			&m.Subject, &m.Content, &m.AttachmentURL,
			&m.IsRead, &m.ReadAt, &m.CreatedAt,
		); err != nil {
			return nil, err
		}
		list = append(list, &m)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("failed reading rows: %w", err)
	}
	return list, nil
}

func (r *PostgresCommunicationRepository) MarkMessageAsRead(ctx context.Context, schoolID string, id string, recipientID string) error {
	query := `
		UPDATE direct_messages
		SET is_read = TRUE, read_at = COALESCE(read_at, NOW())
		WHERE id = $1 AND school_id = $2 AND recipient_id = $3
	`
	tag, err := r.db.Exec(ctx, query, id, schoolID, recipientID)
	if err != nil {
		return fmt.Errorf("failed marking message as read: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return domain.ErrDirectMessageNotFound
	}
	return nil
}

// -------------------------------------------------------------
// 4. Class Stream Posts
// -------------------------------------------------------------

func (r *PostgresCommunicationRepository) CreateStreamPost(ctx context.Context, post *domain.ClassStreamPost) error {
	attachmentsJSON, _ := json.Marshal(post.AttachmentURLs)
	var secID *string
	if post.SectionID != "" {
		secID = &post.SectionID
	}

	query := `
		INSERT INTO class_stream_posts (
			id, school_id, class_id, section_id, teacher_id,
			teacher_name, title, content, attachment_urls, is_pinned,
			created_at, updated_at
		)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)
	`
	_, err := r.db.Exec(ctx, query,
		post.ID, post.SchoolID, post.ClassID, secID, post.TeacherID,
		post.TeacherName, post.Title, post.Content, attachmentsJSON, post.IsPinned,
		post.CreatedAt, post.UpdatedAt,
	)
	if err != nil {
		return fmt.Errorf("failed inserting class stream post: %w", err)
	}
	return nil
}

func (r *PostgresCommunicationRepository) GetStreamPost(ctx context.Context, schoolID string, id string) (*domain.ClassStreamPost, error) {
	query := `
		SELECT 
			id, school_id, class_id, COALESCE(section_id, ''), teacher_id,
			COALESCE(teacher_name, ''), title, content, attachment_urls, is_pinned,
			created_at, updated_at
		FROM class_stream_posts
		WHERE id = $1 AND school_id = $2
	`
	var p domain.ClassStreamPost
	var attachJSON []byte
	err := r.db.QueryRow(ctx, query, id, schoolID).Scan(
		&p.ID, &p.SchoolID, &p.ClassID, &p.SectionID, &p.TeacherID,
		&p.TeacherName, &p.Title, &p.Content, &attachJSON, &p.IsPinned,
		&p.CreatedAt, &p.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, domain.ErrStreamPostNotFound
		}
		return nil, fmt.Errorf("failed getting class stream post: %w", err)
	}
	_ = json.Unmarshal(attachJSON, &p.AttachmentURLs)
	if p.AttachmentURLs == nil {
		p.AttachmentURLs = []string{}
	}
	return &p, nil
}

func (r *PostgresCommunicationRepository) ListStreamPosts(ctx context.Context, schoolID string, classID string, sectionID string) ([]*domain.ClassStreamPost, error) {
	query := `
		SELECT 
			id, school_id, class_id, COALESCE(section_id, ''), teacher_id,
			COALESCE(teacher_name, ''), title, content, attachment_urls, is_pinned,
			created_at, updated_at
		FROM class_stream_posts
		WHERE school_id = $1
		  AND class_id = $2
		  AND (section_id = $3 OR $3 = '' OR section_id IS NULL)
		ORDER BY is_pinned DESC, created_at DESC
	`
	rows, err := r.db.Query(ctx, query, schoolID, classID, sectionID)
	if err != nil {
		return nil, fmt.Errorf("failed listing class stream posts: %w", err)
	}
	defer rows.Close()

	var list []*domain.ClassStreamPost
	for rows.Next() {
		var p domain.ClassStreamPost
		var attachJSON []byte
		if err := rows.Scan(
			&p.ID, &p.SchoolID, &p.ClassID, &p.SectionID, &p.TeacherID,
			&p.TeacherName, &p.Title, &p.Content, &attachJSON, &p.IsPinned,
			&p.CreatedAt, &p.UpdatedAt,
		); err != nil {
			return nil, err
		}
		_ = json.Unmarshal(attachJSON, &p.AttachmentURLs)
		if p.AttachmentURLs == nil {
			p.AttachmentURLs = []string{}
		}
		if p.AttachmentURLs == nil {
			p.AttachmentURLs = []string{}
		}
		list = append(list, &p)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("failed reading rows: %w", err)
	}
	return list, nil
}

func (r *PostgresCommunicationRepository) DeleteStreamPost(ctx context.Context, schoolID string, id string) error {
	tag, err := r.db.Exec(ctx, `DELETE FROM class_stream_posts WHERE id = $1 AND school_id = $2`, id, schoolID)
	if err != nil {
		return fmt.Errorf("failed deleting class stream post: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return domain.ErrStreamPostNotFound
	}
	return nil
}
