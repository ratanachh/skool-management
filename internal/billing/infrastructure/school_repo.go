package infrastructure

import (
	"context"
	"fmt"

	"github.com/ratanachh/skool-management/internal/billing/domain"
)

// SaveSchool upserts the school by tenant ID, keeping the row when it already comes from an event
// at least as new (a duplicate or an older, out-of-order event changes nothing).
func (r *PostgresBillingRepository) SaveSchool(ctx context.Context, school domain.School) (bool, error) {
	tag, err := r.db.Exec(ctx, `
		INSERT INTO schools (tenant_id, name, subdomain, source_event_at)
		VALUES ($1, $2, $3, $4)
		ON CONFLICT (tenant_id) DO UPDATE
		SET name = EXCLUDED.name, subdomain = EXCLUDED.subdomain, source_event_at = EXCLUDED.source_event_at
		WHERE schools.source_event_at < EXCLUDED.source_event_at`,
		school.TenantID, school.Name, school.Subdomain, school.AsOf)
	if err != nil {
		return false, fmt.Errorf("failed to save school %s: %w", school.TenantID, err)
	}
	return tag.RowsAffected() == 1, nil
}
