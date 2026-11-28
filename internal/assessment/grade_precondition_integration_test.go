package assessment_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/ratanachh/skool-management/internal/assessment/domain"
	"github.com/ratanachh/skool-management/internal/assessment/service"
)

// Independent QA tests for INC2-02 (PR #51) against real PostgreSQL: the expected_submitted_at
// precondition under concurrency, its timestamp semantics, tenant isolation of the 409, the outbox
// on a refused grade, and stale marks on the staff submit response.

// gradedEvents counts the submission-graded outbox rows for one submission.
func (e *submissionEnv) gradedEvents(t *testing.T, submissionID string) int {
	t.Helper()
	var n int
	if err := e.pool.QueryRow(context.Background(),
		`SELECT COUNT(*) FROM outbox_events WHERE event_type = $1 AND payload->>'submission_id' = $2`,
		domain.EventSubmissionGraded, submissionID).Scan(&n); err != nil {
		t.Fatalf("count graded events: %v", err)
	}
	return n
}

type storedSubmission struct {
	status      string
	submittedAt time.Time
	text        string
	marks       *float64
}

func (e *submissionEnv) stored(t *testing.T, school string, id string) storedSubmission {
	t.Helper()
	var s storedSubmission
	if err := e.pool.QueryRow(context.Background(),
		`SELECT status, submitted_at, COALESCE(submission_text, ''), marks_obtained
		   FROM assignment_submissions WHERE id = $1 AND school_id = $2`, id, school,
	).Scan(&s.status, &s.submittedAt, &s.text, &s.marks); err != nil {
		t.Fatalf("read submission %s: %v", id, err)
	}
	return s
}

// TestGradePrecondition_RaceWithResubmission_Integration races a guarded grade (carrying the
// submitted_at the teacher saw) against the student's resubmission, many times. Whatever the
// interleaving, exactly one side wins and the row is consistent: either GRADED with the original
// submitted_at and text (the resubmission refused as already graded), or the new SUBMITTED work
// with no marks (the grade refused with ErrSubmissionChanged and no graded event). A grade on work
// the teacher never saw is the failure this guards against (INC2-02 AC7).
func TestGradePrecondition_RaceWithResubmission_Integration(t *testing.T) {
	e := newSubmissionEnv(t)
	ctx := context.Background()
	e.assignment(t, submissionSchoolA, "asg-race", time.Now().Add(48*time.Hour))

	const rounds = 40
	outcomes := map[string]int{}
	for i := range rounds {
		student := fmt.Sprintf("std-race-%d", i)
		first, err := e.assessSvc.SubmitAssignment(ctx, adminCaller(submissionSchoolA), "asg-race", service.SubmitAssignmentDTO{StudentID: student, SubmissionText: "v1"})
		if err != nil {
			t.Fatalf("round %d first submit: %v", i, err)
		}
		seen := first.SubmittedAt

		var gradeErr, resubmitErr error
		var wg sync.WaitGroup
		start := make(chan struct{})
		wg.Add(2)
		go func() {
			defer wg.Done()
			<-start
			_, gradeErr = e.assessSvc.GradeSubmission(ctx, adminCaller(submissionSchoolA), first.ID, service.GradeSubmissionDTO{MarksObtained: 15, Feedback: "ok", GradedBy: "stf-1", ExpectedSubmittedAt: &seen})
		}()
		go func() {
			defer wg.Done()
			<-start
			_, resubmitErr = e.assessSvc.SubmitAssignment(ctx, adminCaller(submissionSchoolA), "asg-race", service.SubmitAssignmentDTO{StudentID: student, SubmissionText: "v2"})
		}()
		close(start)
		wg.Wait()

		row := e.stored(t, submissionSchoolA, first.ID)
		events := e.gradedEvents(t, first.ID)
		switch {
		case gradeErr == nil && errors.Is(resubmitErr, domain.ErrSubmissionAlreadyGraded):
			outcomes["grade first"]++
			if row.status != "GRADED" || !row.submittedAt.Equal(seen) || row.text != "v1" || row.marks == nil || *row.marks != 15 || events != 1 {
				t.Errorf("round %d grade won but row = %+v, graded events %d; want GRADED v1 at %v with 15 marks and 1 event", i, row, events, seen)
			}
		case errors.Is(gradeErr, domain.ErrSubmissionChanged) && resubmitErr == nil:
			outcomes["resubmit first"]++
			if row.status != "SUBMITTED" || row.submittedAt.Equal(seen) || row.text != "v2" || row.marks != nil || events != 0 {
				t.Errorf("round %d resubmission won but row = %+v, graded events %d; want SUBMITTED v2, no marks, no event", i, row, events)
			}
		default:
			t.Errorf("round %d: grade err %v, resubmit err %v; want exactly one side to win (row %+v)", i, gradeErr, resubmitErr, row)
		}
	}
	t.Logf("race outcomes over %d rounds: %v", rounds, outcomes)
}

// TestGradePrecondition_ResubmitCommitsWhileGradeWaits_Integration forces the worst interleaving
// deterministically: a resubmission holds the row lock, the guarded grade starts and blocks on it,
// then the resubmission commits a new submitted_at. The grade must re-check its precondition on
// the committed row (409, nothing written, no event). A read-then-write check would grade the new
// work here.
func TestGradePrecondition_ResubmitCommitsWhileGradeWaits_Integration(t *testing.T) {
	e := newSubmissionEnv(t)
	ctx := context.Background()
	e.assignment(t, submissionSchoolA, "asg-lock", time.Now().Add(48*time.Hour))
	first, err := e.assessSvc.SubmitAssignment(ctx, adminCaller(submissionSchoolA), "asg-lock", service.SubmitAssignmentDTO{StudentID: "std-1", SubmissionText: "v1"})
	if err != nil {
		t.Fatal(err)
	}
	seen := first.SubmittedAt

	tx, err := e.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `UPDATE assignment_submissions SET submitted_at = submitted_at + interval '1 second', submission_text = 'v2', updated_at = NOW() WHERE id = $1 AND school_id = $2`, first.ID, submissionSchoolA); err != nil {
		t.Fatal(err)
	}

	gradeDone := make(chan error, 1)
	go func() {
		_, err := e.assessSvc.GradeSubmission(ctx, adminCaller(submissionSchoolA), first.ID, service.GradeSubmissionDTO{MarksObtained: 18, GradedBy: "stf-1", ExpectedSubmittedAt: &seen})
		gradeDone <- err
	}()

	// Wait until the grade's UPDATE is blocked on the row lock.
	deadline := time.Now().Add(5 * time.Second)
	for {
		var waiting int
		if err := e.pool.QueryRow(ctx, `SELECT COUNT(*) FROM pg_stat_activity WHERE wait_event_type = 'Lock' AND query ILIKE '%UPDATE assignment_submissions%'`).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		if waiting > 0 {
			break
		}
		select {
		case err := <-gradeDone:
			t.Fatalf("grade finished before the resubmission committed (err %v): it did not wait on the row", err)
		default:
		}
		if time.Now().After(deadline) {
			t.Fatal("the grade never blocked on the row lock")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}

	select {
	case err := <-gradeDone:
		if !errors.Is(err, domain.ErrSubmissionChanged) {
			t.Fatalf("grade after a resubmission committed under it = %v, want ErrSubmissionChanged", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("grade did not finish after the resubmission committed")
	}
	row := e.stored(t, submissionSchoolA, first.ID)
	if row.status != "SUBMITTED" || row.text != "v2" || row.marks != nil || e.gradedEvents(t, first.ID) != 0 {
		t.Errorf("after the refused grade: row %+v, graded events %d; want SUBMITTED v2 untouched", row, e.gradedEvents(t, first.ID))
	}
}

// TestGradePrecondition_TimestampSemantics_Integration pins down how expected_submitted_at is
// compared over HTTP: the same instant written with another UTC offset matches (200), digits
// below the microsecond PostgreSQL stores are ignored, and one microsecond off is a 409 with
// nothing written and no graded event.
func TestGradePrecondition_TimestampSemantics_Integration(t *testing.T) {
	e := newSubmissionEnv(t)
	ctx := context.Background()
	e.assignment(t, submissionSchoolA, "asg-ts", time.Now().Add(48*time.Hour))

	submit := func(student string) *domain.AssignmentSubmission {
		sub, err := e.assessSvc.SubmitAssignment(ctx, adminCaller(submissionSchoolA), "asg-ts", service.SubmitAssignmentDTO{StudentID: student, SubmissionText: "work"})
		if err != nil {
			t.Fatalf("submit %s: %v", student, err)
		}
		return sub
	}
	grade := func(id string, expected string) (int, map[string]any) {
		return e.call(t, submissionSchoolA, http.MethodPut, "/api/v1/assignments/submissions/"+id+"/grade",
			`{"marks_obtained": 10, "feedback": "f", "expected_submitted_at": "`+expected+`"}`)
	}
	phnomPenh := time.FixedZone("ICT", 7*3600)

	tests := []struct {
		name     string
		expected func(at time.Time) string
		want     int
	}{
		{"same instant, UTC", func(at time.Time) string { return at.UTC().Format(time.RFC3339Nano) }, http.StatusOK},
		{"same instant, +07:00 offset", func(at time.Time) string { return at.In(phnomPenh).Format(time.RFC3339Nano) }, http.StatusOK},
		{"sub-microsecond digits added", func(at time.Time) string { return at.Add(999 * time.Nanosecond).UTC().Format(time.RFC3339Nano) }, http.StatusOK},
		{"one microsecond later", func(at time.Time) string { return at.Add(time.Microsecond).UTC().Format(time.RFC3339Nano) }, http.StatusConflict},
		{"one second earlier", func(at time.Time) string { return at.Add(-time.Second).UTC().Format(time.RFC3339Nano) }, http.StatusConflict},
	}
	for i, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			sub := submit(fmt.Sprintf("std-ts-%d", i))
			status, out := grade(sub.ID, tt.expected(sub.SubmittedAt))
			if status != tt.want {
				t.Fatalf("grade = %d %v, want %d", status, out, tt.want)
			}
			row := e.stored(t, submissionSchoolA, sub.ID)
			events := e.gradedEvents(t, sub.ID)
			if tt.want == http.StatusConflict {
				if out["error"] != domain.ErrSubmissionChanged.Error() {
					t.Errorf("409 body = %v, want the apperr message only", out)
				}
				if row.status != "SUBMITTED" || row.marks != nil || events != 0 {
					t.Errorf("after the 409: row %+v, graded events %d; want untouched, no event", row, events)
				}
				return
			}
			if row.status != "GRADED" || events != 1 {
				t.Errorf("after the 200: row %+v, graded events %d; want GRADED and 1 event", row, events)
			}
		})
	}

	// A malformed expected_submitted_at is a 400 for the payload, never a grade.
	sub := submit("std-ts-bad")
	if status, out := grade(sub.ID, "yesterday"); status != http.StatusBadRequest {
		t.Errorf("malformed expected_submitted_at = %d %v, want 400", status, out)
	}
	if row := e.stored(t, submissionSchoolA, sub.ID); row.status != "SUBMITTED" || row.marks != nil {
		t.Errorf("after a malformed precondition: row %+v, want untouched", row)
	}
}

// TestGradePrecondition_NoCrossTenantOracle_Integration checks that the 409 is never an
// existence oracle across schools: school B grading school A's submission ID with a wrong
// expected_submitted_at gets the same not-found answer as for an unknown ID, never the 409, and
// school A's row and outbox stay untouched.
func TestGradePrecondition_NoCrossTenantOracle_Integration(t *testing.T) {
	e := newSubmissionEnv(t)
	ctx := context.Background()
	e.assignment(t, submissionSchoolA, "asg-oracle", time.Now().Add(48*time.Hour))
	sub, err := e.assessSvc.SubmitAssignment(ctx, adminCaller(submissionSchoolA), "asg-oracle", service.SubmitAssignmentDTO{StudentID: "std-1", SubmissionText: "work"})
	if err != nil {
		t.Fatal(err)
	}
	wrong := sub.SubmittedAt.Add(-time.Hour).UTC().Format(time.RFC3339Nano)
	body := `{"marks_obtained": 20, "expected_submitted_at": "` + wrong + `"}`

	crossStatus, crossOut := e.call(t, submissionSchoolB, http.MethodPut, "/api/v1/assignments/submissions/"+sub.ID+"/grade", body)
	unknownStatus, unknownOut := e.call(t, submissionSchoolB, http.MethodPut, "/api/v1/assignments/submissions/sb-does-not-exist/grade", body)
	if crossStatus == http.StatusConflict || crossStatus != unknownStatus || crossOut["error"] != unknownOut["error"] {
		t.Errorf("school B on school A's ID = %d %v, unknown ID = %d %v; want the same non-409 answer", crossStatus, crossOut, unknownStatus, unknownOut)
	}
	// D-api A5 and the I2-C11 grade table: "Other school / unknown" is 404 (QA-51-01).
	if crossStatus != http.StatusNotFound || unknownStatus != http.StatusNotFound {
		t.Errorf("grade from school B on school A's ID = %d, unknown ID = %d; want 404 for both (QA-51-01)", crossStatus, unknownStatus)
	}
	// Without a precondition too: the plain grade path is the same route.
	if status, out := e.call(t, submissionSchoolB, http.MethodPut, "/api/v1/assignments/submissions/"+sub.ID+"/grade", `{"marks_obtained": 20}`); status != http.StatusNotFound {
		t.Errorf("unguarded grade from school B on school A's ID = %d %v, want 404 (QA-51-01)", status, out)
	}
	if row := e.stored(t, submissionSchoolA, sub.ID); row.status != "SUBMITTED" || row.marks != nil {
		t.Errorf("school A's row after school B's attempt = %+v, want untouched", row)
	}
	if n := e.gradedEvents(t, sub.ID); n != 0 {
		t.Errorf("graded events after school B's attempt = %d, want 0", n)
	}
}

// TestStaffSubmitResponse_NoStaleMarks_Integration covers FU-W7-8 on the staff submit path: a
// resubmission over a SUBMITTED row that still carries a stale pre-#46 grade answers 201 with no
// grade keys, and so does the staff list afterwards.
func TestStaffSubmitResponse_NoStaleMarks_Integration(t *testing.T) {
	e := newSubmissionEnv(t)
	e.assignment(t, submissionSchoolA, "asg-stale", time.Now().Add(48*time.Hour))
	e.submission(t, submissionSchoolA, "sb-stale", "asg-stale", "std-1", domain.SubmissionStatusSubmitted)

	status, out := e.call(t, submissionSchoolA, http.MethodPost, "/api/v1/assignments/asg-stale/submissions", `{"student_id":"std-1","submission_text":"again"}`)
	data, _ := out["data"].(map[string]any)
	if status != http.StatusCreated || data["id"] != "sb-stale" {
		t.Fatalf("staff resubmission = %d %v, want 201 with the stored id", status, out)
	}
	for _, key := range gradeOnlyKeys {
		if _, has := data[key]; has {
			t.Errorf("staff submit response on a SUBMITTED row carries %q = %v", key, data[key])
		}
	}
	_, out = e.call(t, submissionSchoolA, http.MethodGet, "/api/v1/assignments/asg-stale/submissions", "")
	for _, it := range out["data"].([]any) {
		for _, key := range gradeOnlyKeys {
			if v, has := it.(map[string]any)[key]; has {
				t.Errorf("staff list on a SUBMITTED row carries %q = %v", key, v)
			}
		}
	}
}
