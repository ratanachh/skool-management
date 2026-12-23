package infrastructure

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/ratanachh/skool-management/internal/tenant/domain"
	"github.com/ratanachh/skool-management/pkg/logger"
	"github.com/ratanachh/skool-management/pkg/settingsstore"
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

// Save stores a new school and its configuration. It's two statements, so call it in a transaction.
func (r *PostgresTenantRepository) Save(ctx context.Context, tenant *domain.SchoolTenant) error {
	if err := r.saveRow(ctx, tenant); err != nil {
		return err
	}
	return r.saveConfig(ctx, tenant)
}

// saveRow stores the school's own row, with none of its configuration.
func (r *PostgresTenantRepository) saveRow(ctx context.Context, tenant *domain.SchoolTenant) error {
	quotaBytes, err := json.Marshal(tenant.Quota)
	if err != nil {
		return fmt.Errorf("failed to encode tenant quota: %w", err)
	}

	query := `
	INSERT INTO tenants (
		id, name, subdomain, custom_domain, registration_no, email, address,
		status, plan_id, quota_json, onboarding_step, trial_ends_at, created_at, updated_at
	) VALUES (
		$1, $2, $3, $4, $5, $6, $7,
		$8, $9, $10, $11, $12, $13, $14
	)
	ON CONFLICT (id) DO UPDATE SET
		name = EXCLUDED.name,
		custom_domain = EXCLUDED.custom_domain,
		registration_no = EXCLUDED.registration_no,
		email = EXCLUDED.email,
		address = EXCLUDED.address,
		status = EXCLUDED.status,
		plan_id = EXCLUDED.plan_id,
		quota_json = EXCLUDED.quota_json,
		onboarding_step = EXCLUDED.onboarding_step,
		trial_ends_at = EXCLUDED.trial_ends_at,
		updated_at = NOW();
	`

	_, err = r.db.Exec(ctx, query,
		tenant.ID, tenant.Name, tenant.Subdomain, storedCustomDomain(tenant.CustomDomain), tenant.RegistrationNo, tenant.Email, tenant.Address,
		string(tenant.Status), tenant.PlanID, quotaBytes, int(tenant.OnboardingStep), tenant.TrialEndsAt, tenant.CreatedAt, tenant.UpdatedAt,
	)
	if err != nil {
		if isConstraintViolation(err, subdomainUniqueKey) {
			return fmt.Errorf("failed to insert tenant in postgres: %w", domain.ErrSubdomainAlreadyTaken)
		}
		if isConstraintViolation(err, customDomainUniqueIndex) {
			return fmt.Errorf("failed to insert tenant in postgres: %w", domain.ErrCustomDomainTaken)
		}
		if isConstraintViolation(err, customDomainCheck) {
			return fmt.Errorf("failed to insert tenant in postgres: %w", domain.ErrInvalidCustomDomain)
		}
		return fmt.Errorf("failed to insert tenant in postgres: %w", err)
	}
	return nil
}

// subdomainUniqueKey keeps a subdomain to one school (migration 000001), customDomainUniqueIndex
// keeps a custom domain to one school, and customDomainCheck keeps it a full host name (migration
// 000013). A registration that loses a race past checkNamesFree hits one of the unique ones.
const (
	subdomainUniqueKey      = "tenants_subdomain_key"
	customDomainUniqueIndex = "idx_tenants_custom_domain_unique"
	customDomainCheck       = "tenants_custom_domain_is_host_name"
)

// storedCustomDomain is how a custom domain is kept: trimmed and lower case, and NULL when there is
// none, so schools without one never collide in the unique index.
func storedCustomDomain(customDomain string) *string {
	name := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(customDomain)), ".")
	if name == "" {
		return nil
	}
	return &name
}

// isConstraintViolation reports whether err is a unique or check violation of the named constraint.
func isConstraintViolation(err error, constraint string) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.ConstraintName == constraint
}

// saveConfig stores the school's support phone, branding, regional defaults and policies. Other sections of its
// settings, such as its mail server, belong to the platform package and are left alone.
func (r *PostgresTenantRepository) saveConfig(ctx context.Context, tenant *domain.SchoolTenant) error {
	fields, err := tenant.ConfigFields()
	if err != nil {
		return fmt.Errorf("failed to encode configuration of tenant %s: %w", tenant.ID, err)
	}
	if err := settingsstore.Save(ctx, r.db, &tenant.ID, domain.ConfigSections(), fields); err != nil {
		return fmt.Errorf("failed to save configuration of tenant %s: %w", tenant.ID, err)
	}
	return nil
}

// withConfig completes a school read from its row. A failed read is passed through.
func (r *PostgresTenantRepository) withConfig(ctx context.Context, tenant *domain.SchoolTenant, err error) (*domain.SchoolTenant, error) {
	if err != nil {
		return nil, err
	}
	fields, err := settingsstore.Load(ctx, r.db, tenant.ID, domain.ConfigSections())
	if err != nil {
		return nil, err
	}
	if err := tenant.ApplyConfigFields(fields); err != nil {
		return nil, fmt.Errorf("failed to read configuration of tenant %s: %w", tenant.ID, err)
	}
	return tenant, nil
}

const tenantColumns = `id, name, subdomain, custom_domain, registration_no, email, address,
	       status, plan_id, quota_json, onboarding_step, trial_ends_at, created_at, updated_at`

func (r *PostgresTenantRepository) FindByID(ctx context.Context, id string) (*domain.SchoolTenant, error) {
	query := `
	SELECT ` + tenantColumns + `
	FROM tenants
	WHERE id = $1;
	`
	tenant, err := r.scanTenant(r.db.QueryRow(ctx, query, id))
	return r.withConfig(ctx, tenant, err)
}

func (r *PostgresTenantRepository) FindByIDForUpdate(ctx context.Context, id string) (*domain.SchoolTenant, error) {
	query := `
	SELECT ` + tenantColumns + `
	FROM tenants
	WHERE id = $1
	FOR UPDATE;
	`
	tenant, err := r.scanTenant(r.db.QueryRow(ctx, query, id))
	return r.withConfig(ctx, tenant, err)
}

// FindBySubdomain finds the school a host name belongs to. A school's subdomain always wins, and a
// custom domain is matched only when no school has that subdomain. Both comparisons are exact after
// trimming and lower-casing; a blank name matches no school.
func (r *PostgresTenantRepository) FindBySubdomain(ctx context.Context, subdomain string) (*domain.SchoolTenant, error) {
	name := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(subdomain)), ".")
	if name == "" {
		return nil, domain.ErrTenantNotFound
	}
	query := `
	SELECT ` + tenantColumns + `
	FROM tenants
	WHERE subdomain = $1 OR lower(custom_domain) = $1
	ORDER BY (subdomain = $1) DESC, created_at, id
	LIMIT 1;
	`
	tenant, err := r.scanTenant(r.db.QueryRow(ctx, query, name))
	return r.withConfig(ctx, tenant, err)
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
	if err := rows.Err(); err != nil {
		return nil, 0, fmt.Errorf("failed to read tenants from postgres: %w", err)
	}
	// Closed first: inside a transaction, the connection can't run another query with these rows open.
	rows.Close()

	if err := r.applyConfigToAll(ctx, list); err != nil {
		return nil, 0, err
	}
	return list, total, nil
}

// applyConfigToAll loads the configuration of a page of schools in one query.
func (r *PostgresTenantRepository) applyConfigToAll(ctx context.Context, tenants []*domain.SchoolTenant) error {
	ids := make([]string, len(tenants))
	for i, tenant := range tenants {
		ids[i] = tenant.ID
	}
	byTenant, err := settingsstore.LoadMany(ctx, r.db, ids, domain.ConfigSections())
	if err != nil {
		return err
	}
	for _, tenant := range tenants {
		if err := tenant.ApplyConfigFields(byTenant[tenant.ID]); err != nil {
			return fmt.Errorf("failed to read configuration of tenant %s: %w", tenant.ID, err)
		}
	}
	return nil
}

// Update stores a change to the school itself, such as its status. Its configuration isn't written, so
// a copy read earlier can't undo a settings change saved in between.
func (r *PostgresTenantRepository) Update(ctx context.Context, tenant *domain.SchoolTenant) error {
	return r.saveRow(ctx, tenant)
}

// UpdateStatus stores a school's new status and nothing else.
func (r *PostgresTenantRepository) UpdateStatus(ctx context.Context, id string, status domain.TenantStatus) error {
	query := `
	UPDATE tenants SET status = $2, updated_at = NOW()
	WHERE id = $1;
	`
	tag, err := r.db.Exec(ctx, query, id, string(status))
	if err != nil {
		return fmt.Errorf("failed to update tenant status: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return domain.ErrTenantNotFound
	}
	return nil
}

// MarkBillingStatusAt stores at as the school's billing_status_at when no billing event at least as
// new set its status (see domain.TenantRepository).
func (r *PostgresTenantRepository) MarkBillingStatusAt(ctx context.Context, id string, at time.Time) (bool, error) {
	var exists, marked bool
	err := r.db.QueryRow(ctx, `
	WITH marked AS (
		UPDATE tenants SET billing_status_at = $2
		WHERE id = $1 AND (billing_status_at IS NULL OR billing_status_at < $2)
		RETURNING id
	)
	SELECT EXISTS (SELECT 1 FROM tenants WHERE id = $1), EXISTS (SELECT 1 FROM marked);
	`, id, at).Scan(&exists, &marked)
	if err != nil {
		return false, fmt.Errorf("failed to record billing status time: %w", err)
	}
	if !exists {
		return false, domain.ErrTenantNotFound
	}
	return marked, nil
}

// UpdateSettings stores what a school edits about itself: its profile and its configuration. It's two
// statements, so call it in a transaction.
func (r *PostgresTenantRepository) UpdateSettings(ctx context.Context, tenant *domain.SchoolTenant) error {
	query := `
	UPDATE tenants SET
		name = $2, email = $3, address = $4, registration_no = $5, updated_at = NOW()
	WHERE id = $1;
	`
	tag, err := r.db.Exec(ctx, query, tenant.ID, tenant.Name, tenant.Email, tenant.Address, tenant.RegistrationNo)
	if err != nil {
		return fmt.Errorf("failed to update tenant settings: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return domain.ErrTenantNotFound
	}
	return r.saveConfig(ctx, tenant)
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

func (r *PostgresTenantRepository) ExistsByCustomDomain(ctx context.Context, customDomain string) (bool, error) {
	name := storedCustomDomain(customDomain)
	if name == nil {
		return false, nil
	}
	var exists bool
	query := "SELECT EXISTS(SELECT 1 FROM tenants WHERE lower(custom_domain) = $1)"
	if err := r.db.QueryRow(ctx, query, *name).Scan(&exists); err != nil {
		return false, fmt.Errorf("failed to check custom domain existence: %w", err)
	}
	return exists, nil
}

type rowScanner interface {
	Scan(dest ...any) error
}

func (r *PostgresTenantRepository) scanTenant(row rowScanner) (*domain.SchoolTenant, error) {
	var (
		t                         domain.SchoolTenant
		customDomain, regNo, addr *string
		statusStr, planID         string
		quotaBytes                []byte
		onboardingStep            int
	)

	err := row.Scan(
		&t.ID, &t.Name, &t.Subdomain, &customDomain, &regNo, &t.Email, &addr,
		&statusStr, &planID, &quotaBytes, &onboardingStep, &t.TrialEndsAt, &t.CreatedAt, &t.UpdatedAt,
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
	if addr != nil {
		t.Address = *addr
	}
	t.Status = domain.TenantStatus(statusStr)
	t.PlanID = planID
	t.OnboardingStep = domain.OnboardingStep(onboardingStep)

	if err := json.Unmarshal(quotaBytes, &t.Quota); err != nil {
		return nil, fmt.Errorf("failed to read quota of tenant %s: %w", t.ID, err)
	}

	return &t, nil
}
