package assessment

import "embed"

// MigrationFiles embeds all versioned *.sql migration files for assessment-service
//
//go:embed *.sql
var MigrationFiles embed.FS
