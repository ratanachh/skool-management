package infrastructure

import (
	"context"
	"encoding/json"
	"fmt"
	"log"

	"github.com/ratanachh/skool-management/internal/bootstrap/domain"
)

// Seeds writes the seed data: demo users in the IdP, and demo schools and default settings in the
// service databases.
type Seeds struct{}

// EnsureSeedUsers creates the demo users through users, each with its role. A user that fails is
// logged and skipped.
func (Seeds) EnsureSeedUsers(ctx context.Context, users domain.UserEnsurer) error {
	var records []SeedUserRecord
	if err := json.Unmarshal(SeedUsersJSON, &records); err != nil {
		return fmt.Errorf("failed to decode embedded seed users JSON: %w", err)
	}

	for _, u := range records {
		attrs := map[string]any{
			"tenant_id":        u.TenantID,
			"tenant_subdomain": u.Subdomain,
			"role":             u.Role,
		}
		if _, err := users.EnsureUser(ctx, u.Username, u.Email, u.FirstName, u.LastName, u.Password, u.Role, attrs); err != nil {
			log.Printf("bootstrap-service: warning: failed to ensure seed user %s: %v", u.Username, err)
			continue
		}
		log.Printf("bootstrap-service: ensured seed user %s", u.Username)
	}
	return nil
}
