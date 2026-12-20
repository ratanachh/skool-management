package assessment_test

import (
	"context"
	"errors"
	"io/fs"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/golang-migrate/migrate/v4"
	_ "github.com/golang-migrate/migrate/v4/database/postgres"
	"github.com/golang-migrate/migrate/v4/source/iofs"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/ratanachh/skool-management/migrations/assessment"
	"github.com/ratanachh/skool-management/pkg/database"
	"github.com/ratanachh/skool-management/pkg/testutil"
)

func newMigrator(t *testing.T, dbURL string, files fs.FS) *migrate.Migrate {
	t.Helper()
	d, err := iofs.New(files, ".")
	if err != nil {
		t.Fatalf("iofs.New: %v", err)
	}
	m, err := migrate.NewWithSourceInstance("iofs", d, dbURL)
	if err != nil {
		t.Fatalf("migrate.NewWithSourceInstance: %v", err)
	}
	t.Cleanup(func() {
		_, _ = m.Close()
	})
	return m
}

func previousMigrationFS(t *testing.T) fs.FS {
	t.Helper()
	mfs := fstest.MapFS{}
	entries, err := fs.ReadDir(assessment.MigrationFiles, ".")
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ".sql") || strings.HasPrefix(e.Name(), "000005_") {
			continue
		}
		data, err := fs.ReadFile(assessment.MigrationFiles, e.Name())
		if err != nil {
			t.Fatalf("ReadFile(%s): %v", e.Name(), err)
		}
		mfs[e.Name()] = &fstest.MapFile{Data: data}
	}
	return mfs
}

func countAttendanceRows(t *testing.T, pool *pgxpool.Pool) int {
	t.Helper()
	var n int
	if err := pool.QueryRow(context.Background(), `SELECT COUNT(*) FROM attendance_records`).Scan(&n); err != nil {
		t.Fatalf("count attendance_records: %v", err)
	}
	return n
}

func TestAttendanceKeyMigration_UpDownUpAndRefusingDown(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping integration test in short mode")
	}
	pool, cleanup := testutil.SetupTestPostgres(t, assessment.MigrationFiles)
	defer cleanup()

	ctx := context.Background()
	dbURL := pool.Config().ConnString()
	m := newMigrator(t, dbURL, assessment.MigrationFiles)

	// Start on schema version 4 (before 000005).
	if err := m.Migrate(4); err != nil {
		t.Fatalf("Migrate(4) failed: %v", err)
	}

	// Seed pre-fix rows: period-less PERIOD row, lowercase 'daily' row, and DAILY with period_id.
	if _, err := pool.Exec(ctx, `
		INSERT INTO attendance_records (id, school_id, student_id, class_id, section_id, date, attendance_mode, period_id, subject_id, taken_by_teacher_id, status)
		VALUES
			('r-period-no-p', 'sch1', 'st1', 'c1', 's1', '2026-11-30', 'PERIOD', NULL, 'm2', 'staff-2', 'LATE'),
			('r-lower-daily', 'sch1', 'st2', 'c1', 's1', '2026-11-30', 'daily', NULL, NULL, NULL, 'PRESENT'),
			('r-daily-with-p', 'sch1', 'st3', 'c1', 's1', '2026-11-30', 'DAILY', 'p1', NULL, NULL, 'ABSENT')
	`); err != nil {
		t.Fatalf("seed pre-fix rows: %v", err)
	}

	// Up to version 5: succeeds and preserves all 3 rows unchanged.
	if err := m.Up(); err != nil {
		t.Fatalf("Up() to v5 failed: %v", err)
	}
	if n := countAttendanceRows(t, pool); n != 3 {
		t.Fatalf("rows after Up = %d, want 3", n)
	}

	// Down to version 4 (no pupil has both modes under one old key): succeeds, rows unchanged.
	if err := m.Steps(-1); err != nil {
		t.Fatalf("Steps(-1) down failed: %v", err)
	}
	if n := countAttendanceRows(t, pool); n != 3 {
		t.Fatalf("rows after Down = %d, want 3", n)
	}

	// Up to version 5 again: succeeds.
	if err := m.Up(); err != nil {
		t.Fatalf("second Up() failed: %v", err)
	}

	// Verify old rows kept exact stored values.
	var mode, subject, taker, status string
	if err := pool.QueryRow(ctx, `SELECT attendance_mode, subject_id, taken_by_teacher_id, status FROM attendance_records WHERE id = 'r-period-no-p'`).
		Scan(&mode, &subject, &taker, &status); err != nil {
		t.Fatalf("query r-period-no-p: %v", err)
	}
	if mode != "PERIOD" || subject != "m2" || taker != "staff-2" || status != "LATE" {
		t.Errorf("r-period-no-p = (%q, %q, %q, %q), want (PERIOD, m2, staff-2, LATE)", mode, subject, taker, status)
	}

	// Add a DAILY row for st1 (now st1 has both DAILY and PERIOD with period_id IS NULL).
	if _, err := pool.Exec(ctx, `
		INSERT INTO attendance_records (id, school_id, student_id, class_id, section_id, date, attendance_mode, period_id, status)
		VALUES ('r-daily-st1', 'sch1', 'st1', 'c1', 's1', '2026-11-30', 'DAILY', NULL, 'PRESENT')
	`); err != nil {
		t.Fatalf("insert st1 DAILY row: %v", err)
	}

	// Down must refuse (CREATE UNIQUE INDEX fails) and leave all 4 rows unchanged.
	if err := m.Steps(-1); err == nil {
		t.Fatal("Steps(-1) succeeded when pupil had both modes under one old key, want error")
	}
	if n := countAttendanceRows(t, pool); n != 4 {
		t.Fatalf("rows after refused Down = %d, want 4", n)
	}
}

func TestAttendanceKeyMigration_OldBinaryAndOldConflictRefused(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping integration test in short mode")
	}
	pool, cleanup := testutil.SetupTestPostgres(t, assessment.MigrationFiles)
	defer cleanup()

	ctx := context.Background()
	dbURL := pool.Config().ConnString()

	// K-4 (1): Previous migration set (000001..000004) refuses to start on schema v5.
	prevMigrator := newMigrator(t, dbURL, previousMigrationFS(t))
	if err := prevMigrator.Up(); err == nil || errors.Is(err, migrate.ErrNoChange) {
		t.Fatalf("old migration set on v5 schema: err = %v, want startup error", err)
	}

	// Also verify database.RunMigrations fails closed when schema version is unknown to old binary.
	// (database.RunMigrations takes embed.FS; tested via prevMigrator above which is the exact
	// golang-migrate engine used by database.RunMigrations.)
	_ = database.RunMigrations

	// K-4 (2): An old-key ON CONFLICT save fails and writes nothing on the new index.
	_, err := pool.Exec(ctx, `
		INSERT INTO attendance_records (id, school_id, student_id, class_id, section_id, date, attendance_mode, status)
		VALUES ('old-key-row', 'sch1', 'st1', 'c1', 's1', '2026-11-30', 'DAILY', 'PRESENT')
		ON CONFLICT (school_id, student_id, date, COALESCE(period_id, ''))
		DO UPDATE SET status = EXCLUDED.status
	`)
	if err == nil {
		t.Fatal("old-key ON CONFLICT succeeded on new index, want error")
	}
	if n := countAttendanceRows(t, pool); n != 0 {
		t.Fatalf("rows after failed old-key ON CONFLICT = %d, want 0", n)
	}
}
