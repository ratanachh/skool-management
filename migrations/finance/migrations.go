package finance

import "embed"

// MigrationFiles embeds all versioned *.sql migration files for finance-service
//
//go:embed *.sql
var MigrationFiles embed.FS
