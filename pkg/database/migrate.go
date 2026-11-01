// Package database connects services to PostgreSQL and applies their embedded schema migrations.
package database

import (
	"embed"
	"errors"
	"fmt"

	"github.com/golang-migrate/migrate/v4"
	_ "github.com/golang-migrate/migrate/v4/database/postgres"
	"github.com/golang-migrate/migrate/v4/source/iofs"
	"github.com/ratanachh/skool-management/pkg/logger"
	"go.uber.org/zap"
)

// RunMigrations applies all pending database schema migrations using the standard golang-migrate engine
func RunMigrations(dbURL string, fs embed.FS, dir string) error {
	d, err := iofs.New(fs, dir)
	if err != nil {
		return fmt.Errorf("failed to load embedded migration files: %w", err)
	}

	m, err := migrate.NewWithSourceInstance("iofs", d, dbURL)
	if err != nil {
		return fmt.Errorf("failed to initialize golang-migrate instance: %w", err)
	}
	defer func() {
		sourceErr, databaseErr := m.Close()
		if err := errors.Join(sourceErr, databaseErr); err != nil {
			logger.Warn("Failed to close the migration connection", zap.Error(err))
		}
	}()

	if err := m.Up(); err != nil {
		if errors.Is(err, migrate.ErrNoChange) {
			logger.Info("Database schema is up to date (no pending migrations)")
			return nil
		}
		return fmt.Errorf("failed to apply migrations: %w", err)
	}

	logger.Info("Database schema migrations executed successfully", zap.String("dir", dir))
	return nil
}
