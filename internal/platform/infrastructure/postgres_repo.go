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

// GetSettings reads the global settings: the rows with no tenant.
func (r *PostgresPlatformRepository) GetSettings(ctx context.Context) (*domain.PlatformSettings, error) {
	var updatedAt *time.Time
	err := r.db.QueryRow(ctx, `SELECT MAX(updated_at) FROM platform_settings WHERE tenant_id IS NULL`).Scan(&updatedAt)
	if err != nil {
		return nil, fmt.Errorf("failed to query platform settings: %w", err)
	}
	if updatedAt == nil {
		return nil, domain.ErrSettingsNotFound
	}

	fields, err := r.queryFields(ctx, `
		SELECT section, field_name, field_value, value_type
		FROM platform_settings
		WHERE tenant_id IS NULL`)
	if err != nil {
		return nil, err
	}
	settings, err := domain.SettingsFromFields(fields)
	if err != nil {
		return nil, fmt.Errorf("failed to read platform settings: %w", err)
	}
	settings.ID = GlobalSettingsID
	settings.UpdatedAt = *updatedAt
	return settings, nil
}

// SaveSettings stores the global settings.
func (r *PostgresPlatformRepository) SaveSettings(ctx context.Context, settings *domain.PlatformSettings) error {
	fields, err := settings.ToFields()
	if err != nil {
		return fmt.Errorf("failed to save platform settings: %w", err)
	}
	if err := r.saveFields(ctx, nil, fields); err != nil {
		return fmt.Errorf("failed to save platform settings: %w", err)
	}
	return nil
}

// TenantExists reports whether tenantID is a school.
func (r *PostgresPlatformRepository) TenantExists(ctx context.Context, tenantID string) (bool, error) {
	var exists bool
	if err := r.db.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM tenants WHERE id = $1)`, tenantID).Scan(&exists); err != nil {
		return false, fmt.Errorf("failed to check school %s: %w", tenantID, err)
	}
	return exists, nil
}

// GetTenantOverrides reads a school's own settings.
func (r *PostgresPlatformRepository) GetTenantOverrides(ctx context.Context, tenantID string) (*domain.TenantSettingsOverrides, error) {
	fields, err := r.queryFields(ctx, `
		SELECT section, field_name, field_value, value_type
		FROM platform_settings
		WHERE tenant_id = $1`, tenantID)
	if err != nil {
		return nil, err
	}
	overrides, err := domain.TenantOverridesFromFields(fields)
	if err != nil {
		return nil, fmt.Errorf("failed to read settings overrides for school %s: %w", tenantID, err)
	}
	return overrides, nil
}

// SaveTenantOverrides replaces a school's own settings with overrides.
func (r *PostgresPlatformRepository) SaveTenantOverrides(ctx context.Context, tenantID string, overrides *domain.TenantSettingsOverrides) error {
	fields, err := overrides.ToFields()
	if err != nil {
		return fmt.Errorf("failed to save settings overrides for school %s: %w", tenantID, err)
	}
	if err := r.saveFields(ctx, &tenantID, fields); err != nil {
		return fmt.Errorf("failed to save settings overrides for school %s: %w", tenantID, err)
	}
	return nil
}

func (r *PostgresPlatformRepository) queryFields(ctx context.Context, query string, args ...any) ([]domain.SettingField, error) {
	rows, err := r.db.Query(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("failed to query platform settings: %w", err)
	}
	defer rows.Close()

	var fields []domain.SettingField
	for rows.Next() {
		var field domain.SettingField
		if err := rows.Scan(&field.Section, &field.Name, &field.Value, &field.Type); err != nil {
			return nil, fmt.Errorf("failed to scan platform setting: %w", err)
		}
		fields = append(fields, field)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("failed to read platform settings: %w", err)
	}
	return fields, nil
}

// saveFields makes the stored fields of one owner match fields, in a single statement so it's atomic
// with or without a transaction. tenantID nil is the global settings. A field keeps its updated_at
// unless its value changes.
func (r *PostgresPlatformRepository) saveFields(ctx context.Context, tenantID *string, fields []domain.SettingField) error {
	sections := make([]string, len(fields))
	names := make([]string, len(fields))
	values := make([]string, len(fields))
	types := make([]string, len(fields))
	for i, field := range fields {
		sections[i], names[i], values[i], types[i] = field.Section, field.Name, field.Value, field.Type
	}

	_, err := r.db.Exec(ctx, `
		WITH incoming AS (
			SELECT * FROM unnest($2::text[], $3::text[], $4::text[], $5::text[])
				AS t(section, field_name, field_value, value_type)
		), removed AS (
			DELETE FROM platform_settings stored
			WHERE stored.tenant_id IS NOT DISTINCT FROM $1::varchar
			  AND NOT EXISTS (
				SELECT 1 FROM incoming
				WHERE incoming.section = stored.section AND incoming.field_name = stored.field_name
			  )
		)
		INSERT INTO platform_settings (tenant_id, section, field_name, field_value, value_type)
		SELECT $1::varchar, section, field_name, field_value, value_type FROM incoming
		ON CONFLICT (tenant_id, section, field_name) DO UPDATE SET
			field_value = EXCLUDED.field_value,
			value_type = EXCLUDED.value_type,
			updated_at = NOW()
		WHERE platform_settings.field_value <> EXCLUDED.field_value
		   OR platform_settings.value_type <> EXCLUDED.value_type`,
		tenantID, sections, names, values, types,
	)
	return err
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
