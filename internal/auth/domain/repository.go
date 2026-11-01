package domain

import "context"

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
