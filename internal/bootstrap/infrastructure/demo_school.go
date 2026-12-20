package infrastructure

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"sort"

	academicDomain "github.com/ratanachh/skool-management/internal/academic/domain"
	academicInfra "github.com/ratanachh/skool-management/internal/academic/infrastructure"
	academicService "github.com/ratanachh/skool-management/internal/academic/service"
	bootstrapDomain "github.com/ratanachh/skool-management/internal/bootstrap/domain"
	memberInfra "github.com/ratanachh/skool-management/internal/member/infrastructure"
	memberService "github.com/ratanachh/skool-management/internal/member/service"
	platformDomain "github.com/ratanachh/skool-management/internal/platform/domain"
	platformInfra "github.com/ratanachh/skool-management/internal/platform/infrastructure"
	academicMigrations "github.com/ratanachh/skool-management/migrations/academic"
	memberMigrations "github.com/ratanachh/skool-management/migrations/member"
	"github.com/ratanachh/skool-management/pkg/database"
	"github.com/ratanachh/skool-management/pkg/outbox"
)

// EnsureDemoSchoolData fills the demo school's academic structure and its staff and students. It runs
// here rather than in those services so that a real deployment's services never write demo data on
// startup. Each seed does nothing once the school has data, so running it again is safe.
//
// The seeded student is enrolled in the academic seed's demo class (demoClassCode, its first
// section), looked up by code because the academic seed gives its classes random IDs.
//
// A database whose URL is empty is skipped. It applies migrations itself rather than waiting for the
// service to: migrate serializes concurrent runs with a lock, and only the first one has anything to do.
//
// A database that can't be reached yet is a transient error. Both seeds skip what is already there,
// so running it again resumes.
func (Seeds) EnsureDemoSchoolData(ctx context.Context, academicDBURL string, memberDBURL string, users bootstrapDomain.SeededUsers) error {
	return transientIfUnreachable(ensureDemoSchoolData(ctx, academicDBURL, memberDBURL, users))
}

func ensureDemoSchoolData(ctx context.Context, academicDBURL string, memberDBURL string, users bootstrapDomain.SeededUsers) error {
	var placement memberService.SeedPlacement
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
		if err := svc.SyncInitialAcademicStructures(ctx, DemoTenantID); err != nil {
			return fmt.Errorf("failed to seed academic structures: %w", err)
		}
		if placement, err = demoPlacement(ctx, repo); err != nil {
			return err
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
		if err := svc.SyncInitialStaffAndStudents(ctx, DemoTenantID, users.ForTenant(DemoTenantID), placement); err != nil {
			return fmt.Errorf("failed to seed staff and students: %w", err)
		}
	}
	return nil
}

// classLister is the part of the academic repository demoPlacement reads.
type classLister interface {
	ListClasses(ctx context.Context, schoolID string) ([]*academicDomain.GradeClass, error)
	ListSections(ctx context.Context, schoolID string, classID string) ([]*academicDomain.Section, error)
}

// demoClassCode is the code of the academic seed's class the seeded student is enrolled in.
const demoClassCode = "G10"

// demoPlacement finds the demo school's class demoClassCode and its first section by name. Neither
// existing (an admin removed them) leaves the student unplaced rather than failing the seed.
func demoPlacement(ctx context.Context, repo classLister) (memberService.SeedPlacement, error) {
	classes, err := repo.ListClasses(ctx, DemoTenantID)
	if err != nil {
		return memberService.SeedPlacement{}, fmt.Errorf("list the demo classes: %w", err)
	}
	for _, class := range classes {
		if class.Code != demoClassCode {
			continue
		}
		sections, err := repo.ListSections(ctx, DemoTenantID, class.ID)
		if err != nil {
			return memberService.SeedPlacement{}, fmt.Errorf("list the sections of the demo class: %w", err)
		}
		placement := memberService.SeedPlacement{ClassID: class.ID}
		if len(sections) > 0 {
			sort.Slice(sections, func(i int, j int) bool { return sections[i].Name < sections[j].Name })
			placement.SectionID = sections[0].ID
		}
		return placement, nil
	}
	return memberService.SeedPlacement{}, nil
}

func openMigrated(ctx context.Context, dbURL string, migrations embed.FS) (*database.DB, error) {
	if err := database.RunMigrations(dbURL, migrations, "."); err != nil {
		return nil, fmt.Errorf("failed to apply migrations: %w", err)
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
		return fmt.Errorf("failed to connect to platform database: %w", err)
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
