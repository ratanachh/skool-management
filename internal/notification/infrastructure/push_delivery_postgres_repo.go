package infrastructure

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/ratanachh/skool-management/internal/notification/domain"
	"github.com/ratanachh/skool-management/pkg/rbac"
)

// The methods below implement domain.PushDeliveryRepository. Every query names one school_id.

// ListSubscriptionsForUsers returns the push subscriptions of userIDs in schoolID, keys included,
// for sending. Rows of the same users in another school are never returned.
func (r *PostgresPushRepository) ListSubscriptionsForUsers(ctx context.Context, schoolID string, userIDs []string) ([]domain.PushSubscription, error) {
	if len(userIDs) == 0 {
		return []domain.PushSubscription{}, nil
	}
	return r.querySubscriptions(ctx, "list push subscriptions for users", `
		SELECT id, school_id, user_id, endpoint, p256dh, auth, locale, vapid_key_id, role,
			created_at, last_success_at, failure_count
		FROM push_subscriptions
		WHERE school_id = $1 AND user_id = ANY($2)
		ORDER BY user_id ASC, created_at ASC, id ASC`,
		schoolID, userIDs,
	)
}

// ListSubscriptionsForRoles returns the push subscriptions in schoolID stored with one of roles (a
// noticeboard audience), keys included, for sending.
func (r *PostgresPushRepository) ListSubscriptionsForRoles(ctx context.Context, schoolID string, roles []rbac.Role) ([]domain.PushSubscription, error) {
	if len(roles) == 0 {
		return []domain.PushSubscription{}, nil
	}
	names := make([]string, 0, len(roles))
	for _, role := range roles {
		names = append(names, string(role))
	}
	return r.querySubscriptions(ctx, "list push subscriptions for roles", `
		SELECT id, school_id, user_id, endpoint, p256dh, auth, locale, vapid_key_id, role,
			created_at, last_success_at, failure_count
		FROM push_subscriptions
		WHERE school_id = $1 AND role = ANY($2)
		ORDER BY user_id ASC, created_at ASC, id ASC`,
		schoolID, names,
	)
}

// querySubscriptions runs a subscription query whose columns are those of the two lists above.
func (r *PostgresPushRepository) querySubscriptions(ctx context.Context, what string, query string, args ...any) ([]domain.PushSubscription, error) {
	rows, err := r.pool.Query(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", what, err)
	}
	defer rows.Close()

	subs := []domain.PushSubscription{}
	for rows.Next() {
		var sub domain.PushSubscription
		var role string
		if err := rows.Scan(&sub.ID, &sub.SchoolID, &sub.UserID, &sub.Endpoint, &sub.P256dh, &sub.Auth,
			&sub.Locale, &sub.VAPIDKeyID, &role, &sub.CreatedAt, &sub.LastSuccessAt, &sub.FailureCount); err != nil {
			return nil, fmt.Errorf("%s: scan: %w", what, err)
		}
		sub.Role = rbac.Role(role)
		subs = append(subs, sub)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("%s: iterate: %w", what, err)
	}
	return subs, nil
}

// PreferenceOverrides returns the saved choice for event of those userIDs in schoolID that saved one.
func (r *PostgresPushRepository) PreferenceOverrides(ctx context.Context, schoolID string, event domain.NotificationEvent, userIDs []string) (map[string]bool, error) {
	overrides := map[string]bool{}
	if len(userIDs) == 0 {
		return overrides, nil
	}
	rows, err := r.pool.Query(ctx, `
		SELECT user_id, enabled
		FROM notification_preferences
		WHERE school_id = $1 AND event = $2 AND user_id = ANY($3)`,
		schoolID, string(event), userIDs,
	)
	if err != nil {
		return nil, fmt.Errorf("list preference overrides: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var userID string
		var enabled bool
		if err := rows.Scan(&userID, &enabled); err != nil {
			return nil, fmt.Errorf("scan preference override: %w", err)
		}
		overrides[userID] = enabled
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate preference overrides: %w", err)
	}
	return overrides, nil
}

// ClaimDelivery inserts the delivery record before anything is sent (F-13a). Only the call that
// inserted the row may send, so a redelivered or concurrently handled event never sends twice.
func (r *PostgresPushRepository) ClaimDelivery(ctx context.Context, schoolID string, dedupKey string) (bool, error) {
	var claimed string
	err := r.pool.QueryRow(ctx, `
		INSERT INTO push_deliveries (school_id, dedup_key)
		VALUES ($1, $2)
		ON CONFLICT (school_id, dedup_key) DO NOTHING
		RETURNING dedup_key`,
		schoolID, dedupKey,
	).Scan(&claimed)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("claim push delivery: %w", err)
	}
	return true, nil
}

// ClaimRepeatingDelivery claims a reminder that may be sent again once interval has passed since the
// last one: a new key inserts, an old enough row is moved to now, anything else claims nothing.
func (r *PostgresPushRepository) ClaimRepeatingDelivery(ctx context.Context, schoolID string, dedupKey string, interval time.Duration) (bool, error) {
	var claimed string
	err := r.pool.QueryRow(ctx, `
		INSERT INTO push_deliveries (school_id, dedup_key)
		VALUES ($1, $2)
		ON CONFLICT (school_id, dedup_key) DO UPDATE SET sent_at = NOW()
		WHERE push_deliveries.school_id = EXCLUDED.school_id
		  AND push_deliveries.sent_at < NOW() - make_interval(secs => $3)
		RETURNING dedup_key`,
		schoolID, dedupKey, interval.Seconds(),
	).Scan(&claimed)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("claim repeating push delivery: %w", err)
	}
	return true, nil
}

// MarkPushSuccess records a delivered push.
func (r *PostgresPushRepository) MarkPushSuccess(ctx context.Context, schoolID string, subscriptionID string) error {
	if _, err := r.pool.Exec(ctx, `
		UPDATE push_subscriptions SET last_success_at = NOW(), failure_count = 0
		WHERE school_id = $1 AND id = $2`,
		schoolID, subscriptionID,
	); err != nil {
		return fmt.Errorf("mark push success: %w", err)
	}
	return nil
}

// MarkPushFailure counts a failed push.
func (r *PostgresPushRepository) MarkPushFailure(ctx context.Context, schoolID string, subscriptionID string) error {
	if _, err := r.pool.Exec(ctx, `
		UPDATE push_subscriptions SET failure_count = failure_count + 1
		WHERE school_id = $1 AND id = $2`,
		schoolID, subscriptionID,
	); err != nil {
		return fmt.Errorf("mark push failure: %w", err)
	}
	return nil
}

// DeletePushSubscriptionByID removes one subscription of schoolID.
func (r *PostgresPushRepository) DeletePushSubscriptionByID(ctx context.Context, schoolID string, subscriptionID string) error {
	if _, err := r.pool.Exec(ctx, `
		DELETE FROM push_subscriptions WHERE school_id = $1 AND id = $2`,
		schoolID, subscriptionID,
	); err != nil {
		return fmt.Errorf("delete gone push subscription: %w", err)
	}
	return nil
}

// ListPushSchools lists the schools with push subscriptions or delivery records, so the sweep can
// work one school at a time.
func (r *PostgresPushRepository) ListPushSchools(ctx context.Context) ([]string, error) {
	return r.listStrings(ctx, "list push schools", `
		SELECT school_id FROM push_subscriptions
		UNION
		SELECT school_id FROM push_deliveries
		ORDER BY 1`)
}

// ListSubscribedUsers lists the distinct users of schoolID that have a subscription.
func (r *PostgresPushRepository) ListSubscribedUsers(ctx context.Context, schoolID string) ([]string, error) {
	return r.listStrings(ctx, "list subscribed users", `
		SELECT DISTINCT user_id FROM push_subscriptions WHERE school_id = $1 ORDER BY user_id`, schoolID)
}

// DeleteUserPushSubscriptions removes every subscription of userID in schoolID.
func (r *PostgresPushRepository) DeleteUserPushSubscriptions(ctx context.Context, schoolID string, userID string) (int64, error) {
	tag, err := r.pool.Exec(ctx, `
		DELETE FROM push_subscriptions WHERE school_id = $1 AND user_id = $2`,
		schoolID, userID,
	)
	if err != nil {
		return 0, fmt.Errorf("delete user push subscriptions: %w", err)
	}
	return tag.RowsAffected(), nil
}

// PruneDeliveries removes delivery records of schoolID sent before cutoff.
func (r *PostgresPushRepository) PruneDeliveries(ctx context.Context, schoolID string, cutoff time.Time) (int64, error) {
	tag, err := r.pool.Exec(ctx, `
		DELETE FROM push_deliveries WHERE school_id = $1 AND sent_at < $2`,
		schoolID, cutoff,
	)
	if err != nil {
		return 0, fmt.Errorf("prune push deliveries: %w", err)
	}
	return tag.RowsAffected(), nil
}

// DeleteFailingSubscriptions removes subscriptions of schoolID that failed at least minFailures times
// and neither succeeded nor were created since cutoff.
func (r *PostgresPushRepository) DeleteFailingSubscriptions(ctx context.Context, schoolID string, minFailures int, cutoff time.Time) (int64, error) {
	tag, err := r.pool.Exec(ctx, `
		DELETE FROM push_subscriptions
		WHERE school_id = $1 AND failure_count >= $2
		  AND COALESCE(last_success_at, created_at) < $3`,
		schoolID, minFailures, cutoff,
	)
	if err != nil {
		return 0, fmt.Errorf("delete failing push subscriptions: %w", err)
	}
	return tag.RowsAffected(), nil
}

func (r *PostgresPushRepository) listStrings(ctx context.Context, what string, query string, args ...any) ([]string, error) {
	rows, err := r.pool.Query(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", what, err)
	}
	values, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, fmt.Errorf("%s: %w", what, err)
	}
	return values, nil
}
