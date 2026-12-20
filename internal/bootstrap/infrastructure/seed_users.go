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

// EnsureSeedUsers creates the demo users through users, each with its role, and returns their user
// IDs for linking the demo school's records. The first user that fails stops it with an error:
// users is expected to have retried it already, and those before it are kept, so a rerun resumes.
func (Seeds) EnsureSeedUsers(ctx context.Context, users domain.UserEnsurer) (domain.SeededUsers, error) {
	var records []SeedUserRecord
	if err := json.Unmarshal(SeedUsersJSON, &records); err != nil {
		return nil, fmt.Errorf("failed to decode embedded seed users JSON: %w", err)
	}
	seeded := domain.SeededUsers{}

	for _, u := range records {
		attrs := map[string]any{
			"tenant_id":        u.TenantID,
			"tenant_subdomain": u.Subdomain,
			"role":             u.Role,
		}
		userID, err := users.EnsureUser(ctx, u.Username, u.Email, u.FirstName, u.LastName, u.Password, u.Role, attrs)
		if err != nil {
			return nil, fmt.Errorf("failed to ensure seed user %s: %w", u.Username, err)
		}
		if userID != "" {
			seeded.Add(u.TenantID, u.Email, userID)
		}
		log.Printf("bootstrap-service: ensured seed user %s", u.Username)
	}
	return seeded, nil
}
