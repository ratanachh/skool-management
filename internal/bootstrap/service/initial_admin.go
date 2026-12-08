package service

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/ratanachh/skool-management/internal/bootstrap/domain"
	"github.com/ratanachh/skool-management/pkg/rbac"
)

// platformSubdomain is the subdomain platform-level users are recorded under, as they belong to no school.
const platformSubdomain = "admin"

// InitialAdmin describes the first super admin a real deployment needs, since the demo users aren't
// created there. Everything else, schools and their admins included, can be created by this user.
type InitialAdmin struct {
	Username  string
	Email     string
	Password  string
	FirstName string
	LastName  string
}

// InitialAdminFromEnv reads the INITIAL_ADMIN_* settings through getenv. It returns nil when none of the
// required ones is set, and an error when only some are, so a typo can't silently create no admin.
func InitialAdminFromEnv(getenv func(key string) string) (*InitialAdmin, error) {
	admin := &InitialAdmin{
		Username:  strings.TrimSpace(getenv("INITIAL_ADMIN_USERNAME")),
		Email:     strings.TrimSpace(getenv("INITIAL_ADMIN_EMAIL")),
		Password:  getenv("INITIAL_ADMIN_PASSWORD"),
		FirstName: strings.TrimSpace(getenv("INITIAL_ADMIN_FIRST_NAME")),
		LastName:  strings.TrimSpace(getenv("INITIAL_ADMIN_LAST_NAME")),
	}
	if admin.Username == "" && admin.Email == "" && admin.Password == "" {
		return nil, nil
	}
	if admin.Username == "" || admin.Email == "" || admin.Password == "" {
		return nil, errors.New("INITIAL_ADMIN_USERNAME, INITIAL_ADMIN_EMAIL and INITIAL_ADMIN_PASSWORD must be set together")
	}
	if admin.FirstName == "" {
		admin.FirstName = "Platform"
	}
	if admin.LastName == "" {
		admin.LastName = "Admin"
	}
	return admin, nil
}

// EnsureInitialAdmin creates the first super admin. It's safe to run on every start: a user who already
// exists keeps their password, so changing it after signing in isn't undone by the next run.
func EnsureInitialAdmin(ctx context.Context, users domain.UserEnsurer, admin InitialAdmin) error {
	attributes := map[string]any{"tenant_id": rbac.PlatformTenantID, "tenant_subdomain": platformSubdomain, "role": string(rbac.RoleSuperAdmin)}
	if _, err := users.EnsureUser(ctx, admin.Username, admin.Email, admin.FirstName, admin.LastName, admin.Password, string(rbac.RoleSuperAdmin), attributes); err != nil {
		return fmt.Errorf("failed to ensure initial admin %s: %w", admin.Username, err)
	}
	return nil
}
