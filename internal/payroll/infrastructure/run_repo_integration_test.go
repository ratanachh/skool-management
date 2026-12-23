package infrastructure_test

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/golang-migrate/migrate/v4"
	_ "github.com/golang-migrate/migrate/v4/database/postgres"
	"github.com/golang-migrate/migrate/v4/source/iofs"
	"github.com/google/uuid"
	"github.com/ratanachh/skool-management/internal/payroll/domain"
	payrollMigrations "github.com/ratanachh/skool-management/migrations/payroll"
)

// TestPayrollIntegration_ParallelGenerateForOnePeriod forces two generate requests past the
// duplicate check before either inserts; the database must still keep exactly one run.
func TestPayrollIntegration_ParallelGenerateForOnePeriod(t *testing.T) {
	e := newPayrollEnv(t)
	ctx := context.Background()
	schoolID := "school-" + uuid.NewString()
	e.staffWithSalary(t, schoolID, 1000, nil)
	e.staffWithSalary(t, schoolID, 2000, nil)

	b := newBarrier(2)
	svc := e.withRepos(&pausingRepo{PayrollRepository: e.repo, afterExists: b.wait}, e.repo)
	errs := make([]error, 2)
	var wg sync.WaitGroup
	for i := range errs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, errs[i] = svc.GenerateBatchPayrollRun(ctx, schoolID, september("September 2026"))
		}()
	}
	wg.Wait()

	if (errs[0] == nil) == (errs[1] == nil) {
		t.Fatalf("want exactly one success, got errors %v / %v", errs[0], errs[1])
	}
	runs, err := e.repo.ListPayrollRuns(ctx, schoolID, "")
	if err != nil || len(runs) != 1 {
		t.Fatalf("runs = %d, %v; want exactly 1", len(runs), err)
	}
	slips, _ := e.repo.ListPayslipsByRun(ctx, schoolID, runs[0].ID)
	if len(slips) != 2 || cents(runs[0].TotalNetAmount) != 300000 {
		t.Errorf("run has %d payslips, net %v; want 2 and 3000", len(slips), runs[0].TotalNetAmount)
	}
	if n := e.countEvents(t, schoolID, domain.EventPayrollRunGenerated); n != 1 {
		t.Errorf("%d generated events, want 1", n)
	}
}

// TestPayrollIntegration_ParallelTransitions forces two status changes of one run to read it before
// either writes; only one may win and only one event may be published.
func TestPayrollIntegration_ParallelTransitions(t *testing.T) {
	tests := []struct {
		name    string
		prepare []string // actions taking the run to the start status
		actions [2]string
		events  []string
	}{
		{name: "approve twice", prepare: []string{"submit"}, actions: [2]string{"approve", "approve"}, events: []string{domain.EventPayrollRunApproved}},
		{name: "mark paid twice", prepare: []string{"submit", "approve"}, actions: [2]string{"paid", "paid"}, events: []string{domain.EventPayrollRunPaid}},
		{name: "approve and cancel at once", prepare: []string{"submit"}, actions: [2]string{"approve", "cancel"},
			events: []string{domain.EventPayrollRunApproved, domain.EventPayrollRunCancelled}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := newPayrollEnv(t)
			ctx := context.Background()
			schoolID := "school-" + uuid.NewString()
			e.staffWithSalary(t, schoolID, 1000, nil)
			run, _ := e.generate(t, schoolID, "September 2026")

			b := newBarrier(2)
			var reads atomic.Int32
			svc := e.withRepos(e.repo, &pausingTx{repo: e.repo, afterGetPayrollRun: func() {
				if reads.Add(1) <= 2 {
					b.wait()
				}
			}})
			do := func(action string) error {
				var err error
				switch action {
				case "submit":
					_, err = e.payroll.SubmitForApproval(ctx, schoolID, run.ID)
				case "approve":
					_, err = svc.ApprovePayrollRun(ctx, schoolID, run.ID, "admin")
				case "paid":
					_, err = svc.MarkPayrollRunPaid(ctx, schoolID, run.ID)
				case "cancel":
					_, err = svc.CancelPayrollRun(ctx, schoolID, run.ID)
				}
				return err
			}
			for _, a := range tt.prepare {
				if a == "approve" {
					if _, err := e.payroll.ApprovePayrollRun(ctx, schoolID, run.ID, "admin"); err != nil {
						t.Fatal(err)
					}
					continue
				}
				if err := do(a); err != nil {
					t.Fatal(err)
				}
			}

			errs := make([]error, 2)
			var wg sync.WaitGroup
			for i, a := range tt.actions {
				wg.Add(1)
				go func() { defer wg.Done(); errs[i] = do(a) }()
			}
			wg.Wait()

			ok := 0
			for _, err := range errs {
				switch {
				case err == nil:
					ok++
				case !errors.Is(err, domain.ErrInvalidRunStatusChange):
					t.Errorf("loser err = %v, want ErrInvalidRunStatusChange", err)
				}
			}
			if ok != 1 {
				t.Errorf("%d calls succeeded, want exactly 1", ok)
			}
			total := 0
			for _, ev := range tt.events {
				total += e.countEvents(t, schoolID, ev)
			}
			if total != 1 {
				t.Errorf("%d events of %v published, want 1", total, tt.events)
			}
		})
	}
}

// TestPayrollRunRepository_ScopedBySchool proves every payroll run query ignores another school's rows.
func TestPayrollRunRepository_ScopedBySchool(t *testing.T) {
	e := newPayrollEnv(t)
	ctx := context.Background()
	schoolA, schoolB := "school-"+uuid.NewString(), "school-"+uuid.NewString()
	e.staffWithSalary(t, schoolA, 1000, nil)
	run, _ := e.generate(t, schoolA, "September 2026")

	if _, err := e.repo.GetPayrollRun(ctx, schoolB, run.ID); !errors.Is(err, domain.ErrPayrollRunNotFound) {
		t.Errorf("GetPayrollRun from B err = %v", err)
	}
	if got, err := e.repo.ListPayrollRuns(ctx, schoolB, ""); err != nil || len(got) != 0 {
		t.Errorf("ListPayrollRuns from B = %d rows, %v", len(got), err)
	}
	if got, err := e.repo.ListPayrollRuns(ctx, schoolA, string(domain.PayrollRunStatusDraft)); err != nil || len(got) != 1 {
		t.Errorf("ListPayrollRuns DRAFT from A = %d rows, %v", len(got), err)
	}
	if got, _ := e.repo.ListPayrollRuns(ctx, schoolA, string(domain.PayrollRunStatusPaid)); len(got) != 0 {
		t.Errorf("ListPayrollRuns PAID from A = %d rows, want 0", len(got))
	}
	sep := september("September 2026")
	if exists, err := e.repo.ExistsActivePayrollRunForPeriod(ctx, schoolB, sep.PeriodLabel, sep.PeriodStart, sep.PeriodEnd); err != nil || exists {
		t.Errorf("ExistsActivePayrollRunForPeriod from B = %v, %v", exists, err)
	}
	if _, err := e.repo.GetPayrollRunForUpdate(ctx, schoolB, run.ID); !errors.Is(err, domain.ErrPayrollRunNotFound) {
		t.Errorf("GetPayrollRunForUpdate from B err = %v", err)
	}
	forged := *run
	forged.SchoolID = schoolB
	forged.Status = domain.PayrollRunStatusPaid
	if err := e.repo.UpdatePayrollRun(ctx, &forged); !errors.Is(err, domain.ErrPayrollRunNotFound) {
		t.Errorf("UpdatePayrollRun from B err = %v", err)
	}
	for _, act := range []func() (*domain.PayrollRun, error){
		func() (*domain.PayrollRun, error) { return e.payroll.SubmitForApproval(ctx, schoolB, run.ID) },
		func() (*domain.PayrollRun, error) { return e.payroll.CancelPayrollRun(ctx, schoolB, run.ID) },
	} {
		if _, err := act(); !errors.Is(err, domain.ErrPayrollRunNotFound) {
			t.Errorf("transition from B err = %v", err)
		}
	}
	if _, err := e.payroll.GenerateBankDisbursementReport(ctx, schoolB, run.ID); !errors.Is(err, domain.ErrPayrollRunNotFound) {
		t.Errorf("disbursement report from B err = %v", err)
	}
	if got, _ := e.repo.GetPayrollRun(ctx, schoolA, run.ID); got.Status != domain.PayrollRunStatusDraft {
		t.Errorf("school A run status = %s after B's writes, want DRAFT", got.Status)
	}
	// B may run its own September even though A has one.
	e.staffWithSalary(t, schoolB, 1000, nil)
	e.generate(t, schoolB, "September 2026")
}

// TestPayrollIntegration_ParallelGenerateForOverlappingPeriods forces two generate requests with
// different labels but the same dates past both duplicate checks at once. The database
// constraints are dropped first, so only the service's lock and in-transaction check stand
// between the two requests and a double payment.
func TestPayrollIntegration_ParallelGenerateForOverlappingPeriods(t *testing.T) {
	e := newPayrollEnv(t)
	ctx := context.Background()
	schoolID := "school-" + uuid.NewString()
	e.staffWithSalary(t, schoolID, 1000, nil)
	if _, err := e.pool.Exec(ctx, `
		ALTER TABLE payroll_runs DROP CONSTRAINT ex_payroll_run_active_period;
		DROP INDEX uq_payroll_run_active_label`); err != nil {
		t.Fatal(err)
	}

	outside, inside := newBarrier(2), newBarrier(2)
	svc := e.withRepos(&pausingRepo{PayrollRepository: e.repo, afterExists: outside.wait},
		&pausingTx{repo: e.repo, afterExists: inside.wait})
	labels := []string{"September 2026", "Sep 2026"}
	errs := make([]error, len(labels))
	var wg sync.WaitGroup
	for i, label := range labels {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, errs[i] = svc.GenerateBatchPayrollRun(ctx, schoolID, september(label))
		}()
	}
	wg.Wait()

	ok := 0
	for _, err := range errs {
		switch {
		case err == nil:
			ok++
		case !errors.Is(err, domain.ErrPayrollRunAlreadyExists):
			t.Errorf("loser err = %v, want ErrPayrollRunAlreadyExists", err)
		}
	}
	runs, _ := e.repo.ListPayrollRuns(ctx, schoolID, "")
	if ok != 1 || len(runs) != 1 {
		t.Errorf("%d calls succeeded and %d runs stored, want exactly 1 of each", ok, len(runs))
	}
	if n := e.countEvents(t, schoolID, domain.EventPayrollRunGenerated); n != 1 {
		t.Errorf("%d generated events, want 1", n)
	}
}

// TestPayrollRunRepository_ActivePeriodsCannotOverlap inserts runs straight through the
// repository, past the service's checks, to prove the database itself refuses a second active
// run for the same label or for any shared day, and lets a cancelled period be run again.
func TestPayrollRunRepository_ActivePeriodsCannotOverlap(t *testing.T) {
	e := newPayrollEnv(t)
	ctx := context.Background()
	schoolA, schoolB := "school-"+uuid.NewString(), "school-"+uuid.NewString()
	date := func(m time.Month, d int) time.Time { return time.Date(2026, m, d, 0, 0, 0, 0, time.UTC) }
	insert := func(schoolID string, label string, start time.Time, end time.Time) (*domain.PayrollRun, error) {
		now := time.Now()
		run := &domain.PayrollRun{ID: uuid.NewString(), SchoolID: schoolID, PeriodLabel: label, PeriodStart: start, PeriodEnd: end,
			Status: domain.PayrollRunStatusDraft, CreatedAt: now, UpdatedAt: now}
		return run, e.repo.CreatePayrollRun(ctx, run)
	}
	september, err := insert(schoolA, "September 2026", date(9, 1), date(9, 30))
	if err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name    string
		school  string
		label   string
		start   time.Time
		end     time.Time
		wantErr error
	}{
		{name: "same dates under another label", school: schoolA, label: "Sep 2026", start: date(9, 1), end: date(9, 30), wantErr: domain.ErrPayrollRunAlreadyExists},
		{name: "first half of the month", school: schoolA, label: "Sep first half", start: date(9, 1), end: date(9, 15), wantErr: domain.ErrPayrollRunAlreadyExists},
		{name: "sharing only the last day", school: schoolA, label: "Sep 30 - Oct 5", start: date(9, 30), end: date(10, 5), wantErr: domain.ErrPayrollRunAlreadyExists},
		{name: "same label on other dates", school: schoolA, label: "September 2026", start: date(11, 1), end: date(11, 30), wantErr: domain.ErrPayrollRunAlreadyExists},
		{name: "the next month is fine", school: schoolA, label: "October 2026", start: date(10, 1), end: date(10, 31)},
		{name: "another school's September is fine", school: schoolB, label: "September 2026", start: date(9, 1), end: date(9, 30)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := insert(tt.school, tt.label, tt.start, tt.end); !errors.Is(err, tt.wantErr) {
				t.Errorf("insert err = %v, want %v", err, tt.wantErr)
			}
		})
	}

	september.Status = domain.PayrollRunStatusCancelled
	if err := e.repo.UpdatePayrollRun(ctx, september); err != nil {
		t.Fatal(err)
	}
	if exists, err := e.repo.ExistsActivePayrollRunForPeriod(ctx, schoolA, "September 2026", date(9, 1), date(9, 30)); err != nil || exists {
		t.Errorf("a cancelled run still counts as active: %v, %v", exists, err)
	}
	if _, err := insert(schoolA, "September 2026", date(9, 1), date(9, 30)); err != nil {
		t.Errorf("re-running a cancelled period under its own label: %v", err)
	}
}

// TestPayrollMigration_TablesAndRunOverlapGuardsUpAndDown rolls payroll-service's migrations all
// the way down and up again: down leaves no payroll table, up brings back the partial label index
// and the exclusion constraint of member 000007, without member's old label-only constraint and
// without a foreign key to a staff table this database does not have.
func TestPayrollMigration_TablesAndRunOverlapGuardsUpAndDown(t *testing.T) {
	e := newPayrollEnv(t)
	ctx := context.Background()
	src, err := iofs.New(payrollMigrations.MigrationFiles, ".")
	if err != nil {
		t.Fatal(err)
	}
	m, err := migrate.NewWithSourceInstance("iofs", src, e.pool.Config().ConnString())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = m.Close() })
	count := func(sql string, args ...any) int {
		t.Helper()
		var n int
		if err := e.pool.QueryRow(ctx, sql, args...).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	tables := `SELECT COUNT(*) FROM pg_tables WHERE schemaname = 'public' AND tablename IN ('salary_structures', 'payroll_runs', 'payslips')`
	constraint := `SELECT COUNT(*) FROM pg_constraint WHERE conrelid = 'payroll_runs'::regclass AND conname = $1`
	index := `SELECT COUNT(*) FROM pg_indexes WHERE tablename = 'payroll_runs' AND indexname = $1`
	staffKeys := `SELECT COUNT(*) FROM pg_constraint WHERE contype = 'f' AND conrelid IN ('salary_structures'::regclass, 'payslips'::regclass)
		AND confrelid <> 'payroll_runs'::regclass`
	assertUp := func() {
		t.Helper()
		if count(tables) != 3 {
			t.Fatalf("payroll tables = %d, want 3", count(tables))
		}
		if count(constraint, "ex_payroll_run_active_period") != 1 || count(index, "uq_payroll_run_active_label") != 1 {
			t.Error("exclusion constraint or partial label index missing")
		}
		if count(constraint, "uq_payroll_run_period") != 0 {
			t.Error("member's old label-only constraint is present")
		}
		if n := count(staffKeys); n != 0 {
			t.Errorf("foreign keys out of payroll's tables = %d, want 0", n)
		}
	}

	assertUp()
	if err := m.Down(); err != nil {
		t.Fatalf("down: %v", err)
	}
	if n := count(tables); n != 0 {
		t.Errorf("payroll tables after down = %d, want 0", n)
	}
	if err := m.Up(); err != nil {
		t.Fatalf("up again: %v", err)
	}
	assertUp()
}

// TestPayrollIntegration_ManyParallelGeneratesShareASmallPool sends ten generate requests for
// overlapping periods at once through a pool of maxTestConns connections. All ten pass the
// pre-check together and queue for the period lock, each holding a pooled connection; the lock
// holder must finish on its own transaction alone, or it waits for a connection forever. Exactly
// one run is created and every call returns well before the test deadline.
func TestPayrollIntegration_ManyParallelGeneratesShareASmallPool(t *testing.T) {
	const calls = 10
	e := newPayrollEnv(t)
	schoolID := "school-" + uuid.NewString()
	for range 3 {
		e.staffWithSalary(t, schoolID, 1000, nil)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	ready := newBarrier(calls)
	svc := e.withRepos(&pausingRepo{PayrollRepository: e.repo, afterExists: ready.wait}, e.repo)
	errs := make([]error, calls)
	var wg sync.WaitGroup
	for i := range calls {
		wg.Add(1)
		go func() {
			defer wg.Done()
			dto := september(fmt.Sprintf("September 2026 #%d", i))
			_, errs[i] = svc.GenerateBatchPayrollRun(ctx, schoolID, dto)
		}()
	}
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(45 * time.Second):
		t.Fatal("parallel generate calls still running after 45s: the pool is exhausted")
	}

	ok := 0
	for i, err := range errs {
		switch {
		case err == nil:
			ok++
		case !errors.Is(err, domain.ErrPayrollRunAlreadyExists):
			t.Errorf("call %d err = %v, want ErrPayrollRunAlreadyExists", i, err)
		}
	}
	runs, err := e.repo.ListPayrollRuns(context.Background(), schoolID, "")
	if err != nil || ok != 1 || len(runs) != 1 {
		t.Errorf("%d calls succeeded and %d runs stored (%v), want exactly 1 of each", ok, len(runs), err)
	}
}
