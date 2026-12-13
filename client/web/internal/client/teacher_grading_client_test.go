package client_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ratanachh/skool-management/client/web/internal/client"
	"github.com/ratanachh/skool-management/client/web/internal/config"
	"github.com/ratanachh/skool-management/client/web/internal/domain"
)

func TestTeacherGradingClient_CallsAndErrorHelpers(t *testing.T) {
	var seen []string
	var lastGradeBody string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		seen = append(seen, r.Method+" "+r.URL.RequestURI())
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/assignments":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"success": true,
				"data":    []domain.TeacherAssignment{{ID: "a1", Title: "Essay", MaxMarks: 20, SubmittedCount: 3, LateCount: 1, GradedCount: 2}},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/assignments/a1":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"success": true,
				"data":    domain.TeacherAssignment{ID: "a1", Title: "Essay", MaxMarks: 20},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/assignments/a1/submissions":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"success": true,
				"data":    []domain.TeacherSubmission{{ID: "s1", AssignmentID: "a1", StudentName: "Alex", Status: "SUBMITTED"}},
			})
		case r.Method == http.MethodPut && r.URL.Path == "/api/v1/assignments/submissions/s1/grade":
			lastGradeBody = string(raw)
			marks := 18.0
			_ = json.NewEncoder(w).Encode(map[string]any{
				"success": true,
				"data":    domain.TeacherSubmission{ID: "s1", AssignmentID: "a1", StudentName: "Alex", Status: "GRADED", MarksObtained: &marks, Feedback: "Good"},
			})
		case r.Method == http.MethodPut && r.URL.Path == "/api/v1/assignments/submissions/forbidden/grade":
			w.WriteHeader(http.StatusForbidden)
			_ = json.NewEncoder(w).Encode(map[string]any{"success": false, "error": "forbidden"})
		default:
			w.WriteHeader(http.StatusNotFound)
			_ = json.NewEncoder(w).Encode(map[string]any{"success": false, "error": "not found"})
		}
	}))
	defer srv.Close()

	gw := client.NewGatewayClientWithHTTP(&config.Config{GatewayURL: srv.URL}, srv.Client())
	ctx := context.Background()

	list, err := gw.ListTeacherAssignments(ctx, "tok")
	if err != nil || len(list) != 1 || list[0].SubmittedCount != 3 || list[0].LateCount != 1 || list[0].GradedCount != 2 {
		t.Fatalf("ListTeacherAssignments = (%+v, %v)", list, err)
	}
	asgn, err := gw.GetTeacherAssignment(ctx, "tok", "a1")
	if err != nil || asgn.ID != "a1" {
		t.Fatalf("GetTeacherAssignment = (%+v, %v)", asgn, err)
	}
	subs, err := gw.ListAssignmentSubmissions(ctx, "tok", "a1")
	if err != nil || len(subs) != 1 || subs[0].ID != "s1" {
		t.Fatalf("ListAssignmentSubmissions = (%+v, %v)", subs, err)
	}

	ts := time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC)
	graded, err := gw.GradeSubmission(ctx, "tok", "s1", domain.GradeSubmissionRequest{
		MarksObtained: 18, Feedback: "Good", ExpectedSubmittedAt: &ts,
	})
	if err != nil || graded.Status != "GRADED" || graded.MarksObtained == nil || *graded.MarksObtained != 18 {
		t.Fatalf("GradeSubmission = (%+v, %v)", graded, err)
	}
	if !strings.Contains(lastGradeBody, `"expected_submitted_at":"2026-06-01T10:00:00Z"`) {
		t.Errorf("grade body = %s, want expected_submitted_at", lastGradeBody)
	}

	if _, err := gw.GradeSubmission(ctx, "tok", "forbidden", domain.GradeSubmissionRequest{MarksObtained: 10}); !client.IsForbidden(err) {
		t.Errorf("forbidden err = %v, want IsForbidden=true", err)
	}
}
