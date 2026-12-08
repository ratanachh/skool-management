// Package domain holds the types bootstrap's service and infrastructure layers share.
package domain

import "context"

// UserEnsurer creates a user in the IdP if they don't exist yet. Satisfied by *zitadel.Client.
type UserEnsurer interface {
	EnsureUser(ctx context.Context, username string, email string, firstName string, lastName string, password string, role string, attributes map[string]any) (string, error)
}
