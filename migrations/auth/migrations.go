package auth

import "embed"

// MigrationFiles embeds all versioned *.sql migration files for auth-service
//
//go:embed *.sql
var MigrationFiles embed.FS
