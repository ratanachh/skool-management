package infrastructure

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/ratanachh/skool-management/internal/tenant/domain"
	"github.com/ratanachh/skool-management/pkg/logger"
	"go.uber.org/zap"
)

// Querier is the subset of *pgxpool.Pool's execution methods this repository needs. Both
// *pgxpool.Pool and pgx.Tx satisfy it, which is what lets RunInTx swap in a transaction without
// touching any SQL statement in this file.
type Querier interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

// PostgresTenantRepository implements domain.TenantRepository using PostgreSQL and pgxpool
type PostgresTenantRepository struct {
	db   Querier       // used by every query below
	pool *pgxpool.Pool // retained only to Begin() transactions (see RunInTx)
}

func NewPostgresTenantRepository(ctx context.Context, pool *pgxpool.Pool) (*PostgresTenantRepository, error) {
	return &PostgresTenantRepository{db: pool, pool: pool}, nil
}

// RunInTx begins a transaction, hands fn a repository bound to that transaction (so every
// existing method call inside fn is transactional) plus the raw pgx.Tx, so an outbox.Store can
// append an event row in the SAME transaction as the business write. Commits on success, rolls
// back on any error returned by fn.
func (r *PostgresTenantRepository) RunInTx(ctx context.Context, fn func(ctx context.Context, txRepo domain.TenantRepository, tx pgx.Tx) error) error {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("failed to begin transaction: %w", err)
	}
	txRepo := &PostgresTenantRepository{db: tx, pool: r.pool}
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

func (r *PostgresTenantRepository) Save(ctx context.Context, tenant *domain.SchoolTenant) error {
	quotaBytes, _ := json.Marshal(tenant.Quota)
	brandingBytes, _ := json.Marshal(tenant.Branding)

	query := `
	INSERT INTO tenants (
		id, name, subdomain, custom_domain, registration_no, email, phone, address,
		status, plan_id, quota_json, branding_json, onboarding_step, trial_ends_at, created_at, updated_at
	) VALUES (
		$1, $2, $3, $4, $5, $6, $7, $8,
		$9, $10, $11, $12, $13, $14, $15, $16
	)
	ON CONFLICT (id) DO UPDATE SET
		name = EXCLUDED.name,
		custom_domain = EXCLUDED.custom_domain,
		registration_no = EXCLUDED.registration_no,
		email = EXCLUDED.email,
		phone = EXCLUDED.phone,
		address = EXCLUDED.address,
		status = EXCLUDED.status,
		plan_id = EXCLUDED.plan_id,
		quota_json = EXCLUDED.quota_json,
		branding_json = EXCLUDED.branding_json,
		onboarding_step = EXCLUDED.onboarding_step,
		trial_ends_at = EXCLUDED.trial_ends_at,
		updated_at = NOW();
	`

	_, err := r.db.Exec(ctx, query,
		tenant.ID, tenant.Name, tenant.Subdomain, tenant.CustomDomain, tenant.RegistrationNo, tenant.Email, tenant.Phone, tenant.Address,
		string(tenant.Status), tenant.PlanID, quotaBytes, brandingBytes, int(tenant.OnboardingStep), tenant.TrialEndsAt, tenant.CreatedAt, tenant.UpdatedAt,
	)
	if err != nil {
		return fmt.Errorf("failed to insert tenant in postgres: %w", err)
	}
	return nil
}

const tenantColumns = `id, name, subdomain, custom_domain, registration_no, email, phone, address,
	       status, plan_id, quota_json, branding_json, onboarding_step, trial_ends_at, created_at, updated_at,
	       COALESCE(country, 'US'), COALESCE(currency, 'USD'), COALESCE(timezone, 'UTC'), default_language,
	       require_staff_2fa, parent_self_registration`

func (r *PostgresTenantRepository) FindByID(ctx context.Context, id string) (*domain.SchoolTenant, error) {
	query := `
	SELECT ` + tenantColumns + `
	FROM tenants
	WHERE id = $1;
	`
	return r.scanTenant(r.db.QueryRow(ctx, query, id))
}

func (r *PostgresTenantRepository) FindByIDForUpdate(ctx context.Context, id string) (*domain.SchoolTenant, error) {
	query := `
	SELECT ` + tenantColumns + `
	FROM tenants
	WHERE id = $1
	FOR UPDATE;
	`
	return r.scanTenant(r.db.QueryRow(ctx, query, id))
}

func (r *PostgresTenantRepository) FindBySubdomain(ctx context.Context, subdomain string) (*domain.SchoolTenant, error) {
	subdomain = strings.ToLower(strings.TrimSpace(subdomain))
	query := `
	SELECT ` + tenantColumns + `
	FROM tenants
	WHERE subdomain = $1 or custom_domain = $1;
	`
	return r.scanTenant(r.db.QueryRow(ctx, query, subdomain))
}

func (r *PostgresTenantRepository) List(ctx context.Context, status domain.TenantStatus, offset int, limit int) ([]*domain.SchoolTenant, int64, error) {
	var total int64
	countQuery := "SELECT COUNT(*) FROM tenants WHERE ($1 = '' OR status = $1)"
	if err := r.db.QueryRow(ctx, countQuery, string(status)).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("failed to count tenants: %w", err)
	}

	query := `
	SELECT ` + tenantColumns + `
	FROM tenants
	WHERE ($1 = '' OR status = $1)
	ORDER BY created_at DESC
	LIMIT $2 OFFSET $3;
	`

	rows, err := r.db.Query(ctx, query, string(status), limit, offset)
	if err != nil {
		return nil, 0, fmt.Errorf("failed to list tenants from postgres: %w", err)
	}
	defer rows.Close()

	var list []*domain.SchoolTenant
	for rows.Next() {
		t, err := r.scanTenant(rows)
		if err != nil {
			logger.Warn("Error scanning tenant row", zap.Error(err))
			continue
		}
		list = append(list, t)
	}

	return list, total, nil
}

func (r *PostgresTenantRepository) Update(ctx context.Context, tenant *domain.SchoolTenant) error {
	return r.Save(ctx, tenant)
}

func (r *PostgresTenantRepository) UpdateSettings(ctx context.Context, tenant *domain.SchoolTenant) error {
	brandingBytes, err := json.Marshal(tenant.Branding)
	if err != nil {
		return fmt.Errorf("failed to encode tenant branding: %w", err)
	}

	query := `
	UPDATE tenants SET
		name = $2, email = $3, phone = $4, address = $5, registration_no = $6, branding_json = $7,
		country = $8, currency = $9, timezone = $10, default_language = $11,
		require_staff_2fa = $12, parent_self_registration = $13, updated_at = NOW()
	WHERE id = $1;
	`
	tag, err := r.db.Exec(ctx, query,
		tenant.ID, tenant.Name, tenant.Email, tenant.Phone, tenant.Address, tenant.RegistrationNo, brandingBytes,
		tenant.Regional.Country, tenant.Regional.Currency, tenant.Regional.Timezone, tenant.Regional.DefaultLanguage,
		tenant.Policies.RequireStaff2FA, tenant.Policies.ParentSelfRegistration,
	)
	if err != nil {
		return fmt.Errorf("failed to update tenant settings: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return domain.ErrTenantNotFound
	}
	return nil
}

func (r *PostgresTenantRepository) Delete(ctx context.Context, id string) error {
	query := "DELETE FROM tenants WHERE id = $1"
	if _, err := r.db.Exec(ctx, query, id); err != nil {
		return fmt.Errorf("failed to delete tenant: %w", err)
	}
	return nil
}

func (r *PostgresTenantRepository) ExistsBySubdomain(ctx context.Context, subdomain string) (bool, error) {
	subdomain = strings.ToLower(strings.TrimSpace(subdomain))
	var exists bool
	query := "SELECT EXISTS(SELECT 1 FROM tenants WHERE subdomain = $1)"
	err := r.db.QueryRow(ctx, query, subdomain).Scan(&exists)
	if err != nil {
		return false, fmt.Errorf("failed to check subdomain existence: %w", err)
	}
	return exists, nil
}

type rowScanner interface {
	Scan(dest ...any) error
}

func (r *PostgresTenantRepository) scanTenant(row rowScanner) (*domain.SchoolTenant, error) {
	var (
		t                                domain.SchoolTenant
		customDomain, regNo, phone, addr *string
		statusStr, planID                string
		quotaBytes, brandingBytes        []byte
		onboardingStep                   int
	)

	err := row.Scan(
		&t.ID, &t.Name, &t.Subdomain, &customDomain, &regNo, &t.Email, &phone, &addr,
		&statusStr, &planID, &quotaBytes, &brandingBytes, &onboardingStep, &t.TrialEndsAt, &t.CreatedAt, &t.UpdatedAt,
		&t.Regional.Country, &t.Regional.Currency, &t.Regional.Timezone, &t.Regional.DefaultLanguage,
		&t.Policies.RequireStaff2FA, &t.Policies.ParentSelfRegistration,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, domain.ErrTenantNotFound
		}
		return nil, err
	}

	if customDomain != nil {
		t.CustomDomain = *customDomain
	}
	if regNo != nil {
		t.RegistrationNo = *regNo
	}
	if phone != nil {
		t.Phone = *phone
	}
	if addr != nil {
		t.Address = *addr
	}
	t.Status = domain.TenantStatus(statusStr)
	t.PlanID = planID
	t.OnboardingStep = domain.OnboardingStep(onboardingStep)

	_ = json.Unmarshal(quotaBytes, &t.Quota)
	_ = json.Unmarshal(brandingBytes, &t.Branding)

	return &t, nil
}
