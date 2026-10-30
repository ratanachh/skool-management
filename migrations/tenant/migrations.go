package tenant

import "embed"

// MigrationFiles embeds all versioned *.sql migration files for tenant-service & platform governance
//
//go:embed *.sql
var MigrationFiles embed.FS
