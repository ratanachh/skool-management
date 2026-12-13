package infrastructure

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/ratanachh/skool-management/internal/notification/domain"
)

// PostgresPushRepository stores Web Push subscriptions and per-event notification preferences.
type PostgresPushRepository struct {
	pool *pgxpool.Pool
}

// NewPostgresPushRepository creates a PostgreSQL-backed PushRepository.
func NewPostgresPushRepository(pool *pgxpool.Pool) (*PostgresPushRepository, error) {
	if pool == nil {
		return nil, errors.New("pool is required")
	}
	return &PostgresPushRepository{pool: pool}, nil
}

// UpsertSubscription inserts or updates a subscription within the caller's school_id.
// Returns domain.ErrPushEndpointConflict if the endpoint is held by a different school.
func (r *PostgresPushRepository) UpsertSubscription(ctx context.Context, sub *domain.PushSubscription) error {
	var existingSchoolID string
	err := r.pool.QueryRow(ctx, `SELECT school_id FROM push_subscriptions WHERE endpoint = $1`, sub.Endpoint).Scan(&existingSchoolID)
	if err == nil && existingSchoolID != sub.SchoolID {
		return domain.ErrPushEndpointConflict
	}
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return fmt.Errorf("check push endpoint ownership: %w", err)
	}

	const q = `
		INSERT INTO push_subscriptions (id, school_id, user_id, endpoint, p256dh, auth, user_agent, locale, vapid_key_id, role)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
		ON CONFLICT (endpoint) DO UPDATE SET
			user_id = EXCLUDED.user_id,
			p256dh = EXCLUDED.p256dh,
			auth = EXCLUDED.auth,
			user_agent = EXCLUDED.user_agent,
			locale = EXCLUDED.locale,
			vapid_key_id = EXCLUDED.vapid_key_id,
			role = EXCLUDED.role,
			failure_count = 0
		WHERE push_subscriptions.school_id = EXCLUDED.school_id
		RETURNING id, created_at
	`
	if err := r.pool.QueryRow(ctx, q,
		sub.ID, sub.SchoolID, sub.UserID, sub.Endpoint, sub.P256DH, sub.Auth,
		sub.UserAgent, sub.Locale, sub.VAPIDKeyID, sub.Role,
	).Scan(&sub.ID, &sub.CreatedAt); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return domain.ErrPushEndpointConflict
		}
		return fmt.Errorf("upsert push subscription: %w", err)
	}
	return nil
}

// ListSubscriptions returns all push subscriptions belonging to (schoolID, userID).
func (r *PostgresPushRepository) ListSubscriptions(ctx context.Context, schoolID string, userID string) ([]domain.PushSubscription, error) {
	const q = `
		SELECT id, school_id, user_id, endpoint, user_agent, locale, vapid_key_id, role, created_at, last_success_at, failure_count
		FROM push_subscriptions
		WHERE school_id = $1 AND user_id = $2
		ORDER BY created_at DESC
	`
	rows, err := r.pool.Query(ctx, q, schoolID, userID)
	if err != nil {
		return nil, fmt.Errorf("list push subscriptions: %w", err)
	}
	defer rows.Close()

	out := make([]domain.PushSubscription, 0)
	for rows.Next() {
		var s domain.PushSubscription
		if err := rows.Scan(&s.ID, &s.SchoolID, &s.UserID, &s.Endpoint, &s.UserAgent, &s.Locale, &s.VAPIDKeyID, &s.Role, &s.CreatedAt, &s.LastSuccessAt, &s.FailureCount); err != nil {
			return nil, fmt.Errorf("scan push subscription: %w", err)
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// DeleteSubscription removes a push subscription owned by (schoolID, userID).
func (r *PostgresPushRepository) DeleteSubscription(ctx context.Context, schoolID string, userID string, endpoint string) error {
	tag, err := r.pool.Exec(ctx, `DELETE FROM push_subscriptions WHERE school_id = $1 AND user_id = $2 AND endpoint = $3`, schoolID, userID, endpoint)
	if err != nil {
		return fmt.Errorf("delete push subscription: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return domain.ErrPushSubscriptionMissing
	}
	return nil
}

// GetPreferences returns stored preference rows for (schoolID, userID).
func (r *PostgresPushRepository) GetPreferences(ctx context.Context, schoolID string, userID string) ([]domain.NotificationPreference, error) {
	const q = `
		SELECT school_id, user_id, event, enabled, updated_at
		FROM notification_preferences
		WHERE school_id = $1 AND user_id = $2
		ORDER BY event
	`
	rows, err := r.pool.Query(ctx, q, schoolID, userID)
	if err != nil {
		return nil, fmt.Errorf("get notification preferences: %w", err)
	}
	defer rows.Close()

	out := make([]domain.NotificationPreference, 0)
	for rows.Next() {
		var p domain.NotificationPreference
		if err := rows.Scan(&p.SchoolID, &p.UserID, &p.Event, &p.Enabled, &p.UpdatedAt); err != nil {
			return nil, fmt.Errorf("scan notification preference: %w", err)
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// SetPreferences upserts notification preferences for (schoolID, userID).
func (r *PostgresPushRepository) SetPreferences(ctx context.Context, schoolID string, userID string, prefs []domain.NotificationPreferenceItem) error {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin preferences tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	const q = `
		INSERT INTO notification_preferences (school_id, user_id, event, enabled, updated_at)
		VALUES ($1, $2, $3, $4, NOW())
		ON CONFLICT (school_id, user_id, event) DO UPDATE SET
			enabled = EXCLUDED.enabled,
			updated_at = NOW()
	`
	for _, item := range prefs {
		if _, err := tx.Exec(ctx, q, schoolID, userID, item.Event, item.Enabled); err != nil {
			return fmt.Errorf("upsert preference %s: %w", item.Event, err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit preferences tx: %w", err)
	}
	return nil
}
