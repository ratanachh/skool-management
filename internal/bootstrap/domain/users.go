// Package domain holds the types bootstrap's service and infrastructure layers share.
package domain

import (
	"context"
	"strings"
)

// UserEnsurer creates a user in the IdP if they don't exist yet. Satisfied by *zitadel.Client.
type UserEnsurer interface {
	EnsureUser(ctx context.Context, username string, email string, firstName string, lastName string, password string, role string, attributes map[string]any) (string, error)
}

// SeededUsers holds the IdP user ID of each demo login, by tenant ID and then by email in lower
// case, so the demo school's member records can be linked to their logins.
type SeededUsers map[string]map[string]string

// Add records the user ID of the login with email in tenantID.
func (u SeededUsers) Add(tenantID string, email string, userID string) {
	if u[tenantID] == nil {
		u[tenantID] = map[string]string{}
	}
	u[tenantID][strings.ToLower(strings.TrimSpace(email))] = userID
}

// ForTenant returns the logins of tenantID only, by email in lower case; nil when there are none.
func (u SeededUsers) ForTenant(tenantID string) map[string]string {
	return u[tenantID]
}
