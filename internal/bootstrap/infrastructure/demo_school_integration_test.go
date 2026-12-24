package infrastructure_test

import (
	"context"
	"fmt"
	"net/url"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/ratanachh/skool-management/internal/bootstrap/domain"
	"github.com/ratanachh/skool-management/internal/bootstrap/infrastructure"
	platformDomain "github.com/ratanachh/skool-management/internal/platform/domain"
	platformInfra "github.com/ratanachh/skool-management/internal/platform/infrastructure"
	tenantMigrations "github.com/ratanachh/skool-management/migrations/tenant"
	"github.com/ratanachh/skool-management/pkg/testutil"
	"github.com/testcontainers/testcontainers-go"
	tcpostgres "github.com/testcontainers/testcontainers-go/modules/postgres"
)

func TestEnsureDemoSchoolData(t *testing.T) {
	if testing.Short() {
		t.Skip("needs Docker")
	}
	ctx := context.Background()
	pg, err := tcpostgres.Run(ctx, "postgres:16-alpine",
		tcpostgres.WithDatabase("admin"), tcpostgres.WithUsername("u"), tcpostgres.WithPassword("p"),
		testcontainers.WithWaitStrategy(testutil.PostgresReady()),
	)
	if err != nil {
		testutil.DockerUnavailable(t, testutil.PostgresStartError(err))
	}
	t.Cleanup(func() { _ = pg.Terminate(context.Background()) })
	base, err := pg.ConnectionString(ctx, "sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}
	admin, err := pgxpool.New(ctx, base)
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close()
	newDB := func(name string) string {
		if _, err := admin.Exec(ctx, fmt.Sprintf("CREATE DATABASE %q", name)); err != nil {
			t.Fatal(err)
		}
		parsed, err := url.Parse(base)
		if err != nil {
			t.Fatal(err)
		}
		parsed.Path = "/" + name
		return parsed.String()
	}
	count := func(dbURL string, table string) int {
		t.Helper()
		pool, err := pgxpool.New(ctx, dbURL)
		if err != nil {
			t.Fatal(err)
		}
		defer pool.Close()
		var n int
		if err := pool.QueryRow(ctx, fmt.Sprintf("SELECT count(*) FROM %s WHERE school_id = $1", table), infrastructure.DemoTenantID).Scan(&n); err != nil {
			t.Fatalf("count %s: %v", table, err)
		}
		return n
	}
	academicURL, memberURL := newDB("academic"), newDB("member")
	// The demo logins: sarah's email in another case, and a login of another school with the email
	// of a demo school staff member, which must not be linked.
	users := domain.SeededUsers{}
	users.Add(infrastructure.DemoTenantID, "Sarah.Jenkins@Greenwood.EDU", "user-sarah")
	users.Add("tenant-oakridge-uuid-002", "marcus.vance@greenwood.edu", "user-marcus-elsewhere")
	users.Add(infrastructure.DemoTenantID, "alex.morgan@student.greenwood.edu", "user-alex")
	users.Add(infrastructure.DemoTenantID, "mary.morgan@gmail.com", "user-mary")
	queryString := func(dbURL string, query string) string {
		t.Helper()
		pool, err := pgxpool.New(ctx, dbURL)
		if err != nil {
			t.Fatal(err)
		}
		defer pool.Close()
		var value string
		if err := pool.QueryRow(ctx, query, infrastructure.DemoTenantID).Scan(&value); err != nil {
			t.Fatalf("%s: %v", query, err)
		}
		return value
	}
	staffUsers := func() string {
		t.Helper()
		pool, err := pgxpool.New(ctx, memberURL)
		if err != nil {
			t.Fatal(err)
		}
		defer pool.Close()
		var links string
		if err := pool.QueryRow(ctx, `SELECT string_agg(id || '=' || COALESCE(user_id, '') || '@' || updated_at::text, ',' ORDER BY id)
			FROM staff_members WHERE school_id = $1`, infrastructure.DemoTenantID).Scan(&links); err != nil {
			t.Fatal(err)
		}
		return links
	}

	t.Run("empty URLs are skipped", func(t *testing.T) {
		if err := (infrastructure.Seeds{}).EnsureDemoSchoolData(ctx, "", "", nil); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("seeds empty databases, migrating them first", func(t *testing.T) {
		if err := (infrastructure.Seeds{}).EnsureDemoSchoolData(ctx, academicURL, memberURL, users); err != nil {
			t.Fatal(err)
		}
		if count(academicURL, "classes") == 0 {
			t.Error("no demo classes")
		}
		if count(memberURL, "staff_members") == 0 || count(memberURL, "students") == 0 {
			t.Error("no demo staff or students")
		}
		links := staffUsers()
		if !strings.Contains(links, "staff-sarah=user-sarah@") {
			t.Errorf("staff = %s, want staff-sarah linked to her login", links)
		}
		if !strings.Contains(links, "staff-marcus=@") {
			t.Errorf("staff = %s, want staff-marcus unlinked: the login with his email is another school's", links)
		}
		// The seeded student is in the academic seed's Grade 10, Section A, and resolves from the
		// student login; the seeded guardian resolves from the parent login and is linked to them.
		place := queryString(academicURL, `SELECT c.id || '/' || s.id FROM classes c JOIN sections s ON s.class_id = c.id
			WHERE c.school_id = $1 AND c.code = 'G10' AND s.name = 'Section A'`)
		student := queryString(memberURL, `SELECT class_id || '/' || section_id || ' ' || user_id FROM students
			WHERE school_id = $1 AND id = 'std-alex'`)
		if student != place+" user-alex" {
			t.Errorf("seeded student = %q, want %q", student, place+" user-alex")
		}
		family := queryString(memberURL, `SELECT string_agg(COALESCE(g.user_id, '-') || '>' || sg.student_id, ',' ORDER BY g.id)
			FROM guardians g JOIN student_guardians sg ON sg.guardian_id = g.id WHERE g.school_id = $1`)
		if family != "->std-alex,user-mary>std-alex" {
			t.Errorf("seeded guardians = %q, want the father without a login and Mary with hers, both of std-alex", family)
		}
	})
	t.Run("running it again changes nothing", func(t *testing.T) {
		classes, staff, students := count(academicURL, "classes"), count(memberURL, "staff_members"), count(memberURL, "students")
		if err := (infrastructure.Seeds{}).EnsureDemoSchoolData(ctx, academicURL, memberURL, users); err != nil {
			t.Fatal(err)
		}
		links := staffUsers()
		if err := (infrastructure.Seeds{}).EnsureDemoSchoolData(ctx, academicURL, memberURL, users); err != nil {
			t.Fatal(err)
		}
		if count(academicURL, "classes") != classes || count(memberURL, "staff_members") != staff || count(memberURL, "students") != students {
			t.Error("a second run changed the demo data")
		}
		if after := staffUsers(); after != links {
			t.Errorf("a second run changed the staff links:\n%s\nwant\n%s", after, links)
		}
	})
	t.Run("a linked staff member keeps their login", func(t *testing.T) {
		other := domain.SeededUsers{}
		other.Add(infrastructure.DemoTenantID, "sarah.jenkins@greenwood.edu", "user-impostor")
		if err := (infrastructure.Seeds{}).EnsureDemoSchoolData(ctx, academicURL, memberURL, other); err != nil {
			t.Fatal(err)
		}
		if links := staffUsers(); !strings.Contains(links, "staff-sarah=user-sarah@") {
			t.Errorf("staff = %s, want staff-sarah still linked to user-sarah", links)
		}
	})
	t.Run("an unlinked seeded staff member is linked on a later run", func(t *testing.T) {
		pool, err := pgxpool.New(ctx, memberURL)
		if err != nil {
			t.Fatal(err)
		}
		defer pool.Close()
		if _, err := pool.Exec(ctx, `UPDATE staff_members SET user_id = NULL WHERE id = 'staff-sarah'`); err != nil {
			t.Fatal(err)
		}
		if err := (infrastructure.Seeds{}).EnsureDemoSchoolData(ctx, academicURL, memberURL, users); err != nil {
			t.Fatal(err)
		}
		if links := staffUsers(); !strings.Contains(links, "staff-sarah=user-sarah@") {
			t.Errorf("staff = %s, want staff-sarah linked again", links)
		}
	})
	t.Run("an unreachable database is reported", func(t *testing.T) {
		if err := (infrastructure.Seeds{}).EnsureDemoSchoolData(ctx, "postgres://u:p@127.0.0.1:1/x?sslmode=disable", "", nil); err == nil {
			t.Error("expected an error")
		}
	})
}

func TestEnsureDemoSMTP(t *testing.T) {
	if testing.Short() {
		t.Skip("needs Docker")
	}
	ctx := context.Background()
	pool, cleanup := testutil.SetupTestPostgres(t, tenantMigrations.MigrationFiles)
	defer cleanup()
	url := pool.Config().ConnString()

	repo, err := platformInfra.NewPostgresPlatformRepository(ctx, pool)
	if err != nil {
		t.Fatal(err)
	}
	save := func(t *testing.T, smtp platformDomain.SMTPConfig) {
		t.Helper()
		if err := repo.SaveSettings(ctx, &platformDomain.PlatformSettings{SMTP: smtp}); err != nil {
			t.Fatal(err)
		}
	}
	host := func(t *testing.T) string {
		t.Helper()
		var value string
		if err := pool.QueryRow(ctx, `SELECT field_value FROM platform_settings WHERE tenant_id IS NULL AND section = 'smtp' AND field_name = 'host'`).Scan(&value); err != nil {
			t.Fatal(err)
		}
		return value
	}

	tests := []struct {
		name string
		smtp platformDomain.SMTPConfig
		want string
	}{
		{name: "disabled seed settings are replaced", smtp: platformDomain.SMTPConfig{Host: "smtp.sendgrid.net"}, want: "mailpit"},
		{name: "real enabled settings are kept", smtp: platformDomain.SMTPConfig{Host: "real.example.com", IsEnabled: true}, want: "real.example.com"},
		{name: "disabled settings with a saved password are kept", smtp: platformDomain.SMTPConfig{Host: "real.example.com", Password: "enc:v1:abc"}, want: "real.example.com"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			save(t, tt.smtp)
			if err := infrastructure.EnsureDemoSMTP(ctx, url); err != nil {
				t.Fatal(err)
			}
			if got := host(t); got != tt.want {
				t.Errorf("host = %q, want %q", got, tt.want)
			}
		})
	}
}
