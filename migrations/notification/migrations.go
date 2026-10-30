package notification

import "embed"

// MigrationFiles embeds all versioned *.sql migration files for notification-service
//
//go:embed *.sql
var MigrationFiles embed.FS
