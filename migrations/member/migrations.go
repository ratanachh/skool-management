package member

import "embed"

// MigrationFiles embeds all versioned *.sql migration files for member-service
//
//go:embed *.sql
var MigrationFiles embed.FS
