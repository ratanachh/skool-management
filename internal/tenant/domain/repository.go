package domain

import (
	"context"
	"time"
)

// TenantRepository defines the persistence interface for School Tenants
type TenantRepository interface {
	Save(ctx context.Context, tenant *SchoolTenant) error
	FindByID(ctx context.Context, id string) (*SchoolTenant, error)
	FindBySubdomain(ctx context.Context, subdomain string) (*SchoolTenant, error)
	List(ctx context.Context, status TenantStatus, offset int, limit int) ([]*SchoolTenant, int64, error)
	// FindByIDForUpdate reads a tenant and locks its row until the surrounding transaction ends.
	FindByIDForUpdate(ctx context.Context, id string) (*SchoolTenant, error)
	Update(ctx context.Context, tenant *SchoolTenant) error
	// UpdateStatus writes only the school's status, so it can't undo a concurrent change to anything
	// else. It answers ErrTenantNotFound when no school has that id.
	UpdateStatus(ctx context.Context, id string, status TenantStatus) error
	// MarkBillingStatusAt records that a billing event dated at, or a platform status change made at,
	// set the school's status, unless one at least as new already did. It reports whether it recorded; ErrTenantNotFound when no
	// school has that id. Call it in the transaction that holds the row (FindByIDForUpdate).
	MarkBillingStatusAt(ctx context.Context, id string, at time.Time) (bool, error)
	// UpdateSettings writes only the fields a school manages itself, so it can't overwrite a
	// concurrent platform change to status, plan or quota.
	UpdateSettings(ctx context.Context, tenant *SchoolTenant) error
	Delete(ctx context.Context, id string) error
	ExistsBySubdomain(ctx context.Context, subdomain string) (bool, error)
	// ExistsByCustomDomain reports whether any school uses this custom domain, in any letter case.
	ExistsByCustomDomain(ctx context.Context, customDomain string) (bool, error)
}
