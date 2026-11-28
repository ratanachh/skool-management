package handler_test

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	assessmentMigrations "github.com/ratanachh/skool-management/migrations/assessment"
	"github.com/ratanachh/skool-management/pkg/testutil"
)

// Exam setup writes across schools (CTO F-5, C-01). An admin of one school must not reach another
// school's exam through an ID taken from the URL or the body, and the answer must not tell a
// foreign exam apart from an exam that does not exist (no existence oracle).

const (
	isolationSchoolA = "school-exam-a"
	isolationSchoolB = "school-exam-b"
	isolationExamA   = `{"name":"School A secret mid-term","academic_year_id":"yr-a","exam_type":"MID_TERM","start_date":"2026-12-01","end_date":"2026-12-05"}`
	isolationExamB   = `{"name":"School B mid-term","academic_year_id":"yr-b","exam_type":"MID_TERM","start_date":"2026-12-01","end_date":"2026-12-05"}`
	isolationSched   = `{"class_id":"cls-b","subject_id":"sub-b","exam_date":"2026-12-02"}`
	isolationScale   = `{"name":"A-F","scale_type":"LETTER","rules":[{"min_score":50,"max_score":100,"grade":"A"},{"min_score":0,"max_score":49.99,"grade":"F"}]}`
	unknownExamID    = "00000000-0000-4000-8000-000000000000"
)

// isolationCall sends one admin request for a school and returns the status and the raw body.
func isolationCall(t *testing.T, call func(method, path, school, body string) (int, []byte), method string, path string, school string, body string) (int, string) {
	t.Helper()
	status, raw := call(method, path, school, body)
	return status, string(raw)
}

// createdID posts a create request and reads data.id from its 201 envelope.
func createdID(t *testing.T, call func(method, path, school, body string) (int, []byte), path string, school string, body string) string {
	t.Helper()
	status, raw := isolationCall(t, call, http.MethodPost, path, school, body)
	if status != http.StatusCreated {
		t.Fatalf("create: status %d %s", status, raw)
	}
	var envelope struct {
		Data struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(raw), &envelope); err != nil || envelope.Data.ID == "" {
		t.Fatalf("no id in %s (%v)", raw, err)
	}
	return envelope.Data.ID
}

// TestExamSetupWritesCannotReachAnotherSchoolsExam checks, against a real database, that an admin of
// school B gets the same not-found answer for school A's exam as for an unknown exam on every setup
// write, that nothing of school A's exam changes or leaks, and that school A's grading scale cannot be
// attached to school B's exam.
func TestExamSetupWritesCannotReachAnotherSchoolsExam(t *testing.T) {
	pool, cleanup := testutil.SetupTestPostgres(t, assessmentMigrations.MigrationFiles)
	defer cleanup()
	app, repo, _, _ := newAssessmentSecurityApp(t, pool, &fakeMemberDirectory{})
	ctx := context.Background()
	call := func(method, path, school, body string) (int, []byte) {
		return assessmentCall(t, app, method, path, school, "usr-admin-"+school, "SCHOOL_ADMIN", body)
	}

	examA := createdID(t, call, "/api/v1/exams", isolationSchoolA, isolationExamA)
	scaleA := createdID(t, call, "/api/v1/exams/grading-scales", isolationSchoolA, isolationScale)
	examB := createdID(t, call, "/api/v1/exams", isolationSchoolB, isolationExamB)

	writes := []struct {
		name, method, suffix, body string
	}{
		{"update exam", http.MethodPut, "", `{"name":"Renamed by school B"}`},
		{"create schedule", http.MethodPost, "/schedules", isolationSched},
	}
	for _, w := range writes {
		t.Run(w.name+" on another school's exam answers like an unknown exam", func(t *testing.T) {
			foreignStatus, foreignBody := isolationCall(t, call, w.method, "/api/v1/exams/"+examA+w.suffix, isolationSchoolB, w.body)
			unknownStatus, _ := isolationCall(t, call, w.method, "/api/v1/exams/"+unknownExamID+w.suffix, isolationSchoolB, w.body)
			if foreignStatus != http.StatusNotFound {
				t.Errorf("foreign exam: status %d, want 404; body %s", foreignStatus, foreignBody)
			}
			if foreignStatus != unknownStatus {
				t.Errorf("existence oracle: foreign exam %d, unknown exam %d", foreignStatus, unknownStatus)
			}
			if strings.Contains(foreignBody, "School A secret") {
				t.Errorf("school A's exam name leaked to school B: %s", foreignBody)
			}
		})
	}

	t.Run("school A's exam and its schedules are unchanged", func(t *testing.T) {
		exam, err := repo.GetExam(ctx, isolationSchoolA, examA)
		if err != nil || exam.Name != "School A secret mid-term" {
			t.Errorf("school A's exam changed: %+v %v", exam, err)
		}
		var rows int
		if err := pool.QueryRow(ctx, `SELECT COUNT(*) FROM exam_schedules WHERE exam_id = $1`, examA).Scan(&rows); err != nil {
			t.Fatal(err)
		}
		if rows != 0 {
			t.Errorf("school B stored %d schedule row(s) that point at school A's exam", rows)
		}
	})

	t.Run("school A's grading scale cannot be attached to school B's exam", func(t *testing.T) {
		status, body := isolationCall(t, call, http.MethodPut, "/api/v1/exams/"+examB, isolationSchoolB, `{"grading_scale_id":"`+scaleA+`"}`)
		exam, err := repo.GetExam(ctx, isolationSchoolB, examB)
		if err != nil {
			t.Fatal(err)
		}
		if exam.GradingScaleID == scaleA {
			t.Errorf("school B's exam now uses school A's grading scale (status %d %s)", status, body)
		}
	})
}

// TestExamUpdateSavesYearAndTerm checks that the edit form's academic year and term (ui-spec
// S-AD-EXAMS edit modal) are stored by PUT /exams/:id, like the other fields.
func TestExamUpdateSavesYearAndTerm(t *testing.T) {
	pool, cleanup := testutil.SetupTestPostgres(t, assessmentMigrations.MigrationFiles)
	defer cleanup()
	app, repo, _, _ := newAssessmentSecurityApp(t, pool, &fakeMemberDirectory{})
	call := func(method, path, school, body string) (int, []byte) {
		return assessmentCall(t, app, method, path, school, "usr-admin", "SCHOOL_ADMIN", body)
	}

	examID := createdID(t, call, "/api/v1/exams", isolationSchoolA, `{"name":"Mid","academic_year_id":"yr-1","term_id":"term-1","exam_type":"MID_TERM","start_date":"2026-12-01","end_date":"2026-12-05"}`)
	status, body := isolationCall(t, call, http.MethodPut, "/api/v1/exams/"+examID, isolationSchoolA,
		`{"name":"Mid","academic_year_id":"yr-2","term_id":"term-2","exam_type":"MID_TERM","start_date":"2026-12-01","end_date":"2026-12-05"}`)
	if status != http.StatusOK {
		t.Fatalf("update: status %d %s", status, body)
	}
	exam, err := repo.GetExam(context.Background(), isolationSchoolA, examID)
	if err != nil {
		t.Fatal(err)
	}
	if exam.AcademicYearID != "yr-2" || exam.TermID != "term-2" {
		t.Errorf("year/term not saved: academic_year_id %q term_id %q, want yr-2 term-2", exam.AcademicYearID, exam.TermID)
	}
}
