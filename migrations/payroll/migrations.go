package payroll

import "embed"

// MigrationFiles embeds all versioned *.sql migration files for payroll-service
//
//go:embed *.sql
var MigrationFiles embed.FS
