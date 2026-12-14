package infrastructure

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/ratanachh/skool-management/internal/notification/domain"
)

// PostgresPushRepository stores push subscriptions and notification preferences in PostgreSQL.
type PostgresPushRepository struct {
	pool *pgxpool.Pool
}

// NewPostgresPushRepository creates a push repository backed by pool.
func NewPostgresPushRepository(pool *pgxpool.Pool) (*PostgresPushRepository, error) {
	if pool == nil {
		return nil, errors.New("postgres connection pool is nil")
	}
	return &PostgresPushRepository{pool: pool}, nil
}

// UpsertPushSubscription stores a push subscription. Re-posting the same endpoint updates the
// row in place only when school_id and user_id match; when only school_id matches, the row is
// replaced for the caller; when another school holds the endpoint, ErrPushEndpointConflict is returned.
func (r *PostgresPushRepository) UpsertPushSubscription(ctx context.Context, sub *domain.PushSubscription) (domain.UpsertPushSubscriptionOutcome, error) {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return 0, fmt.Errorf("begin push upsert tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// Insert atomically first so concurrent first-time POSTs of the same endpoint never fail with 23505.
	for attempt := 0; attempt < 2; attempt++ {
		tag, err := tx.Exec(ctx, `
			INSERT INTO push_subscriptions (
				id, school_id, user_id, endpoint, p256dh, auth,
				user_agent_label, locale, vapid_key_id, role, created_at, failure_count
			) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, 0)
			ON CONFLICT (endpoint) DO NOTHING`,
			sub.ID, sub.SchoolID, sub.UserID, sub.Endpoint, sub.P256dh, sub.Auth,
			sub.UserAgentLabel, sub.Locale, sub.VAPIDKeyID, string(sub.Role), sub.CreatedAt,
		)
		if err != nil {
			return 0, fmt.Errorf("insert push subscription: %w", err)
		}
		if tag.RowsAffected() == 1 {
			if err := tx.Commit(ctx); err != nil {
				return 0, fmt.Errorf("commit push insert: %w", err)
			}
			return domain.PushSubscriptionCreated, nil
		}

		var existingID, existingSchoolID, existingUserID string
		var existingCreatedAt time.Time
		err = tx.QueryRow(ctx, `
			SELECT id, school_id, user_id, created_at
			FROM push_subscriptions
			WHERE endpoint = $1
			FOR UPDATE`,
			sub.Endpoint,
		).Scan(&existingID, &existingSchoolID, &existingUserID, &existingCreatedAt)
		if errors.Is(err, pgx.ErrNoRows) {
			// Concurrent delete between ON CONFLICT and SELECT FOR UPDATE; retry insert once.
			continue
		}
		if err != nil {
			return 0, fmt.Errorf("lookup push endpoint: %w", err)
		}

		if existingSchoolID != sub.SchoolID {
			return 0, domain.ErrPushEndpointConflict
		}

		if existingUserID == sub.UserID {
			if _, err := tx.Exec(ctx, `
				UPDATE push_subscriptions
				SET p256dh = $1,
				    auth = $2,
				    user_agent_label = $3,
				    locale = $4,
				    vapid_key_id = $5,
				    role = $6,
				    failure_count = 0
				WHERE id = $7 AND school_id = $8 AND user_id = $9`,
				sub.P256dh, sub.Auth, sub.UserAgentLabel, sub.Locale, sub.VAPIDKeyID, string(sub.Role),
				existingID, sub.SchoolID, sub.UserID,
			); err != nil {
				return 0, fmt.Errorf("update push subscription: %w", err)
			}
			sub.ID = existingID
			sub.CreatedAt = existingCreatedAt
			if err := tx.Commit(ctx); err != nil {
				return 0, fmt.Errorf("commit push update: %w", err)
			}
			return domain.PushSubscriptionUpdated, nil
		}

		// Same school, different user (shared device): replace the existing row for the caller.
		if _, err := tx.Exec(ctx, `
			UPDATE push_subscriptions
			SET id = $1,
			    user_id = $2,
			    p256dh = $3,
			    auth = $4,
			    user_agent_label = $5,
			    locale = $6,
			    vapid_key_id = $7,
			    role = $8,
			    created_at = $9,
			    last_success_at = NULL,
			    failure_count = 0
			WHERE id = $10 AND school_id = $11`,
			sub.ID, sub.UserID, sub.P256dh, sub.Auth, sub.UserAgentLabel, sub.Locale,
			sub.VAPIDKeyID, string(sub.Role), sub.CreatedAt, existingID, sub.SchoolID,
		); err != nil {
			return 0, fmt.Errorf("replace same-school push subscription: %w", err)
		}
		if err := tx.Commit(ctx); err != nil {
			return 0, fmt.Errorf("commit push replace: %w", err)
		}
		return domain.PushSubscriptionCreated, nil
	}

	return 0, fmt.Errorf("upsert push subscription: exhausted retries")
}

// DeletePushSubscription removes a subscription owned by userID in schoolID.
func (r *PostgresPushRepository) DeletePushSubscription(ctx context.Context, schoolID string, userID string, endpoint string) error {
	if _, err := r.pool.Exec(ctx, `
		DELETE FROM push_subscriptions
		WHERE school_id = $1 AND user_id = $2 AND endpoint = $3`,
		schoolID, userID, endpoint,
	); err != nil {
		return fmt.Errorf("delete push subscription: %w", err)
	}
	return nil
}

// ListPushSubscriptions returns the caller's own subscriptions in schoolID without endpoints or keys.
func (r *PostgresPushRepository) ListPushSubscriptions(ctx context.Context, schoolID string, userID string) ([]domain.PushSubscriptionSummary, error) {
	rows, err := r.pool.Query(ctx, `
		SELECT id, user_agent_label, locale, created_at, last_success_at
		FROM push_subscriptions
		WHERE school_id = $1 AND user_id = $2
		ORDER BY created_at DESC, id ASC`,
		schoolID, userID,
	)
	if err != nil {
		return nil, fmt.Errorf("list push subscriptions: %w", err)
	}
	defer rows.Close()

	var list []domain.PushSubscriptionSummary
	for rows.Next() {
		var item domain.PushSubscriptionSummary
		if err := rows.Scan(&item.SubscriptionID, &item.UserAgentLabel, &item.Locale, &item.CreatedAt, &item.LastSuccessAt); err != nil {
			return nil, fmt.Errorf("scan push subscription: %w", err)
		}
		list = append(list, item)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate push subscriptions: %w", err)
	}
	if list == nil {
		list = []domain.PushSubscriptionSummary{}
	}
	return list, nil
}

// GetPreferences returns saved notification preference overrides for userID in schoolID.
func (r *PostgresPushRepository) GetPreferences(ctx context.Context, schoolID string, userID string) ([]domain.NotificationPreferenceRecord, error) {
	rows, err := r.pool.Query(ctx, `
		SELECT school_id, user_id, event, enabled, updated_at
		FROM notification_preferences
		WHERE school_id = $1 AND user_id = $2`,
		schoolID, userID,
	)
	if err != nil {
		return nil, fmt.Errorf("get notification preferences: %w", err)
	}
	defer rows.Close()

	var out []domain.NotificationPreferenceRecord
	for rows.Next() {
		var rec domain.NotificationPreferenceRecord
		var evt string
		if err := rows.Scan(&rec.SchoolID, &rec.UserID, &evt, &rec.Enabled, &rec.UpdatedAt); err != nil {
			return nil, fmt.Errorf("scan notification preference: %w", err)
		}
		rec.Event = domain.NotificationEvent(evt)
		out = append(out, rec)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate notification preferences: %w", err)
	}
	return out, nil
}

// SetPreferences upserts notification preference overrides for userID in schoolID.
func (r *PostgresPushRepository) SetPreferences(ctx context.Context, schoolID string, userID string, prefs []domain.NotificationPreferenceRecord) error {
	if len(prefs) == 0 {
		return nil
	}
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin preferences tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	for _, pref := range prefs {
		if _, err := tx.Exec(ctx, `
			INSERT INTO notification_preferences (school_id, user_id, event, enabled, updated_at)
			VALUES ($1, $2, $3, $4, NOW())
			ON CONFLICT (school_id, user_id, event)
			DO UPDATE SET enabled = EXCLUDED.enabled, updated_at = NOW()`,
			schoolID, userID, string(pref.Event), pref.Enabled,
		); err != nil {
			return fmt.Errorf("upsert notification preference %s: %w", pref.Event, err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit preferences tx: %w", err)
	}
	return nil
}
