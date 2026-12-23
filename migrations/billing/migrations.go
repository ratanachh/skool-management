package billing

import "embed"

// MigrationFiles embeds all versioned *.sql migration files for billing-service (ADR-007).
//
//go:embed *.sql
var MigrationFiles embed.FS
