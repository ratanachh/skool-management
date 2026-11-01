package main

import (
	"context"
	"embed"
	"errors"
	"fmt"

	academicInfra "github.com/ratanachh/skool-management/internal/academic/infrastructure"
	academicService "github.com/ratanachh/skool-management/internal/academic/service"
	memberInfra "github.com/ratanachh/skool-management/internal/member/infrastructure"
	memberService "github.com/ratanachh/skool-management/internal/member/service"
	platformDomain "github.com/ratanachh/skool-management/internal/platform/domain"
	platformInfra "github.com/ratanachh/skool-management/internal/platform/infrastructure"
	academicMigrations "github.com/ratanachh/skool-management/migrations/academic"
	memberMigrations "github.com/ratanachh/skool-management/migrations/member"
	"github.com/ratanachh/skool-management/pkg/database"
	"github.com/ratanachh/skool-management/pkg/outbox"
)

// demoTenantID is the demo school in tenants/seeds/tenants.json.
const demoTenantID = "tenant-greenwood-uuid-001"

// demoDataEnabled reports whether SEED_DEMO_DATA opts in to the demo schools and users. Their passwords
// are in this repository, so anything but an explicit "true" means no.
func demoDataEnabled(value string) bool {
	return value == "true"
}

// ensureDemoSchoolData fills the demo school's academic structure and its staff and students. It runs
// here rather than in those services so that a real deployment's services never write demo data on
// startup. Each seed does nothing once the school has data, so running it again is safe.
//
// A database whose URL is empty is skipped. It applies migrations itself rather than waiting for the
// service to: migrate serializes concurrent runs with a lock, and only the first one has anything to do.
func ensureDemoSchoolData(ctx context.Context, academicDBURL string, memberDBURL string) error {
	if academicDBURL != "" {
		db, err := openMigrated(ctx, academicDBURL, academicMigrations.MigrationFiles)
		if err != nil {
			return fmt.Errorf("academic database: %w", err)
		}
		defer db.Close()
		repo, err := academicInfra.NewPostgresAcademicRepository(db.Pool)
		if err != nil {
			return fmt.Errorf("academic repository: %w", err)
		}
		svc := academicService.NewAcademicService(repo, repo, outbox.NewStore())
		if err := svc.SyncInitialAcademicStructures(ctx, demoTenantID); err != nil {
			return fmt.Errorf("failed to seed academic structures: %w", err)
		}
	}
	if memberDBURL != "" {
		db, err := openMigrated(ctx, memberDBURL, memberMigrations.MigrationFiles)
		if err != nil {
			return fmt.Errorf("member database: %w", err)
		}
		defer db.Close()
		repo, err := memberInfra.NewPostgresMemberRepository(db.Pool)
		if err != nil {
			return fmt.Errorf("member repository: %w", err)
		}
		svc := memberService.NewMemberService(repo, repo, outbox.NewStore())
		if err := svc.SyncInitialStaffAndStudents(ctx, demoTenantID); err != nil {
			return fmt.Errorf("failed to seed staff and students: %w", err)
		}
	}
	return nil
}

func openMigrated(ctx context.Context, dbURL string, migrations embed.FS) (*database.DB, error) {
	if err := database.RunMigrations(dbURL, migrations, "."); err != nil {
		return nil, err
	}
	return database.ConnectPostgres(ctx, dbURL, database.PoolConfig{MaxConns: 2})
}

// ensureDemoSMTP points outgoing email at the local mail catcher, so local development gets mail without
// configuring anything. Only while SMTP is off with no password saved, so it can't replace real settings.
// The host is Mailpit's name on the compose network; services run outside Docker need localhost instead,
// which can be set on the settings page.
func ensureDemoSMTP(ctx context.Context, dbURL string) error {
	db, err := database.ConnectPostgres(ctx, dbURL, database.PoolConfig{MaxConns: 2})
	if err != nil {
		return err
	}
	defer db.Close()
	repo, err := platformInfra.NewPostgresPlatformRepository(ctx, db.Pool)
	if err != nil {
		return fmt.Errorf("failed to set up platform settings repository: %w", err)
	}
	settings, err := repo.GetSettings(ctx)
	if errors.Is(err, platformDomain.ErrSettingsNotFound) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("failed to read SMTP settings: %w", err)
	}
	if settings.SMTP.IsEnabled || settings.SMTP.Password != "" {
		return nil
	}
	settings.SMTP = platformDomain.SMTPConfig{
		Provider: "CUSTOM_SMTP", Host: "mailpit", Port: 1025,
		FromEmail: "no-reply@skoolsaas.com", FromName: "Skool", Encryption: platformDomain.SMTPEncryptionNone, IsEnabled: true,
	}
	if err := repo.SaveSettings(ctx, settings); err != nil {
		return fmt.Errorf("failed to save demo SMTP settings: %w", err)
	}
	return nil
}
