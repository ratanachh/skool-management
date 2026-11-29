package assessment_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ratanachh/skool-management/internal/assessment/domain"
	"github.com/ratanachh/skool-management/internal/assessment/service"
	"github.com/ratanachh/skool-management/pkg/outbox"
)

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
		portal := service.NewPortalService(service.NewAssessmentService(repo, nil, e.repo, outbox.NewStore()), nil, nil)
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
