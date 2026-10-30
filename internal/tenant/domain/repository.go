package domain

import "context"

// TenantRepository defines the persistence interface for School Tenants
type TenantRepository interface {
	Save(ctx context.Context, tenant *SchoolTenant) error
	FindByID(ctx context.Context, id string) (*SchoolTenant, error)
	FindBySubdomain(ctx context.Context, subdomain string) (*SchoolTenant, error)
	List(ctx context.Context, status TenantStatus, offset, limit int) ([]*SchoolTenant, int64, error)
	Update(ctx context.Context, tenant *SchoolTenant) error
	Delete(ctx context.Context, id string) error
	ExistsBySubdomain(ctx context.Context, subdomain string) (bool, error)
}
