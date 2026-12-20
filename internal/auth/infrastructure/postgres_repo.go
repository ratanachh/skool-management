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
	"github.com/ratanachh/skool-management/internal/auth/domain"
	"github.com/ratanachh/skool-management/pkg/logger"
	"github.com/ratanachh/skool-management/pkg/rbac"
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

// PostgresUserRepository implements domain.UserRepository in PostgreSQL
type PostgresUserRepository struct {
	db   Querier       // used by every query below
	pool *pgxpool.Pool // retained only to Begin() transactions (see RunInTx)
}

func NewPostgresUserRepository(ctx context.Context, pool *pgxpool.Pool) (*PostgresUserRepository, error) {
	return &PostgresUserRepository{db: pool, pool: pool}, nil
}

// RunInTx begins a transaction, hands fn a repository bound to that transaction (so every
// existing method call inside fn is transactional) plus the raw pgx.Tx, so an outbox.Store can
// append an event row in the SAME transaction as the business write. Commits on success, rolls
// back on any error returned by fn.
func (r *PostgresUserRepository) RunInTx(ctx context.Context, fn func(ctx context.Context, txRepo domain.UserRepository, tx pgx.Tx) error) error {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("failed to begin transaction: %w", err)
	}
	txRepo := &PostgresUserRepository{db: tx, pool: r.pool}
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

func (r *PostgresUserRepository) Save(ctx context.Context, user *domain.UserAccount) error {
	permsBytes, _ := json.Marshal(user.CustomPermissions)

	query := `
	INSERT INTO users (
		id, external_id, tenant_id, subdomain, username, email, full_name, role,
		custom_permissions, is_mfa_enabled, is_locked, locked_until, failed_login_attempts,
		last_login_at, created_at, updated_at
	) VALUES (
		$1, $2, $3, $4, $5, $6, $7, $8,
		$9, $10, $11, $12, $13,
		$14, $15, $16
	)
	ON CONFLICT (id) DO UPDATE SET
		external_id = COALESCE(EXCLUDED.external_id, users.external_id),
		tenant_id = EXCLUDED.tenant_id,
		subdomain = EXCLUDED.subdomain,
		email = EXCLUDED.email,
		full_name = EXCLUDED.full_name,
		role = EXCLUDED.role,
		custom_permissions = EXCLUDED.custom_permissions,
		is_mfa_enabled = EXCLUDED.is_mfa_enabled,
		is_locked = EXCLUDED.is_locked,
		locked_until = EXCLUDED.locked_until,
		failed_login_attempts = EXCLUDED.failed_login_attempts,
		last_login_at = EXCLUDED.last_login_at,
		updated_at = NOW();
	`

	_, err := r.db.Exec(ctx, query,
		user.ID, user.ExternalID, user.TenantID, user.Subdomain, user.Username, user.Email, user.FullName, string(user.Role),
		permsBytes, user.IsMFAEnabled, user.IsLocked, user.LockedUntil, user.FailedLoginAttempts,
		user.LastLoginAt, user.CreatedAt, user.UpdatedAt,
	)
	if err != nil {
		return fmt.Errorf("failed to save user in postgres: %w", err)
	}
	return nil
}

func (r *PostgresUserRepository) FindByID(ctx context.Context, id string) (*domain.UserAccount, error) {
	query := `
	SELECT id, external_id, tenant_id, subdomain, username, email, full_name, role,
	       custom_permissions, is_mfa_enabled, is_locked, locked_until, failed_login_attempts,
	       last_login_at, created_at, updated_at
	FROM users
	WHERE id = $1;
	`
	return r.scanUser(r.db.QueryRow(ctx, query, id))
}

func (r *PostgresUserRepository) FindByExternalID(ctx context.Context, externalID string) (*domain.UserAccount, error) {
	query := `
	SELECT id, external_id, tenant_id, subdomain, username, email, full_name, role,
	       custom_permissions, is_mfa_enabled, is_locked, locked_until, failed_login_attempts,
	       last_login_at, created_at, updated_at
	FROM users
	WHERE external_id = $1;
	`
	return r.scanUser(r.db.QueryRow(ctx, query, externalID))
}

func (r *PostgresUserRepository) FindByUsername(ctx context.Context, username string) (*domain.UserAccount, error) {
	username = strings.ToLower(strings.TrimSpace(username))
	query := `
	SELECT id, external_id, tenant_id, subdomain, username, email, full_name, role,
	       custom_permissions, is_mfa_enabled, is_locked, locked_until, failed_login_attempts,
	       last_login_at, created_at, updated_at
	FROM users
	WHERE LOWER(username) = $1;
	`
	return r.scanUser(r.db.QueryRow(ctx, query, username))
}

func (r *PostgresUserRepository) FindByEmail(ctx context.Context, email string) (*domain.UserAccount, error) {
	email = strings.ToLower(strings.TrimSpace(email))
	query := `
	SELECT id, external_id, tenant_id, subdomain, username, email, full_name, role,
	       custom_permissions, is_mfa_enabled, is_locked, locked_until, failed_login_attempts,
	       last_login_at, created_at, updated_at
	FROM users
	WHERE LOWER(email) = $1;
	`
	return r.scanUser(r.db.QueryRow(ctx, query, email))
}

func (r *PostgresUserRepository) FindByEmailInTenant(ctx context.Context, tenantID string, subdomain string, email string) (*domain.UserAccount, error) {
	tenantID = strings.TrimSpace(tenantID)
	subdomain = strings.ToLower(strings.TrimSpace(subdomain))
	if tenantID == "" && subdomain == "" {
		return nil, domain.ErrUserNotFound
	}
	email = strings.ToLower(strings.TrimSpace(email))
	query := `
	SELECT id, external_id, tenant_id, subdomain, username, email, full_name, role,
	       custom_permissions, is_mfa_enabled, is_locked, locked_until, failed_login_attempts,
	       last_login_at, created_at, updated_at
	FROM users
	WHERE LOWER(email) = $1
	  AND (($2 <> '' AND tenant_id = $2) OR ($2 = '' AND LOWER(subdomain) = $3))
	ORDER BY created_at
	LIMIT 1;
	`
	return r.scanUser(r.db.QueryRow(ctx, query, email, tenantID, subdomain))
}

func (r *PostgresUserRepository) Update(ctx context.Context, user *domain.UserAccount) error {
	return r.Save(ctx, user)
}

func (r *PostgresUserRepository) ListByTenant(ctx context.Context, tenantID string, offset int, limit int) ([]*domain.UserAccount, int64, error) {
	var total int64
	countQuery := "SELECT COUNT(*) FROM users WHERE ($1 = '' OR tenant_id = $1)"
	if err := r.db.QueryRow(ctx, countQuery, tenantID).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("failed to count users: %w", err)
	}

	query := `
	SELECT id, external_id, tenant_id, subdomain, username, email, full_name, role,
	       custom_permissions, is_mfa_enabled, is_locked, locked_until, failed_login_attempts,
	       last_login_at, created_at, updated_at
	FROM users
	WHERE ($1 = '' OR tenant_id = $1)
	ORDER BY created_at DESC
	LIMIT $2 OFFSET $3;
	`

	rows, err := r.db.Query(ctx, query, tenantID, limit, offset)
	if err != nil {
		return nil, 0, fmt.Errorf("failed to list users: %w", err)
	}
	defer rows.Close()

	var list []*domain.UserAccount
	for rows.Next() {
		u, err := r.scanUser(rows)
		if err != nil {
			continue
		}
		list = append(list, u)
	}

	return list, total, nil
}

type rowScanner interface {
	Scan(dest ...any) error
}

func (r *PostgresUserRepository) scanUser(row rowScanner) (*domain.UserAccount, error) {
	var (
		u           domain.UserAccount
		externalID  *string
		roleStr     string
		permsBytes  []byte
		lastLoginAt *time.Time
	)

	err := row.Scan(
		&u.ID, &externalID, &u.TenantID, &u.Subdomain, &u.Username, &u.Email, &u.FullName, &roleStr,
		&permsBytes, &u.IsMFAEnabled, &u.IsLocked, &u.LockedUntil, &u.FailedLoginAttempts,
		&lastLoginAt, &u.CreatedAt, &u.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, domain.ErrUserNotFound
		}
		return nil, err
	}

	if externalID != nil {
		u.ExternalID = *externalID
	}
	u.Role = rbac.Role(roleStr)
	if lastLoginAt != nil {
		u.LastLoginAt = *lastLoginAt
	}
	_ = json.Unmarshal(permsBytes, &u.CustomPermissions)

	return &u, nil
}

// PostgresRefreshTokenOwnerRepository implements domain.RefreshTokenOwnerRepository in PostgreSQL.
type PostgresRefreshTokenOwnerRepository struct {
	pool *pgxpool.Pool
}

func NewPostgresRefreshTokenOwnerRepository(pool *pgxpool.Pool) *PostgresRefreshTokenOwnerRepository {
	return &PostgresRefreshTokenOwnerRepository{pool: pool}
}

func (r *PostgresRefreshTokenOwnerRepository) Record(ctx context.Context, tokenHash string, externalID string, issuedAt time.Time, prunedBefore time.Time) error {
	// A token handed out again (no rotation) keeps its record alive; its owner never changes.
	_, err := r.pool.Exec(ctx, `
	INSERT INTO refresh_token_owners (token_hash, external_id, issued_at) VALUES ($1, $2, $3)
	ON CONFLICT (token_hash) DO UPDATE SET issued_at = EXCLUDED.issued_at
	WHERE refresh_token_owners.external_id = EXCLUDED.external_id`, tokenHash, externalID, issuedAt)
	if err != nil {
		return fmt.Errorf("failed to record refresh token owner: %w", err)
	}
	if _, err := r.pool.Exec(ctx, `DELETE FROM refresh_token_owners WHERE issued_at < $1`, prunedBefore); err != nil {
		return fmt.Errorf("failed to prune refresh token owners: %w", err)
	}
	return nil
}

func (r *PostgresRefreshTokenOwnerRepository) FindOwner(ctx context.Context, tokenHash string) (string, error) {
	var externalID string
	err := r.pool.QueryRow(ctx, `SELECT external_id FROM refresh_token_owners WHERE token_hash = $1`, tokenHash).Scan(&externalID)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", domain.ErrRefreshTokenOwnerUnknown
	}
	if err != nil {
		return "", fmt.Errorf("failed to read refresh token owner: %w", err)
	}
	return externalID, nil
}

// PostgresAuditLogRepository implements domain.AuditLogRepository in PostgreSQL
type PostgresAuditLogRepository struct {
	pool *pgxpool.Pool
}

func NewPostgresAuditLogRepository(ctx context.Context, pool *pgxpool.Pool) (*PostgresAuditLogRepository, error) {
	return &PostgresAuditLogRepository{pool: pool}, nil
}

func (r *PostgresAuditLogRepository) Record(ctx context.Context, log *domain.AuditLog) error {
	detailsBytes, _ := json.Marshal(log.Details)
	query := `
	INSERT INTO audit_logs (
		id, tenant_id, user_id, username, action, resource,
		ip_address, user_agent, details_json, timestamp
	) VALUES (
		$1, $2, $3, $4, $5, $6,
		$7, $8, $9, $10
	);
	`
	_, err := r.pool.Exec(ctx, query,
		log.ID, log.TenantID, log.UserID, log.Username, log.Action, log.Resource,
		log.IPAddress, log.UserAgent, detailsBytes, log.Timestamp,
	)
	if err != nil {
		logger.Error("Failed to persist audit log in postgres", zap.Error(err))
		return err
	}
	return nil
}

func (r *PostgresAuditLogRepository) ListByTenant(ctx context.Context, tenantID string, offset int, limit int) ([]*domain.AuditLog, int64, error) {
	var total int64
	countQuery := "SELECT COUNT(*) FROM audit_logs WHERE ($1 = '' OR tenant_id = $1)"
	if err := r.pool.QueryRow(ctx, countQuery, tenantID).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("failed to count audit logs: %w", err)
	}

	query := `
	SELECT id, tenant_id, user_id, username, action, resource,
	       ip_address, user_agent, details_json, timestamp
	FROM audit_logs
	WHERE ($1 = '' OR tenant_id = $1)
	ORDER BY timestamp DESC
	LIMIT $2 OFFSET $3;
	`

	rows, err := r.pool.Query(ctx, query, tenantID, limit, offset)
	if err != nil {
		return nil, 0, fmt.Errorf("failed to list audit logs: %w", err)
	}
	defer rows.Close()

	var list []*domain.AuditLog
	for rows.Next() {
		var (
			l            domain.AuditLog
			ip, ua       *string
			detailsBytes []byte
		)
		err := rows.Scan(
			&l.ID, &l.TenantID, &l.UserID, &l.Username, &l.Action, &l.Resource,
			&ip, &ua, &detailsBytes, &l.Timestamp,
		)
		if err != nil {
			continue
		}
		if ip != nil {
			l.IPAddress = *ip
		}
		if ua != nil {
			l.UserAgent = *ua
		}
		_ = json.Unmarshal(detailsBytes, &l.Details)
		list = append(list, &l)
	}

	return list, total, nil
}
