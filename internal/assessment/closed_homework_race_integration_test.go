package assessment_test

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/ratanachh/skool-management/internal/assessment/domain"
	"github.com/ratanachh/skool-management/internal/assessment/infrastructure"
	"github.com/ratanachh/skool-management/internal/assessment/service"
	"github.com/ratanachh/skool-management/pkg/outbox"
)

// changeAfterRead runs a change right after the service read the assignment, so it always falls
// between that read and the write.
type changeAfterRead struct {
	*infrastructure.PostgresAssessmentRepository
	change func()
}

func (r *changeAfterRead) GetAssignment(ctx context.Context, schoolID string, id string) (*domain.Assignment, error) {
	a, err := r.PostgresAssessmentRepository.GetAssignment(ctx, schoolID, id)
	r.change()
	return a, err
}

func (e *guardEnv) exec(t *testing.T, sql string, args ...any) {
	t.Helper()
	if _, err := e.pool.Exec(context.Background(), sql, args...); err != nil {
		t.Errorf("%s: %v", sql, err)
	}
}

func TestHandInRefusedWhenHomeworkChangesBetweenReadAndWrite_Integration(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping integration test in short mode")
	}
	e := newGuardEnv(t)
	ctx := context.Background()
	tests := []struct {
		name   string
		change string
		want   error
	}{
		{"closed", `UPDATE assignments SET status = 'CLOSED' WHERE id = $1 AND school_id = $2`, domain.ErrAssignmentClosed},
		{"unpublished", `UPDATE assignments SET status = 'DRAFT' WHERE id = $1 AND school_id = $2`, domain.ErrAssignmentClosed},
		{"moved to another class", `UPDATE assignments SET class_id = 'cls-else' WHERE id = $1 AND school_id = $2`, domain.ErrAssignmentClosed},
		{"moved to another section", `UPDATE assignments SET section_id = 'sec-else' WHERE id = $1 AND school_id = $2`, domain.ErrAssignmentClosed},
		{"moved to another school", `UPDATE assignments SET school_id = 'school-else' WHERE id = $1 AND school_id = $2`, domain.ErrAssignmentClosed},
		{"deleted", `DELETE FROM assignments WHERE id = $1 AND school_id = $2`, domain.ErrAssignmentClosed},
		{"still open, class-wide as an empty section", `UPDATE assignments SET section_id = '' WHERE id = $1 AND school_id = $2`, nil},
	}
	for i, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			id := fmt.Sprintf("between-%d", i)
			e.assignment(t, guardSchoolA, id, time.Now().Add(48*time.Hour))
			repo := &changeAfterRead{PostgresAssessmentRepository: e.repo, change: func() { e.exec(t, tt.change, id, guardSchoolA) }}
			svc := service.NewAssessmentService(repo, nil, e.repo, outbox.NewStore())
			portal := service.NewPortalService(svc, nil, nil)
			events := e.count(t, `SELECT count(*) FROM outbox_events`)

			_, err := portal.SubmitStudentHomework(ctx, guardSchoolA, guardStudent, guardClass, "", id, service.SubmitAssignmentDTO{SubmissionText: "answer"})
			if !errors.Is(err, tt.want) {
				t.Errorf("err = %v, want %v", err, tt.want)
			}
			wantRows := 0
			if tt.want == nil {
				wantRows = 1
			}
			if n := e.count(t, `SELECT count(*) FROM assignment_submissions WHERE assignment_id = $1`, id); n != wantRows {
				t.Errorf("rows = %d, want %d", n, wantRows)
			}
			if n := e.count(t, `SELECT count(*) FROM outbox_events`) - events; n != wantRows {
				t.Errorf("events = %d, want %d", n, wantRows)
			}
		})
	}

	t.Run("late is decided by the due date of the locked row", func(t *testing.T) {
		e.assignment(t, guardSchoolA, "between-due", time.Now().Add(48*time.Hour))
		repo := &changeAfterRead{PostgresAssessmentRepository: e.repo, change: func() {
			e.exec(t, `UPDATE assignments SET due_date = NOW() - INTERVAL '1 day' WHERE id = 'between-due'`)
		}}
		portal := service.NewPortalService(service.NewAssessmentService(repo, nil, e.repo, outbox.NewStore()), nil, nil)
		sub, err := portal.SubmitStudentHomework(ctx, guardSchoolA, guardStudent, guardClass, "", "between-due", service.SubmitAssignmentDTO{SubmissionText: "answer"})
		if err != nil || sub.Status != domain.SubmissionStatusLate {
			t.Errorf("submission = %+v, %v, want LATE", sub, err)
		}
	})
}

// TestClosedAndGradedGuardsHoldInBothLockOrders_Integration overlaps a hand-in with a close and a
// grade in both orders: each guard holds and nobody deadlocks.
func TestClosedAndGradedGuardsHoldInBothLockOrders_Integration(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping integration test in short mode")
	}
	e := newGuardEnv(t)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	handIn := func(id string, text string) error {
		_, err := e.portalSvc.SubmitStudentHomework(ctx, guardSchoolA, guardStudent, guardClass, "", id, service.SubmitAssignmentDTO{SubmissionText: text})
		return err
	}
	closeHomework := func(id string) error {
		a, err := e.repo.GetAssignment(ctx, guardSchoolA, id)
		if err != nil {
			return err
		}
		a.Status = domain.AssignmentStatusClosed
		return e.repo.UpdateAssignment(ctx, a)
	}
	begin := func(t *testing.T) pgx.Tx {
		t.Helper()
		tx, err := e.pool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = tx.Rollback(context.Background()) })
		return tx
	}

	t.Run("close takes the lock first", func(t *testing.T) {
		for _, graded := range []bool{false, true} {
			id := fmt.Sprintf("close-first-%v", graded)
			e.assignment(t, guardSchoolA, id, time.Now().Add(48*time.Hour))
			var before guardRow
			if graded {
				before = e.submitAndGrade(t, id)
			}
			tx := begin(t)
			if _, err := tx.Exec(ctx, `UPDATE assignments SET status = 'CLOSED' WHERE id = $1 AND school_id = $2`, id, guardSchoolA); err != nil {
				t.Fatal(err)
			}
			done := make(chan error, 1)
			go func() { done <- handIn(id, "sneaky") }()
			waitBlocked(t, e.pool, 1)
			if err := tx.Commit(ctx); err != nil {
				t.Fatal(err)
			}
			if err := <-done; !errors.Is(err, domain.ErrAssignmentClosed) {
				t.Errorf("graded=%v: hand-in err = %v, want ErrAssignmentClosed", graded, err)
			}
			if graded {
				assertGradedUnchanged(t, before, e.load(t, guardSchoolA, id))
			} else if n := e.count(t, `SELECT count(*) FROM assignment_submissions WHERE assignment_id = $1`, id); n != 0 {
				t.Errorf("rows = %d, want 0", n)
			}
		}
	})

	// The hand-in holds the assignment row and waits for the submission row; the close then waits
	// for the hand-in.
	t.Run("hand-in takes the lock first", func(t *testing.T) {
		for _, graded := range []bool{false, true} {
			id := fmt.Sprintf("hand-in-first-%v", graded)
			e.assignment(t, guardSchoolA, id, time.Now().Add(48*time.Hour))
			if err := handIn(id, "first"); err != nil {
				t.Fatal(err)
			}
			tx := begin(t)
			if _, err := tx.Exec(ctx, `UPDATE assignment_submissions SET status = 'GRADED', marks_obtained = 17 WHERE assignment_id = $1 AND school_id = $2`, id, guardSchoolA); err != nil {
				t.Fatal(err)
			}
			submitted, closed := make(chan error, 1), make(chan error, 1)
			go func() { submitted <- handIn(id, "second") }()
			waitBlocked(t, e.pool, 1)
			go func() { closed <- closeHomework(id) }()
			waitBlocked(t, e.pool, 2)
			wantErr, wantText := error(nil), "second"
			var err error
			if graded {
				wantErr, wantText = domain.ErrSubmissionAlreadyGraded, "first"
				err = tx.Commit(ctx)
			} else {
				err = tx.Rollback(ctx)
			}
			if err != nil {
				t.Fatal(err)
			}
			if err := <-submitted; !errors.Is(err, wantErr) {
				t.Errorf("graded=%v: hand-in err = %v, want %v", graded, err, wantErr)
			}
			if err := <-closed; err != nil {
				t.Errorf("graded=%v: close err = %v", graded, err)
			}
			if r := e.load(t, guardSchoolA, id); r.Text != wantText {
				t.Errorf("graded=%v: text = %q, want %q", graded, r.Text, wantText)
			}
		}
	})

	t.Run("hand-in, grade, close and delete together never deadlock", func(t *testing.T) {
		for i := range 25 {
			id := fmt.Sprintf("together-%02d", i)
			e.assignment(t, guardSchoolA, id, time.Now().Add(48*time.Hour))
			if err := handIn(id, "first"); err != nil {
				t.Fatal(err)
			}
			subID := e.load(t, guardSchoolA, id).ID
			ops := []func() error{
				func() error { return handIn(id, "second") },
				func() error { return closeHomework(id) },
				func() error {
					_, err := e.assessSvc.GradeSubmission(ctx, adminCaller(guardSchoolA), subID, service.GradeSubmissionDTO{MarksObtained: 17})
					return err
				},
			}
			if i%2 == 1 {
				ops = append(ops, func() error { return e.repo.DeleteAssignment(ctx, guardSchoolA, id) })
			}
			errs := make([]error, len(ops))
			var wg sync.WaitGroup
			start := make(chan struct{})
			for n, op := range ops {
				wg.Add(1)
				go func() { defer wg.Done(); <-start; errs[n] = op() }()
			}
			close(start)
			wg.Wait()
			for _, err := range errs {
				known := err == nil || errors.Is(err, domain.ErrAssignmentClosed) || errors.Is(err, domain.ErrAssignmentNotFound) ||
					errors.Is(err, domain.ErrSubmissionAlreadyGraded) || errors.Is(err, domain.ErrSubmissionNotFound)
				if !known {
					t.Errorf("%s: unexpected error %v", id, err)
				}
			}
			if len(ops) == 3 {
				if r := e.load(t, guardSchoolA, id); r.Status != "GRADED" || r.Marks == nil || *r.Marks != 17 {
					t.Errorf("%s: grade lost: %+v", id, r)
				}
			}
		}
	})
}
