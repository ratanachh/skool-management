// Package settingsstore reads and writes rows of platform_settings. A row with no tenant is a global
// setting, and a row with one belongs to that school. Different packages own different sections of the
// same school's rows, so every call names the sections it means and never touches the others.
package settingsstore

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/ratanachh/skool-management/pkg/settingsfields"
)

// DB is what this package needs of a *pgxpool.Pool or pgx.Tx.
type DB interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

// LoadGlobal reads global settings in sections.
func LoadGlobal(ctx context.Context, db DB, sections []string) ([]settingsfields.Field, error) {
	rows, err := db.Query(ctx, `
		SELECT section, field_name, field_value, value_type
		FROM platform_settings
		WHERE tenant_id IS NULL AND section = ANY($1::text[])`, sections)
	if err != nil {
		return nil, fmt.Errorf("failed to query global settings: %w", err)
	}
	return scanFields(rows)
}

// Load reads one school's settings in sections.
func Load(ctx context.Context, db DB, tenantID string, sections []string) ([]settingsfields.Field, error) {
	rows, err := db.Query(ctx, `
		SELECT section, field_name, field_value, value_type
		FROM platform_settings
		WHERE tenant_id = $1 AND section = ANY($2::text[])`, tenantID, sections)
	if err != nil {
		return nil, fmt.Errorf("failed to query settings of school %s: %w", tenantID, err)
	}
	return scanFields(rows)
}

// LoadMany reads the settings in sections for several schools in one query, keyed by school.
func LoadMany(ctx context.Context, db DB, tenantIDs []string, sections []string) (map[string][]settingsfields.Field, error) {
	rows, err := db.Query(ctx, `
		SELECT tenant_id, section, field_name, field_value, value_type
		FROM platform_settings
		WHERE tenant_id = ANY($1::varchar[]) AND section = ANY($2::text[])`, tenantIDs, sections)
	if err != nil {
		return nil, fmt.Errorf("failed to query settings of schools: %w", err)
	}
	defer rows.Close()

	byTenant := make(map[string][]settingsfields.Field, len(tenantIDs))
	for rows.Next() {
		var (
			tenantID string
			field    settingsfields.Field
		)
		if err := rows.Scan(&tenantID, &field.Section, &field.Name, &field.Value, &field.Type); err != nil {
			return nil, fmt.Errorf("failed to scan setting: %w", err)
		}
		byTenant[tenantID] = append(byTenant[tenantID], field)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("failed to read settings of schools: %w", err)
	}
	return byTenant, nil
}

func scanFields(rows pgx.Rows) ([]settingsfields.Field, error) {
	defer rows.Close()
	var fields []settingsfields.Field
	for rows.Next() {
		var field settingsfields.Field
		if err := rows.Scan(&field.Section, &field.Name, &field.Value, &field.Type); err != nil {
			return nil, fmt.Errorf("failed to scan setting: %w", err)
		}
		fields = append(fields, field)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("failed to read settings: %w", err)
	}
	return fields, nil
}

// Save makes one owner's stored fields in sections match fields, in a single statement so it's atomic
// with or without a transaction. tenantID nil means the global settings. Rows in other sections are left
// alone, and a field keeps its updated_at unless its value changes.
func Save(ctx context.Context, db DB, tenantID *string, sections []string, fields []settingsfields.Field) error {
	fieldSections := make([]string, len(fields))
	names := make([]string, len(fields))
	values := make([]string, len(fields))
	types := make([]string, len(fields))
	for i, field := range fields {
		fieldSections[i], names[i], values[i], types[i] = field.Section, field.Name, field.Value, field.Type
	}

	_, err := db.Exec(ctx, `
		WITH incoming AS (
			SELECT * FROM unnest($2::text[], $3::text[], $4::text[], $5::text[])
				AS t(section, field_name, field_value, value_type)
		), removed AS (
			DELETE FROM platform_settings stored
			WHERE stored.tenant_id IS NOT DISTINCT FROM $1::varchar
			  AND stored.section = ANY($6::text[])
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
		tenantID, fieldSections, names, values, types, sections,
	)
	if err != nil {
		return fmt.Errorf("failed to save settings: %w", err)
	}
	return nil
}
