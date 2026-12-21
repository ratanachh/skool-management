package service_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/ratanachh/skool-management/internal/assessment/domain"
	"github.com/ratanachh/skool-management/internal/assessment/handler"
	"github.com/ratanachh/skool-management/internal/assessment/infrastructure"
	"github.com/ratanachh/skool-management/internal/assessment/service"
	assessmentMigrations "github.com/ratanachh/skool-management/migrations/assessment"
	"github.com/ratanachh/skool-management/pkg/memberclient"
	"github.com/ratanachh/skool-management/pkg/memberclient/memberclienttest"
	"github.com/ratanachh/skool-management/pkg/outbox"
	"github.com/ratanachh/skool-management/pkg/testutil"
)

type portalResp struct {
	status int
	body   string
	env    struct {
		Success bool            `json:"success"`
		Data    json.RawMessage `json:"data"`
		Error   string          `json:"error"`
	}
}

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
			svc := service.NewAssessmentService(repo, nil, e.repo, outbox.NewStore()).UseSubjectLookup(&fakeSubjectLookup{})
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
		portal := service.NewPortalService(service.NewAssessmentService(repo, nil, e.repo, outbox.NewStore()).UseSubjectLookup(&fakeSubjectLookup{}), nil, nil)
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

func (e *guardEnv) handInAs(ctx context.Context, student string, id string, section string) error {
	_, err := e.portalSvc.SubmitStudentHomework(ctx, guardSchoolA, student, guardClass, section, id, service.SubmitAssignmentDTO{SubmissionText: "answer"})
	return err
}

func (e *guardEnv) submissionEvents(t *testing.T, id string) int {
	t.Helper()
	return e.count(t, `SELECT count(*) FROM outbox_events WHERE event_type = $2 AND payload::text LIKE '%"' || $1::text || '"%'`, id, domain.EventSubmissionCreated)
}

// A change that is committed while the hand-in waits for the row must be judged on the new row.
func TestHandInWaitingForAnUncommittedChangeIsJudgedOnTheCommittedRow_Integration(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping integration test in short mode")
	}
	e := newGuardEnv(t)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	tests := []struct {
		name     string
		change   string
		rollback bool
		want     error
	}{
		{"unpublished", `UPDATE assignments SET status = 'DRAFT' WHERE id = $1`, false, domain.ErrAssignmentClosed},
		{"closed", `UPDATE assignments SET status = 'CLOSED' WHERE id = $1`, false, domain.ErrAssignmentClosed},
		{"closed but rolled back", `UPDATE assignments SET status = 'CLOSED' WHERE id = $1`, true, nil},
		{"class moved", `UPDATE assignments SET class_id = 'cls-else' WHERE id = $1`, false, domain.ErrAssignmentClosed},
		{"section moved", `UPDATE assignments SET section_id = 'sec-else' WHERE id = $1`, false, domain.ErrAssignmentClosed},
		{"section set to the pupil's", `UPDATE assignments SET section_id = 'sec-mine' WHERE id = $1`, false, nil},
		{"school moved", `UPDATE assignments SET school_id = 'school-else' WHERE id = $1`, false, domain.ErrAssignmentClosed},
		{"deleted", `DELETE FROM assignments WHERE id = $1`, false, domain.ErrAssignmentClosed},
		{"made class-wide with an empty section", `UPDATE assignments SET section_id = '' WHERE id = $1`, false, nil},
		{"unrelated edit", `UPDATE assignments SET title = 'new' WHERE id = $1`, false, nil},
	}
	for i, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			id := fmt.Sprintf("waiting-%d", i)
			e.assignment(t, guardSchoolA, id, time.Now().Add(48*time.Hour))
			tx, err := e.pool.Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = tx.Rollback(context.Background()) }()
			if _, err := tx.Exec(ctx, tt.change, id); err != nil {
				t.Fatal(err)
			}
			done := make(chan error, 1)
			go func() { done <- e.handInAs(ctx, guardStudent, id, "sec-mine") }()
			waitBlocked(t, e.pool, 1)
			if tt.rollback {
				err = tx.Rollback(ctx)
			} else {
				err = tx.Commit(ctx)
			}
			if err != nil {
				t.Fatal(err)
			}
			if err := <-done; !errors.Is(err, tt.want) {
				t.Errorf("err = %v, want %v", err, tt.want)
			}
			want := 0
			if tt.want == nil {
				want = 1
			}
			if n := e.count(t, `SELECT count(*) FROM assignment_submissions WHERE assignment_id = $1`, id); n != want {
				t.Errorf("rows = %d, want %d", n, want)
			}
			if n := e.submissionEvents(t, id); n != want {
				t.Errorf("events = %d, want %d", n, want)
			}
		})
	}
}

// Graded work that is refused, for either reason, publishes no event.
func TestRefusedHandInOfGradedWorkPublishesNothing_Integration(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping integration test in short mode")
	}
	e := newGuardEnv(t)
	e.assignment(t, guardSchoolA, "graded-quiet", time.Now().Add(48*time.Hour))
	before := e.submitAndGrade(t, "graded-quiet")
	events := e.count(t, `SELECT count(*) FROM outbox_events`)
	if err := e.handInAs(context.Background(), guardStudent, "graded-quiet", ""); !errors.Is(err, domain.ErrSubmissionAlreadyGraded) {
		t.Errorf("graded: err = %v", err)
	}
	e.exec(t, `UPDATE assignments SET status = 'CLOSED' WHERE id = 'graded-quiet'`)
	if err := e.handInAs(context.Background(), guardStudent, "graded-quiet", ""); !errors.Is(err, domain.ErrAssignmentNotFound) {
		t.Errorf("graded and closed: err = %v", err)
	}
	if n := e.count(t, `SELECT count(*) FROM outbox_events`); n != events {
		t.Errorf("events = %d, want %d", n, events)
	}
	assertGradedUnchanged(t, before, e.load(t, guardSchoolA, "graded-quiet"))
}

// Many pupils hand in while the teacher closes: the close gets through, and nothing that starts
// after it is written.
func TestCloseGetsThroughManyHandIns_Integration(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping integration test in short mode")
	}
	e := newGuardEnv(t)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	e.assignment(t, guardSchoolA, "busy", time.Now().Add(48*time.Hour))
	var closed atomic.Bool
	var accepted, refused, late atomic.Int64
	var wg sync.WaitGroup
	for w := range 40 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for n := 0; ctx.Err() == nil; n++ {
				after := closed.Load()
				err := e.handInAs(ctx, fmt.Sprintf("std-%d-%d", w, n), "busy", "")
				switch {
				case err == nil && after:
					late.Add(1)
				case err == nil:
					accepted.Add(1)
				case errors.Is(err, domain.ErrAssignmentClosed), errors.Is(err, domain.ErrAssignmentNotFound):
					refused.Add(1)
					return
				default:
					t.Errorf("hand-in: %v", err)
					return
				}
			}
		}()
	}
	time.Sleep(500 * time.Millisecond)
	start := time.Now()
	e.exec(t, `UPDATE assignments SET status = 'CLOSED' WHERE id = $1 AND school_id = $2`, "busy", guardSchoolA)
	took := time.Since(start)
	closed.Store(true)
	wg.Wait()
	t.Logf("accepted %d, refused %d, close took %s", accepted.Load(), refused.Load(), took)
	if took > 10*time.Second {
		t.Errorf("close waited %s", took)
	}
	if late.Load() != 0 {
		t.Errorf("%d hand-ins accepted after the close", late.Load())
	}
	rows := e.count(t, `SELECT count(*) FROM assignment_submissions WHERE assignment_id = 'busy'`)
	if rows != int(accepted.Load()) || e.submissionEvents(t, "busy") != rows {
		t.Errorf("rows %d, events %d, accepted %d", rows, e.submissionEvents(t, "busy"), accepted.Load())
	}
}

// Publish, close, edit, grade, delete and several pupils (one of them twice) all at once.
func TestHandInsAndTeacherActionsTogetherKeepRowsAndEventsEqual_Integration(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping integration test in short mode")
	}
	e := newGuardEnv(t)
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	for i := range 40 {
		id := fmt.Sprintf("mixed-%02d", i)
		deletes := i%4 == 3
		e.assignment(t, guardSchoolA, id, time.Now().Add(48*time.Hour))
		if err := e.handInAs(ctx, guardStudent, id, ""); err != nil {
			t.Fatal(err)
		}
		subID := e.load(t, guardSchoolA, id).ID
		set := func(status domain.AssignmentStatus) error {
			a, err := e.repo.GetAssignment(ctx, guardSchoolA, id)
			if err != nil {
				return err
			}
			a.Status = status
			return e.repo.UpdateAssignment(ctx, a)
		}
		var accepted atomic.Int64
		accepted.Store(1)
		submit := func(student string) func() error {
			return func() error {
				err := e.handInAs(ctx, student, id, "")
				// The answer is read back after the commit, so a delete in between makes a written
				// hand-in answer "not found". The event count below still has to match exactly.
				if err == nil || (deletes && errors.Is(err, domain.ErrSubmissionNotFound)) {
					accepted.Add(1)
				}
				return err
			}
		}
		ops := []func() error{
			submit(guardStudent), submit(guardStudent), submit("std-b"), submit("std-c"),
			func() error { return set(domain.AssignmentStatusClosed) },
			func() error { return set(domain.AssignmentStatusPublished) },
			func() error { return set(domain.AssignmentStatusDraft) },
			func() error {
				_, err := e.assessSvc.GradeSubmission(ctx, adminCaller(guardSchoolA), subID, service.GradeSubmissionDTO{MarksObtained: 17})
				return err
			},
		}
		if deletes {
			ops = append(ops, func() error { return e.repo.DeleteAssignment(ctx, guardSchoolA, id) })
		}
		var wg sync.WaitGroup
		for _, op := range ops {
			wg.Add(1)
			go func() {
				defer wg.Done()
				err := op()
				if err != nil && !errors.Is(err, domain.ErrAssignmentClosed) && !errors.Is(err, domain.ErrAssignmentNotFound) &&
					!errors.Is(err, domain.ErrSubmissionAlreadyGraded) && (!deletes || !errors.Is(err, domain.ErrSubmissionNotFound)) {
					t.Errorf("%s: unexpected error %v", id, err)
				}
			}()
		}
		wg.Wait()
		if n := e.submissionEvents(t, id); n != int(accepted.Load()) {
			t.Errorf("%s: events = %d, accepted = %d", id, n, accepted.Load())
		}
		if !deletes {
			if r := e.load(t, guardSchoolA, id); r.Status != "GRADED" || r.Marks == nil || *r.Marks != 17 {
				t.Errorf("%s: grade lost: %+v", id, r)
			}
		}
	}

	// The rounds above overlap by luck. These overlaps are forced, so each guard is proved every run.
	refused := func(name string, id string, want error, handIn func() error) {
		t.Helper()
		graded := e.load(t, guardSchoolA, id)
		rows, events := e.count(t, `SELECT count(*) FROM assignment_submissions WHERE assignment_id = $1`, id), e.submissionEvents(t, id)
		if err := handIn(); !errors.Is(err, want) {
			t.Errorf("%s: err = %v, want %v", name, err, want)
		}
		if n := e.count(t, `SELECT count(*) FROM assignment_submissions WHERE assignment_id = $1`, id); n != rows {
			t.Errorf("%s: rows = %d, want %d", name, n, rows)
		}
		if n := e.submissionEvents(t, id); n != events {
			t.Errorf("%s: events = %d, want %d", name, n, events)
		}
		assertGradedUnchanged(t, graded, e.load(t, guardSchoolA, id))
	}
	graded := func(id string) string {
		e.assignment(t, guardSchoolA, id, time.Now().Add(48*time.Hour))
		e.submitAndGrade(t, id)
		return id
	}

	id := graded("forced-graded")
	refused("graded", id, domain.ErrSubmissionAlreadyGraded, func() error { return e.handInAs(ctx, guardStudent, id, "") })

	id = graded("forced-closed")
	refused("closed between the read and the write", id, domain.ErrAssignmentClosed, func() error {
		repo := &changeAfterRead{PostgresAssessmentRepository: e.repo, change: func() {
			e.exec(t, `UPDATE assignments SET status = 'CLOSED' WHERE id = $1`, id)
		}}
		portal := service.NewPortalService(service.NewAssessmentService(repo, nil, e.repo, outbox.NewStore()).UseSubjectLookup(&fakeSubjectLookup{}), nil, nil)
		_, err := portal.SubmitStudentHomework(ctx, guardSchoolA, "std-b", guardClass, "", id, service.SubmitAssignmentDTO{SubmissionText: "late"})
		return err
	})

	id = graded("forced-wait")
	refused("close not committed yet", id, domain.ErrAssignmentClosed, func() error {
		tx, err := e.pool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = tx.Rollback(context.Background()) }()
		if _, err := tx.Exec(ctx, `UPDATE assignments SET status = 'CLOSED' WHERE id = $1`, id); err != nil {
			t.Fatal(err)
		}
		done := make(chan error, 1)
		go func() { done <- e.handInAs(ctx, "std-b", id, "") }()
		waitBlocked(t, e.pool, 1)
		if err := tx.Commit(ctx); err != nil {
			t.Fatal(err)
		}
		return <-done
	})
}

// Two pupils of one class never wait for each other, and the HTTP answer to a late close is a 409
// that says so and nothing else.
func TestHandInLockIsSharedAndLateCloseAnswersConflict_Integration(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping integration test in short mode")
	}
	e := newGuardEnv(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	e.assignment(t, guardSchoolA, "shared", time.Now().Add(48*time.Hour))
	tx, err := e.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	if _, err := tx.Exec(ctx, `SELECT 1 FROM assignments WHERE id = 'shared' FOR SHARE`); err != nil {
		t.Fatal(err)
	}
	short, stop := context.WithTimeout(ctx, 5*time.Second)
	defer stop()
	if err := e.handInAs(short, guardStudent, "shared", ""); err != nil {
		t.Errorf("a hand-in waits for another pupil's: %v", err)
	}
	if err := tx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}

	e.assignment(t, guardSchoolA, "late-close", time.Now().Add(48*time.Hour))
	closing, err := e.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = closing.Rollback(context.Background()) }()
	if _, err := closing.Exec(ctx, `UPDATE assignments SET status = 'CLOSED' WHERE id = 'late-close'`); err != nil {
		t.Fatal(err)
	}
	done := make(chan portalResp, 1)
	go func() { done <- e.submitStudent(t, guardUserA, guardSchoolA, "late-close", "x") }()
	waitBlocked(t, e.pool, 1)
	if err := closing.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if got := <-done; got.status != http.StatusConflict || !strings.Contains(got.body, `"this homework is closed"`) || strings.Contains(got.body, "record submission") {
		t.Errorf("late close answers %d %s", got.status, got.body)
	}
}

type submissionReq struct {
	method string
	path   string
	user   string
	tenant string
	body   string
}

func doSubmissionRequest(t *testing.T, app *fiber.App, r submissionReq) portalResp {
	t.Helper()
	var body io.Reader
	if r.body != "" {
		body = bytes.NewReader([]byte(r.body))
	}
	req := httptest.NewRequest(r.method, r.path, body)
	if r.body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("X-User-ID", r.user)
	req.Header.Set("X-User-Role", "STUDENT")
	if r.tenant != "" {
		req.Header.Set("X-Tenant-ID", r.tenant)
	}
	resp, err := app.Test(req, 10000)
	if err != nil {
		t.Fatalf("%s %s: %v", r.method, r.path, err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	out := portalResp{status: resp.StatusCode, body: string(raw)}
	if err := json.Unmarshal(raw, &out.env); err != nil {
		t.Fatalf("%s %s: body is not JSON: %s", r.method, r.path, raw)
	}
	return out
}

func submitPath(assignmentID string) string {
	return "/api/v1/student/homework/" + assignmentID + "/submissions"
}

const (
	guardSchoolA = "tenant-guard-a"
	guardSchoolB = "tenant-guard-b"
	guardStudent = "std-guard"
	guardUserA   = "kc-std-guard-a"
	guardUserB   = "kc-std-guard-b"
	guardClass   = "cls-guard"
)

// guardEnv is a real-PostgreSQL environment for the graded-submission guard.
type guardEnv struct {
	pool      *pgxpool.Pool
	repo      *infrastructure.PostgresAssessmentRepository
	assessSvc *service.AssessmentService
	portalSvc *service.PortalService
	app       *fiber.App
}

type guardRow struct {
	ID, Status, Text, Feedback, GradedBy string
	Marks                                *float64
	GradedAt                             *time.Time
	SubmittedAt, UpdatedAt               time.Time
}

func newGuardEnv(t *testing.T) *guardEnv {
	t.Helper()
	pool, cleanup := testutil.SetupTestPostgres(t, assessmentMigrations.MigrationFiles)
	t.Cleanup(cleanup)

	repo, err := infrastructure.NewPostgresAssessmentRepository(pool)
	if err != nil {
		t.Fatal(err)
	}
	attRepo, err := infrastructure.NewPostgresAttendanceRepository(pool)
	if err != nil {
		t.Fatal(err)
	}
	outboxStore := outbox.NewStore()
	assessSvc := service.NewAssessmentService(repo, attRepo, repo, outboxStore).UseSubjectLookup(&fakeSubjectLookup{})
	portalSvc := service.NewPortalService(assessSvc, service.NewAttendanceService(attRepo, attRepo, outboxStore).UseSubjectLookup(&fakeSubjectLookup{}), nil)

	// School B has a student with the same ID in a class with the same ID.
	members := newFakeMembers()
	members.students[guardSchoolA+"/"+guardStudent] = memberclient.Student{ID: guardStudent, SchoolID: guardSchoolA, ClassID: guardClass}
	members.students[guardSchoolB+"/"+guardStudent] = memberclient.Student{ID: guardStudent, SchoolID: guardSchoolB, ClassID: guardClass}
	members.link(guardSchoolA, guardUserA, "STUDENT", guardStudent)
	members.link(guardSchoolB, guardUserB, "STUDENT", guardStudent)
	srv := memberclienttest.NewServer(t, members.serve)

	app := fiber.New()
	app.Use(func(c *fiber.Ctx) error {
		c.Locals("tenant_id", c.Get("X-Tenant-ID"))
		c.Locals("user_id", c.Get("X-User-ID"))
		role := c.Get("X-Staff-Role")
		if role == "" {
			role = c.Get("X-User-Role")
		}
		c.Locals("user_role", role)
		return c.Next()
	})
	api := app.Group("/api/v1")
	handler.NewPortalHTTPHandler(assessSvc, portalSvc, memberclienttest.NewClient(srv.URL)).RegisterRoutes(api)
	handler.NewAssessmentHTTPHandler(assessSvc).RegisterRoutes(api)

	return &guardEnv{pool: pool, repo: repo, assessSvc: assessSvc, portalSvc: portalSvc, app: app}
}

func (e *guardEnv) assignment(t *testing.T, school string, id string, due time.Time) {
	t.Helper()
	a := &domain.Assignment{
		ID: id, SchoolID: school, ClassID: guardClass, SubjectID: "sub-math", TeacherID: "stf-1",
		Title: "Title " + id, DueDate: due, MaxMarks: 20, Status: domain.AssignmentStatusPublished,
		CreatedAt: time.Now(), UpdatedAt: time.Now(),
	}
	if err := e.repo.CreateAssignment(context.Background(), a); err != nil {
		t.Fatalf("CreateAssignment(%s): %v", id, err)
	}
}

func (e *guardEnv) load(t *testing.T, school string, assignmentID string) guardRow {
	t.Helper()
	var r guardRow
	err := e.pool.QueryRow(context.Background(), `
		SELECT id, status, COALESCE(submission_text, ''), COALESCE(feedback, ''), COALESCE(graded_by, ''),
			marks_obtained, graded_at, submitted_at, updated_at
		FROM assignment_submissions
		WHERE school_id = $1 AND assignment_id = $2 AND student_id = $3`,
		school, assignmentID, guardStudent).Scan(&r.ID, &r.Status, &r.Text, &r.Feedback, &r.GradedBy, &r.Marks, &r.GradedAt, &r.SubmittedAt, &r.UpdatedAt)
	if err != nil {
		t.Fatalf("load submission %s/%s: %v", school, assignmentID, err)
	}
	return r
}

func (e *guardEnv) count(t *testing.T, query string, args ...any) int {
	t.Helper()
	var n int
	if err := e.pool.QueryRow(context.Background(), query, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func (e *guardEnv) submitStudent(t *testing.T, user string, school string, assignmentID string, text string) portalResp {
	t.Helper()
	return doSubmissionRequest(t, e.app, submissionReq{method: http.MethodPost, path: submitPath(assignmentID), user: user, tenant: school, body: `{"submission_text":"` + text + `"}`})
}

func (e *guardEnv) submitStaff(t *testing.T, school string, assignmentID string, text string) portalResp {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/assignments/"+assignmentID+"/submissions",
		strings.NewReader(`{"student_id":"`+guardStudent+`","submission_text":"`+text+`"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Tenant-ID", school)
	req.Header.Set("X-User-ID", "kc-teacher")
	// The staff path as SCHOOL_ADMIN: this test is about the graded guard; teacher scope
	// on this route is covered by service/teacher_scope_integration_test.go.
	req.Header.Set("X-Staff-Role", "SCHOOL_ADMIN")
	resp, err := e.app.Test(req, 10000)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	out := portalResp{status: resp.StatusCode, body: string(raw)}
	if err := json.Unmarshal(raw, &out.env); err != nil {
		t.Fatalf("staff submit: body is not JSON: %s", raw)
	}
	return out
}

// submitAndGrade gives assignmentID a first student submission in school A and grades it 17.
func (e *guardEnv) submitAndGrade(t *testing.T, assignmentID string) guardRow {
	t.Helper()
	if got := e.submitStudent(t, guardUserA, guardSchoolA, assignmentID, "first answer"); got.status != http.StatusCreated {
		t.Fatalf("first submit %s = %d %s", assignmentID, got.status, got.body)
	}
	if err := e.repo.GradeSubmission(context.Background(), guardSchoolA, e.load(t, guardSchoolA, assignmentID).ID, 17, "well done", "stf-1"); err != nil {
		t.Fatalf("GradeSubmission(%s): %v", assignmentID, err)
	}
	return e.load(t, guardSchoolA, assignmentID)
}

func assertGradedUnchanged(t *testing.T, before guardRow, after guardRow) {
	t.Helper()
	if !(after.ID == before.ID && after.Status == before.Status && after.Text == before.Text &&
		after.Feedback == before.Feedback && after.GradedBy == before.GradedBy &&
		after.Marks != nil && before.Marks != nil && *after.Marks == *before.Marks &&
		after.GradedAt != nil && before.GradedAt != nil && after.GradedAt.Equal(*before.GradedAt) &&
		after.SubmittedAt.Equal(before.SubmittedAt) && after.UpdatedAt.Equal(before.UpdatedAt)) {
		t.Errorf("graded row changed:\nbefore %+v\nafter  %+v", before, after)
	}
	if after.Status != string(domain.SubmissionStatusGraded) {
		t.Errorf("status = %s, want GRADED", after.Status)
	}
}

// TestSubmissionGradedGuard_ConflictContract_Integration checks the 409 contract on both paths:
// the exact apperr message, no internal detail, no write; and that first
// submissions and ungraded resubmissions still succeed with SUBMITTED or LATE.
func TestSubmissionGradedGuard_ConflictContract_Integration(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping integration test in short mode")
	}
	e := newGuardEnv(t)
	future := time.Now().UTC().Add(48 * time.Hour)
	past := time.Now().UTC().Add(-48 * time.Hour)
	for _, id := range []string{"c-student", "c-staff"} {
		e.assignment(t, guardSchoolA, id, future)
	}
	e.assignment(t, guardSchoolA, "c-first", future)
	e.assignment(t, guardSchoolA, "c-late", past)

	t.Run("409 carries only the domain message", func(t *testing.T) {
		tests := []struct {
			name   string
			id     string
			submit func(t *testing.T) portalResp
		}{
			{name: "student portal", id: "c-student", submit: func(t *testing.T) portalResp {
				return e.submitStudent(t, guardUserA, guardSchoolA, "c-student", "second answer")
			}},
			{name: "staff on behalf", id: "c-staff", submit: func(t *testing.T) portalResp {
				return e.submitStaff(t, guardSchoolA, "c-staff", "second answer")
			}},
		}
		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				before := e.submitAndGrade(t, tt.id)
				events := e.count(t, `SELECT count(*) FROM outbox_events`)
				got := tt.submit(t)
				if got.status != http.StatusConflict {
					t.Fatalf("status = %d, want 409: %s", got.status, got.body)
				}
				if got.env.Success || got.env.Error != domain.ErrSubmissionAlreadyGraded.Error() {
					t.Errorf("error = %q, want exactly %q", got.env.Error, domain.ErrSubmissionAlreadyGraded.Error())
				}
				for _, leak := range []string{"failed to submit", "assignment_submissions", "SQL", "pgx", "constraint"} {
					if strings.Contains(got.body, leak) {
						t.Errorf("409 body leaks %q: %s", leak, got.body)
					}
				}
				if len(got.env.Data) > 0 && string(got.env.Data) != "null" {
					t.Errorf("409 body carries data: %s", got.env.Data)
				}
				assertGradedUnchanged(t, before, e.load(t, guardSchoolA, tt.id))
				if n := e.count(t, `SELECT count(*) FROM outbox_events`); n != events {
					t.Errorf("outbox events %d -> %d, want none", events, n)
				}
			})
		}
	})

	t.Run("first submission before due is SUBMITTED", func(t *testing.T) {
		if got := e.submitStudent(t, guardUserA, guardSchoolA, "c-first", "answer"); got.status != http.StatusCreated {
			t.Fatalf("status = %d: %s", got.status, got.body)
		}
		if r := e.load(t, guardSchoolA, "c-first"); r.Status != string(domain.SubmissionStatusSubmitted) || r.Marks != nil {
			t.Errorf("first submission row = %+v", r)
		}
	})

	t.Run("first and ungraded re-submission after due are LATE", func(t *testing.T) {
		for i, text := range []string{"late one", "late two"} {
			if got := e.submitStudent(t, guardUserA, guardSchoolA, "c-late", text); got.status != http.StatusCreated {
				t.Fatalf("submit %d status = %d: %s", i, got.status, got.body)
			}
			if r := e.load(t, guardSchoolA, "c-late"); r.Status != string(domain.SubmissionStatusLate) || r.Text != text {
				t.Errorf("submit %d row = %+v", i, r)
			}
		}
	})

	t.Run("a GRADED LATE row is guarded too", func(t *testing.T) {
		if err := e.repo.GradeSubmission(context.Background(), guardSchoolA, e.load(t, guardSchoolA, "c-late").ID, 12, "late but ok", "stf-1"); err != nil {
			t.Fatal(err)
		}
		before := e.load(t, guardSchoolA, "c-late")
		if got := e.submitStudent(t, guardUserA, guardSchoolA, "c-late", "late three"); got.status != http.StatusConflict {
			t.Fatalf("status = %d, want 409: %s", got.status, got.body)
		}
		assertGradedUnchanged(t, before, e.load(t, guardSchoolA, "c-late"))
	})
}

// TestSubmissionGradedGuard_TenantIsolation_Integration: another school
// aiming at school A's assignment ID, with the same student and class IDs, writes nothing and
// never touches school A's graded row; school B's own same-ID student is unaffected by A's grade.
func TestSubmissionGradedGuard_TenantIsolation_Integration(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping integration test in short mode")
	}
	e := newGuardEnv(t)
	future := time.Now().UTC().Add(48 * time.Hour)
	e.assignment(t, guardSchoolA, "t-a", future)
	e.assignment(t, guardSchoolB, "t-b", future)
	before := e.submitAndGrade(t, "t-a")

	t.Run("school B student portal on A's assignment", func(t *testing.T) {
		got := e.submitStudent(t, guardUserB, guardSchoolB, "t-a", "cross tenant")
		if got.status != http.StatusNotFound {
			t.Errorf("status = %d, want 404: %s", got.status, got.body)
		}
	})
	t.Run("school B staff on A's assignment", func(t *testing.T) {
		got := e.submitStaff(t, guardSchoolB, "t-a", "cross tenant")
		if got.status < 400 || got.status == http.StatusConflict {
			t.Errorf("status = %d, want a 4xx that is not 409: %s", got.status, got.body)
		}
	})
	assertGradedUnchanged(t, before, e.load(t, guardSchoolA, "t-a"))
	if n := e.count(t, `SELECT count(*) FROM assignment_submissions WHERE school_id = $1`, guardSchoolB); n != 0 {
		t.Errorf("school B rows = %d, want 0", n)
	}

	t.Run("school B's same-ID student submits and resubmits its own assignment", func(t *testing.T) {
		for _, text := range []string{"b one", "b two"} {
			if got := e.submitStudent(t, guardUserB, guardSchoolB, "t-b", text); got.status != http.StatusCreated {
				t.Fatalf("status = %d: %s", got.status, got.body)
			}
		}
		if r := e.load(t, guardSchoolB, "t-b"); r.Text != "b two" || r.Marks != nil {
			t.Errorf("school B row = %+v", r)
		}
		assertGradedUnchanged(t, before, e.load(t, guardSchoolA, "t-a"))
	})
}

// waitBlocked waits until n sessions are waiting on a lock, so the race below really overlaps.
func waitBlocked(t *testing.T, pool *pgxpool.Pool, n int) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		var waiting int
		if err := pool.QueryRow(context.Background(),
			`SELECT count(*) FROM pg_stat_activity WHERE wait_event_type = 'Lock' AND datname = current_database()`).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		if waiting >= n {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %d blocked sessions", n)
}

// TestSubmissionGradedGuard_Race_Integration: a grade committed while a
// resubmission is in flight is never lost, through the production service and repository code.
func TestSubmissionGradedGuard_Race_Integration(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping integration test in short mode")
	}
	e := newGuardEnv(t)
	ctx := context.Background()
	future := time.Now().UTC().Add(48 * time.Hour)

	resubmit := func(assignmentID string, text string) error {
		_, err := e.portalSvc.SubmitStudentHomework(ctx, guardSchoolA, guardStudent, guardClass, "", assignmentID,
			service.SubmitAssignmentDTO{SubmissionText: text})
		return err
	}
	grade := func(submissionID string) error {
		_, err := e.assessSvc.GradeSubmission(ctx, adminCaller(guardSchoolA), submissionID, service.GradeSubmissionDTO{MarksObtained: 17, Feedback: "well done", GradedBy: "stf-1"})
		return err
	}

	// A grade transaction holds the row; the resubmission blocks on it inside the upsert. When the
	// grade commits, the guard re-checks the committed row and must refuse.
	t.Run("grade commits while resubmit waits on the row", func(t *testing.T) {
		e.assignment(t, guardSchoolA, "r-grade-first", future)
		if err := resubmit("r-grade-first", "first answer"); err != nil {
			t.Fatal(err)
		}
		id := e.load(t, guardSchoolA, "r-grade-first").ID
		tx, err := e.pool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = tx.Rollback(ctx) }()
		// Same statement as PostgresAssessmentRepository.GradeSubmission, held open in a transaction.
		if _, err := tx.Exec(ctx, `
			UPDATE assignment_submissions
			SET marks_obtained = $2, feedback = $3, graded_by = $4,
			    status = 'GRADED', graded_at = NOW(), updated_at = NOW()
			WHERE id = $1 AND school_id = $5`, id, 17, "well done", "stf-1", guardSchoolA); err != nil {
			t.Fatal(err)
		}
		done := make(chan error, 1)
		go func() { done <- resubmit("r-grade-first", "sneaky resubmit") }()
		waitBlocked(t, e.pool, 1)
		if err := tx.Commit(ctx); err != nil {
			t.Fatal(err)
		}
		if err := <-done; !errors.Is(err, domain.ErrSubmissionAlreadyGraded) {
			t.Fatalf("resubmit err = %v, want ErrSubmissionAlreadyGraded", err)
		}
		r := e.load(t, guardSchoolA, "r-grade-first")
		if r.Status != string(domain.SubmissionStatusGraded) || r.Text != "first answer" || r.Marks == nil || *r.Marks != 17 || r.Feedback != "well done" {
			t.Errorf("grade lost or content replaced: %+v", r)
		}
	})

	// Grade and resubmit start together behind a row lock; whichever wins, the grade survives and
	// a successful resubmission is never left showing as GRADED with unrelated content ungraded.
	t.Run("grade and resubmit released together", func(t *testing.T) {
		for i := 0; i < 20; i++ {
			aid := fmt.Sprintf("r-both-%02d", i)
			e.assignment(t, guardSchoolA, aid, future)
			if err := resubmit(aid, "first answer"); err != nil {
				t.Fatal(err)
			}
			id := e.load(t, guardSchoolA, aid).ID
			lock, err := e.pool.Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := lock.Exec(ctx, `SELECT 1 FROM assignment_submissions WHERE id = $1 AND school_id = $2 FOR UPDATE`, id, guardSchoolA); err != nil {
				t.Fatal(err)
			}
			var wg sync.WaitGroup
			var gradeErr, subErr error
			wg.Add(2)
			go func() { defer wg.Done(); gradeErr = grade(id) }()
			go func() { defer wg.Done(); subErr = resubmit(aid, "second answer") }()
			waitBlocked(t, e.pool, 2)
			if err := lock.Commit(ctx); err != nil {
				t.Fatal(err)
			}
			wg.Wait()
			if gradeErr != nil {
				t.Fatalf("%s: grade err = %v", aid, gradeErr)
			}
			r := e.load(t, guardSchoolA, aid)
			if r.Status != string(domain.SubmissionStatusGraded) || r.Marks == nil || *r.Marks != 17 {
				t.Fatalf("%s: grade lost (resubmit err %v): %+v", aid, subErr, r)
			}
			switch {
			case subErr == nil && r.Text != "second answer":
				t.Errorf("%s: resubmit reported success but content is %q", aid, r.Text)
			case errors.Is(subErr, domain.ErrSubmissionAlreadyGraded) && r.Text != "first answer":
				t.Errorf("%s: resubmit refused but content is %q", aid, r.Text)
			case subErr != nil && !errors.Is(subErr, domain.ErrSubmissionAlreadyGraded):
				t.Errorf("%s: unexpected resubmit err %v", aid, subErr)
			}
		}
	})

	t.Run("parallel resubmissions of a GRADED row all refused", func(t *testing.T) {
		e.assignment(t, guardSchoolA, "r-parallel", future)
		before := e.submitAndGrade(t, "r-parallel")
		var wg sync.WaitGroup
		errs := make([]error, 16)
		start := make(chan struct{})
		for i := range errs {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				<-start
				errs[i] = resubmit("r-parallel", fmt.Sprintf("attempt %d", i))
			}(i)
		}
		close(start)
		wg.Wait()
		for i, err := range errs {
			if !errors.Is(err, domain.ErrSubmissionAlreadyGraded) {
				t.Errorf("attempt %d err = %v, want ErrSubmissionAlreadyGraded", i, err)
			}
		}
		assertGradedUnchanged(t, before, e.load(t, guardSchoolA, "r-parallel"))
	})
}
