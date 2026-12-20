package domain

import (
	"context"
	"time"
)

type UserRepository interface {
	FindByID(ctx context.Context, id string) (*UserAccount, error)
	FindByExternalID(ctx context.Context, externalID string) (*UserAccount, error)
	FindByUsername(ctx context.Context, username string) (*UserAccount, error)
	FindByEmail(ctx context.Context, email string) (*UserAccount, error)
	// FindByEmailInTenant looks up a user by email within one school. Emails are not globally
	// unique (a parent can hold accounts at two schools), so tenant-facing flows must use this.
	// When tenantID is empty it falls back to matching subdomain (e.g. the platform's "admin"
	// subdomain, which has no row in the tenant database).
	FindByEmailInTenant(ctx context.Context, tenantID string, subdomain string, email string) (*UserAccount, error)
	Save(ctx context.Context, user *UserAccount) error
	Update(ctx context.Context, user *UserAccount) error
	ListByTenant(ctx context.Context, tenantID string, offset int, limit int) ([]*UserAccount, int64, error)
}

type AuditLogRepository interface {
	Record(ctx context.Context, log *AuditLog) error
	ListByTenant(ctx context.Context, tenantID string, offset int, limit int) ([]*AuditLog, int64, error)
}

// RefreshTokenOwnerRepository remembers which IdP user each refresh token handed out belongs to.
// Tokens are only ever passed in as hashes.
type RefreshTokenOwnerRepository interface {
	// Record notes that the token with tokenHash belongs to externalID. It never changes the owner
	// of a hash already recorded, and drops records issued before prunedBefore.
	Record(ctx context.Context, tokenHash string, externalID string, issuedAt time.Time, prunedBefore time.Time) error
	// FindOwner returns the external ID the token belongs to, or ErrRefreshTokenOwnerUnknown.
	FindOwner(ctx context.Context, tokenHash string) (string, error)
}
