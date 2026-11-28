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

// scheduleID posts a schedule to the school's exam and returns its id.
func scheduleID(t *testing.T, call func(method, path, school, body string) (int, []byte), school string, examID string, body string) string {
	t.Helper()
	return createdID(t, call, "/api/v1/exams/"+examID+"/schedules", school, body)
}

// TestExamScheduleDeleteRemovesOnlyTheSchoolsOwnPaper checks DELETE /exams/:id/schedules/:sid against
// a real database: the admin removes their own paper; another school's paper, a paper of another
// exam and unknown ids all answer the same 404 and remove nothing; a paper with marks answers 409
// and is kept; a teacher gets 403.
func TestExamScheduleDeleteRemovesOnlyTheSchoolsOwnPaper(t *testing.T) {
	pool, cleanup := testutil.SetupTestPostgres(t, assessmentMigrations.MigrationFiles)
	defer cleanup()
	app, _, _, _ := newAssessmentSecurityApp(t, pool, &fakeMemberDirectory{})
	ctx := context.Background()
	call := func(method, path, school, body string) (int, []byte) {
		return assessmentCall(t, app, method, path, school, "usr-admin-"+school, "SCHOOL_ADMIN", body)
	}
	countSchedule := func(t *testing.T, id string) int {
		t.Helper()
		var n int
		if err := pool.QueryRow(ctx, `SELECT COUNT(*) FROM exam_schedules WHERE id = $1`, id).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}

	examA := createdID(t, call, "/api/v1/exams", isolationSchoolA, isolationExamA)
	otherExamA := createdID(t, call, "/api/v1/exams", isolationSchoolA, isolationExamA)
	examB := createdID(t, call, "/api/v1/exams", isolationSchoolB, isolationExamB)
	schedA := scheduleID(t, call, isolationSchoolA, examA, `{"class_id":"cls-a","subject_id":"sub-a","exam_date":"2026-12-02"}`)
	markedA := scheduleID(t, call, isolationSchoolA, examA, `{"class_id":"cls-a","subject_id":"sub-m","exam_date":"2026-12-03"}`)
	schedB := scheduleID(t, call, isolationSchoolB, examB, isolationSched)
	if _, err := pool.Exec(ctx, `INSERT INTO exam_results (id, school_id, exam_id, exam_schedule_id, student_id, marks_obtained)
		VALUES ('res-1', $1, $2, $3, 'stu-1', 70)`, isolationSchoolA, examA, markedA); err != nil {
		t.Fatal(err)
	}

	notFound := []struct {
		name, school, path, kept string
	}{
		{"another school's paper through its own exam", isolationSchoolB, "/api/v1/exams/" + examA + "/schedules/" + schedA, schedA},
		{"another school's paper through the caller's exam", isolationSchoolB, "/api/v1/exams/" + examB + "/schedules/" + schedA, schedA},
		{"a paper of another exam of the same school", isolationSchoolA, "/api/v1/exams/" + otherExamA + "/schedules/" + schedA, schedA},
		{"an unknown paper", isolationSchoolA, "/api/v1/exams/" + examA + "/schedules/" + unknownExamID, schedA},
		{"an unknown exam", isolationSchoolB, "/api/v1/exams/" + unknownExamID + "/schedules/" + schedB, schedB},
	}
	var firstBody string
	for _, tc := range notFound {
		t.Run(tc.name+" answers 404 and removes nothing", func(t *testing.T) {
			status, body := isolationCall(t, call, http.MethodDelete, tc.path, tc.school, "")
			if status != http.StatusNotFound {
				t.Errorf("status %d, want 404; body %s", status, body)
			}
			if firstBody == "" {
				firstBody = body
			} else if body != firstBody {
				t.Errorf("body %s differs from %s (existence oracle)", body, firstBody)
			}
			if countSchedule(t, tc.kept) != 1 {
				t.Errorf("schedule %s was removed", tc.kept)
			}
		})
	}

	t.Run("a teacher is refused with 403", func(t *testing.T) {
		status, raw := assessmentCall(t, app, http.MethodDelete, "/api/v1/exams/"+examA+"/schedules/"+schedA, isolationSchoolA, "usr-teacher", "TEACHER", "")
		if status != http.StatusForbidden {
			t.Errorf("status %d, want 403; body %s", status, raw)
		}
		if countSchedule(t, schedA) != 1 {
			t.Error("teacher removed the schedule")
		}
	})

	t.Run("a paper with marks answers 409 and keeps the marks", func(t *testing.T) {
		status, body := isolationCall(t, call, http.MethodDelete, "/api/v1/exams/"+examA+"/schedules/"+markedA, isolationSchoolA, "")
		if status != http.StatusConflict {
			t.Errorf("status %d, want 409; body %s", status, body)
		}
		if countSchedule(t, markedA) != 1 {
			t.Error("schedule with marks was removed")
		}
	})

	t.Run("the admin removes their own paper", func(t *testing.T) {
		status, body := isolationCall(t, call, http.MethodDelete, "/api/v1/exams/"+examA+"/schedules/"+schedA, isolationSchoolA, "")
		if status != http.StatusOK {
			t.Fatalf("status %d, want 200; body %s", status, body)
		}
		if countSchedule(t, schedA) != 0 {
			t.Error("schedule is still stored")
		}
	})
}

// TestExamWritesRejectInvalidNameAndForeignScale checks the exam create and update validation that
// needs the database: a name longer than the 150-character column and a grading scale that is not
// the school's answer 400 with an apperr message, and an unknown and a foreign scale answer alike.
func TestExamWritesRejectInvalidNameAndForeignScale(t *testing.T) {
	pool, cleanup := testutil.SetupTestPostgres(t, assessmentMigrations.MigrationFiles)
	defer cleanup()
	app, _, _, _ := newAssessmentSecurityApp(t, pool, &fakeMemberDirectory{})
	call := func(method, path, school, body string) (int, []byte) {
		return assessmentCall(t, app, method, path, school, "usr-admin-"+school, "SCHOOL_ADMIN", body)
	}
	scaleA := createdID(t, call, "/api/v1/exams/grading-scales", isolationSchoolA, isolationScale)
	examB := createdID(t, call, "/api/v1/exams", isolationSchoolB, isolationExamB)
	examBody := func(name string, scale string) string {
		b, _ := json.Marshal(map[string]string{
			"name": name, "academic_year_id": "yr-b", "exam_type": "MID_TERM",
			"start_date": "2026-12-01", "end_date": "2026-12-05", "grading_scale_id": scale,
		})
		return string(b)
	}
	khmer150 := strings.Repeat("ក", 150)

	tests := []struct {
		name, method, path, body string
		wantStatus               int
		wantError                string
	}{
		{"create with a 150-character Khmer name", http.MethodPost, "/api/v1/exams", examBody(khmer150, ""), http.StatusCreated, ""},
		{"create with a 151-character name", http.MethodPost, "/api/v1/exams", examBody(khmer150+"x", ""), http.StatusBadRequest, "exam name must be at most 150 characters"},
		{"update to a 151-character name", http.MethodPut, "/api/v1/exams/" + examB, `{"name":"` + strings.Repeat("a", 151) + `"}`, http.StatusBadRequest, "exam name must be at most 150 characters"},
		{"create with another school's scale", http.MethodPost, "/api/v1/exams", examBody("Final", scaleA), http.StatusBadRequest, "grading scale not found"},
		{"create with an unknown scale", http.MethodPost, "/api/v1/exams", examBody("Final", unknownExamID), http.StatusBadRequest, "grading scale not found"},
		{"update with another school's scale", http.MethodPut, "/api/v1/exams/" + examB, `{"grading_scale_id":"` + scaleA + `"}`, http.StatusBadRequest, "grading scale not found"},
		{"update with an unknown scale", http.MethodPut, "/api/v1/exams/" + examB, `{"grading_scale_id":"` + unknownExamID + `"}`, http.StatusBadRequest, "grading scale not found"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			status, raw := call(tc.method, tc.path, isolationSchoolB, tc.body)
			if status != tc.wantStatus {
				t.Fatalf("status %d, want %d; body %s", status, tc.wantStatus, raw)
			}
			if tc.wantError == "" {
				return
			}
			var envelope struct {
				Error string `json:"error"`
			}
			if err := json.Unmarshal(raw, &envelope); err != nil {
				t.Fatal(err)
			}
			if envelope.Error != tc.wantError {
				t.Errorf("error %q, want %q", envelope.Error, tc.wantError)
			}
		})
	}
}
