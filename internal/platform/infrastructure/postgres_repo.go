package infrastructure

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/ratanachh/skool-management/internal/platform/domain"
)

const GlobalSettingsID = "global_settings"

// Querier is the subset of *pgxpool.Pool's execution methods this repository needs. Both
// *pgxpool.Pool and pgx.Tx satisfy it, which is what lets RunInTx swap in a transaction without
// touching any SQL statement in this file.
type Querier interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

// PostgresPlatformRepository provides PostgreSQL storage for global settings and analytics
type PostgresPlatformRepository struct {
	db   Querier
	pool *pgxpool.Pool
}

func NewPostgresPlatformRepository(ctx context.Context, pool *pgxpool.Pool) (*PostgresPlatformRepository, error) {
	if pool == nil {
		return nil, errors.New("postgres connection pool is nil")
	}
	return &PostgresPlatformRepository{db: pool, pool: pool}, nil
}

// RunInTx begins a transaction, hands fn a repository bound to that transaction plus the raw
// pgx.Tx, so an outbox.Store can append an event row in the same transaction as the business
// write. Commits on success, rolls back on any error returned by fn.
func (r *PostgresPlatformRepository) RunInTx(ctx context.Context, fn func(ctx context.Context, txRepo domain.PlatformRepository, tx pgx.Tx) error) error {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("failed to begin transaction: %w", err)
	}
	txRepo := &PostgresPlatformRepository{db: tx, pool: r.pool}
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

func (r *PostgresPlatformRepository) GetSettings(ctx context.Context) (*domain.PlatformSettings, error) {
	query := `
		SELECT id, general, security_policy, storage_config, subscription_defaults, feature_flags,
		       smtp_config, sms_config, localization, maintenance, backup_schedule, updated_at
		FROM platform_settings
		WHERE id = $1
	`
	var (
		id            string
		generalBytes  []byte
		securityBytes []byte
		storageBytes  []byte
		subBytes      []byte
		flagsBytes    []byte
		smtpBytes     []byte
		smsBytes      []byte
		locBytes      []byte
		maintBytes    []byte
		backupBytes   []byte
		updatedAt     time.Time
	)

	err := r.db.QueryRow(ctx, query, GlobalSettingsID).Scan(
		&id,
		&generalBytes,
		&securityBytes,
		&storageBytes,
		&subBytes,
		&flagsBytes,
		&smtpBytes,
		&smsBytes,
		&locBytes,
		&maintBytes,
		&backupBytes,
		&updatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, domain.ErrSettingsNotFound
		}
		return nil, fmt.Errorf("failed to query platform settings: %w", err)
	}

	settings := &domain.PlatformSettings{
		ID:           id,
		FeatureFlags: make(map[string]bool),
		UpdatedAt:    updatedAt,
	}

	_ = json.Unmarshal(generalBytes, &settings.General)
	_ = json.Unmarshal(securityBytes, &settings.Security)
	_ = json.Unmarshal(storageBytes, &settings.Storage)
	_ = json.Unmarshal(subBytes, &settings.Subscription)
	_ = json.Unmarshal(flagsBytes, &settings.FeatureFlags)
	_ = json.Unmarshal(smtpBytes, &settings.SMTP)
	_ = json.Unmarshal(smsBytes, &settings.SMS)
	_ = json.Unmarshal(locBytes, &settings.Localization)
	_ = json.Unmarshal(maintBytes, &settings.Maintenance)
	_ = json.Unmarshal(backupBytes, &settings.BackupSchedule)

	return settings, nil
}

func (r *PostgresPlatformRepository) SaveSettings(ctx context.Context, settings *domain.PlatformSettings) error {
	generalBytes, _ := json.Marshal(settings.General)
	securityBytes, _ := json.Marshal(settings.Security)
	storageBytes, _ := json.Marshal(settings.Storage)
	subBytes, _ := json.Marshal(settings.Subscription)
	flagsBytes, _ := json.Marshal(settings.FeatureFlags)
	smtpBytes, _ := json.Marshal(settings.SMTP)
	smsBytes, _ := json.Marshal(settings.SMS)
	locBytes, _ := json.Marshal(settings.Localization)
	maintBytes, _ := json.Marshal(settings.Maintenance)
	backupBytes, _ := json.Marshal(settings.BackupSchedule)

	query := `
		INSERT INTO platform_settings (
			id, general, security_policy, storage_config, subscription_defaults, feature_flags,
			smtp_config, sms_config, localization, maintenance, backup_schedule, updated_at
		)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, NOW())
		ON CONFLICT (id) DO UPDATE SET
			general = EXCLUDED.general,
			security_policy = EXCLUDED.security_policy,
			storage_config = EXCLUDED.storage_config,
			subscription_defaults = EXCLUDED.subscription_defaults,
			feature_flags = EXCLUDED.feature_flags,
			smtp_config = EXCLUDED.smtp_config,
			sms_config = EXCLUDED.sms_config,
			localization = EXCLUDED.localization,
			maintenance = EXCLUDED.maintenance,
			backup_schedule = EXCLUDED.backup_schedule,
			updated_at = NOW()
	`

	_, err := r.db.Exec(ctx, query,
		GlobalSettingsID,
		generalBytes,
		securityBytes,
		storageBytes,
		subBytes,
		flagsBytes,
		smtpBytes,
		smsBytes,
		locBytes,
		maintBytes,
		backupBytes,
	)
	if err != nil {
		return fmt.Errorf("failed to save platform settings: %w", err)
	}
	return nil
}

func (r *PostgresPlatformRepository) GetAnalyticsKPIs(ctx context.Context) (*domain.PlatformAnalyticsKPIs, error) {
	kpis := &domain.PlatformAnalyticsKPIs{
		CalculatedAt: time.Now(),
	}

	// 1. Query School Tenant Metrics
	tenantQuery := `
		SELECT 
			COUNT(*),
			COUNT(*) FILTER (WHERE status = 'ACTIVE'),
			COUNT(*) FILTER (WHERE status = 'TRIAL'),
			COUNT(*) FILTER (WHERE status = 'SUSPENDED'),
			COUNT(*) FILTER (WHERE status = 'DEACTIVATED'),
			COUNT(*) FILTER (WHERE created_at >= NOW() - INTERVAL '30 days')
		FROM tenants
	`
	err := r.db.QueryRow(ctx, tenantQuery).Scan(
		&kpis.TotalSchools,
		&kpis.ActiveSchools,
		&kpis.TrialSchools,
		&kpis.SuspendedSchools,
		&kpis.DeactivatedSchools,
		&kpis.MonthlyNewSchools,
	)
	if err != nil {
		return nil, fmt.Errorf("failed to aggregate tenant metrics: %w", err)
	}

	// 2. Query User Metrics (Students, Teachers, Parents, Admins, DAU) if table exists
	var usersTableExists bool
	_ = r.db.QueryRow(ctx, "SELECT to_regclass('public.users') IS NOT NULL").Scan(&usersTableExists)
	if usersTableExists {
		userQuery := `
			SELECT
				COUNT(*) FILTER (WHERE role = 'STUDENT'),
				COUNT(*) FILTER (WHERE role = 'TEACHER'),
				COUNT(*) FILTER (WHERE role = 'PARENT'),
				COUNT(*) FILTER (WHERE role = 'SCHOOL_ADMIN' OR role = 'SUPER_ADMIN'),
				COUNT(*) FILTER (WHERE last_login_at >= NOW() - INTERVAL '24 hours'),
				COUNT(*) FILTER (WHERE role = 'STUDENT' AND created_at >= NOW() - INTERVAL '30 days')
			FROM users
		`
		_ = r.db.QueryRow(ctx, userQuery).Scan(
			&kpis.TotalStudents,
			&kpis.TotalTeachers,
			&kpis.TotalParents,
			&kpis.TotalAdmins,
			&kpis.DailyActiveUsers,
			&kpis.MonthlyNewStudents,
		)
	}

	// 3. Compute Enrollment Growth Pct
	if kpis.TotalStudents > 0 && kpis.MonthlyNewStudents > 0 {
		previousStudents := kpis.TotalStudents - kpis.MonthlyNewStudents
		if previousStudents > 0 {
			kpis.EnrollmentGrowthPct = (float64(kpis.MonthlyNewStudents) / float64(previousStudents)) * 100.0
		} else {
			kpis.EnrollmentGrowthPct = 100.0
		}
	}

	return kpis, nil
}

func (r *PostgresPlatformRepository) RecordActivity(ctx context.Context, event *domain.SystemActivityEvent) error {
	metaBytes, _ := json.Marshal(event.Metadata)
	query := `
		INSERT INTO platform_activity_events (id, event_type, description, tenant_id, actor_id, actor_name, metadata, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
	`
	_, err := r.db.Exec(ctx, query,
		event.ID,
		event.EventType,
		event.Description,
		event.TenantID,
		event.ActorID,
		event.ActorName,
		metaBytes,
		event.CreatedAt,
	)
	if err != nil {
		return fmt.Errorf("failed to record platform activity: %w", err)
	}
	return nil
}

func (r *PostgresPlatformRepository) ListActivities(ctx context.Context, offset int, limit int) ([]*domain.SystemActivityEvent, int64, error) {
	var total int64
	countErr := r.db.QueryRow(ctx, "SELECT COUNT(*) FROM platform_activity_events").Scan(&total)
	if countErr != nil {
		return nil, 0, fmt.Errorf("failed to count activity events: %w", countErr)
	}

	query := `
		SELECT id, event_type, description, COALESCE(tenant_id, ''), COALESCE(actor_id, ''), COALESCE(actor_name, ''), metadata, created_at
		FROM platform_activity_events
		ORDER BY created_at DESC
		LIMIT $1 OFFSET $2
	`
	rows, err := r.db.Query(ctx, query, limit, offset)
	if err != nil {
		return nil, 0, fmt.Errorf("failed to query activity events: %w", err)
	}
	defer rows.Close()

	var events []*domain.SystemActivityEvent
	for rows.Next() {
		var (
			e         domain.SystemActivityEvent
			metaBytes []byte
		)
		if err := rows.Scan(
			&e.ID,
			&e.EventType,
			&e.Description,
			&e.TenantID,
			&e.ActorID,
			&e.ActorName,
			&metaBytes,
			&e.CreatedAt,
		); err != nil {
			return nil, 0, fmt.Errorf("failed to scan activity event: %w", err)
		}
		_ = json.Unmarshal(metaBytes, &e.Metadata)
		events = append(events, &e)
	}

	return events, total, nil
}
