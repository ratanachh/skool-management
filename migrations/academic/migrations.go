package academic

import "embed"

// MigrationFiles embeds all versioned *.sql migration files for academic-service
//
//go:embed *.sql
var MigrationFiles embed.FS
