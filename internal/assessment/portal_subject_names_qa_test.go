package assessment_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ratanachh/skool-management/internal/assessment/domain"
	"github.com/ratanachh/skool-management/internal/assessment/service"
	"github.com/ratanachh/skool-management/pkg/academicclient"
	"github.com/ratanachh/skool-management/pkg/logger"
	"github.com/ratanachh/skool-management/pkg/servicetoken"
	"github.com/ratanachh/skool-management/pkg/servicetoken/servicetokentest"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
)

// qaSubjDynamicLookup changes subject names on the fly and records every call, proving no cache is kept.
type qaSubjDynamicLookup struct {
	mu      sync.Mutex
	catalog map[string]academicclient.Subject
	calls   int
}

func (q *qaSubjDynamicLookup) SubjectNames(ctx context.Context, schoolID string, ids []string) (map[string]academicclient.Subject, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.calls++
	out := make(map[string]academicclient.Subject, len(ids))
	for _, id := range ids {
		if sub, ok := q.catalog[id]; ok {
			out[id] = sub
		}
	}
	return out, nil
}

func (q *qaSubjDynamicLookup) setName(id string, name string) {
	q.mu.Lock()
	defer q.mu.Unlock()
	s := q.catalog[id]
	s.Name = name
	q.catalog[id] = s
}

func requireSubjectName[T any](t *testing.T, label string, items []T, idAndName func(T) (string, string), subjectID string, wantName string) {
	t.Helper()
	for _, item := range items {
		id, name := idAndName(item)
		if id == subjectID {
			if name != wantName {
				t.Errorf("%s %s subject_name = %q, want %q", label, subjectID, name, wantName)
			}
			return
		}
	}
	t.Fatalf("%s: %s item missing", label, subjectID)
}

// TestQA_Subj_PortalService_NoCacheOnRepeatedCalls checks C-03: homework, exam results and report
// cards never cache subject names across requests.
func TestQA_Subj_PortalService_NoCacheOnRepeatedCalls(t *testing.T) {
	t.Parallel()
	lookup := &qaSubjDynamicLookup{
		catalog: map[string]academicclient.Subject{
			"sub-math": {Code: "MATH-101", Name: "Mathematics"},
			"sub-sci":  {Code: "SCI-101", Name: "Science"},
		},
	}
	hwSvc := newPortalServiceWithLookup(newHomeworkFixtureRepo(t), lookup)
	resSvc := newPortalServiceWithLookup(newSubjectResultsRepo(t), lookup)

	homeworkIDAndName := func(it domain.PortalHomeworkItem) (string, string) {
		return it.Assignment.SubjectID, it.Assignment.SubjectName
	}
	resultIDAndName := func(r *domain.ExamResult) (string, string) {
		return r.SubjectID, r.SubjectName
	}
	cardSubjectIDAndName := func(s domain.SubjectScoreReport) (string, string) {
		return s.SubjectID, s.SubjectName
	}

	// Homework: call 1 -> Mathematics, rename -> Applied Maths, call 2 -> Applied Maths.
	items1, err := hwSvc.ListStudentHomework(context.Background(), examSchoolA, studentSectioned, classMine, hwSection, "")
	if err != nil {
		t.Fatalf("homework call 1: %v", err)
	}
	requireSubjectName(t, "homework call 1", items1, homeworkIDAndName, "sub-math", "Mathematics")

	lookup.setName("sub-math", "Applied Maths")
	items2, err := hwSvc.ListStudentHomework(context.Background(), examSchoolA, studentSectioned, classMine, hwSection, "")
	if err != nil {
		t.Fatalf("homework call 2: %v", err)
	}
	requireSubjectName(t, "homework call 2", items2, homeworkIDAndName, "sub-math", "Applied Maths")

	// Exam results & report card: rename again and confirm immediate reflection.
	lookup.setName("sub-math", "Calculus I")
	results, err := resSvc.ListStudentExamResults(context.Background(), examSchoolA, examPublished, studentMine)
	if err != nil {
		t.Fatalf("results: %v", err)
	}
	requireSubjectName(t, "results", results, resultIDAndName, "sub-math", "Calculus I")

	lookup.setName("sub-math", "Calculus II")
	card, err := resSvc.GetStudentReportCard(context.Background(), examSchoolA, examPublished, studentMine)
	if err != nil {
		t.Fatalf("report card: %v", err)
	}
	requireSubjectName(t, "report card", card.Subjects, cardSubjectIDAndName, "sub-math", "Calculus II")
	if lookup.calls != 4 {
		t.Errorf("lookup calls = %d, want 4", lookup.calls)
	}
}

// TestQA_Subj_PortalService_FailureLogsOnceWithoutPII_AllEndpoints verifies that homework, exam
// results, and report cards each emit exactly one warn log with tenant_id, request_id, and error
// (no student ID, marks, or subject names) when the subject lookup fails. Not parallel (global logger).
func TestQA_Subj_PortalService_FailureLogsOnceWithoutPII_AllEndpoints(t *testing.T) {
	const requestID = "1a2b3c4d-5e6f-4a7b-8c9d-0e1f2a3b4c5d"
	cases := []struct {
		name string
		call func(t *testing.T, svc *service.PortalService, ctx context.Context)
	}{
		{
			name: "homework",
			call: func(t *testing.T, svc *service.PortalService, ctx context.Context) {
				items, err := svc.ListStudentHomework(ctx, examSchoolA, studentSectioned, classMine, hwSection, "")
				if err != nil || len(items) == 0 {
					t.Fatalf("ListStudentHomework: len=%d err=%v", len(items), err)
				}
			},
		},
		{
			name: "exam results",
			call: func(t *testing.T, svc *service.PortalService, ctx context.Context) {
				res, err := svc.ListStudentExamResults(ctx, examSchoolA, examPublished, studentMine)
				if err != nil || len(res) == 0 {
					t.Fatalf("ListStudentExamResults: len=%d err=%v", len(res), err)
				}
			},
		},
		{
			name: "report card",
			call: func(t *testing.T, svc *service.PortalService, ctx context.Context) {
				card, err := svc.GetStudentReportCard(ctx, examSchoolA, examPublished, studentMine)
				if err != nil || card == nil || len(card.Subjects) == 0 {
					t.Fatalf("GetStudentReportCard: card=%v err=%v", card, err)
				}
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			core, logs := observer.New(zapcore.WarnLevel)
			prev := logger.Log
			logger.Log = zap.New(core)
			t.Cleanup(func() { logger.Log = prev })

			repo := newHomeworkFixtureRepo(t)
			seedExam(t, repo, examSchoolA, examPublished, domain.ExamStatusPublished, "2026-10-01", classMine)
			if err := repo.UpsertBatchExamResults(context.Background(), []*domain.ExamResult{{
				ID: "res-qa-1", SchoolID: examSchoolA, ExamID: examPublished, ExamScheduleID: "sch-" + examPublished + "-math",
				StudentID: studentMine, SubjectID: "sub-math", MarksObtained: 88, MaxMarks: 100, Percentage: 88, Grade: "A", GPAPoint: 4, IsPassed: true,
			}}); err != nil {
				t.Fatalf("seed result: %v", err)
			}

			lookup := &fakeSubjectLookup{err: errors.New("academic-service timeout")}
			svc := newPortalServiceWithLookup(repo, lookup)
			ctx := service.WithRequestID(context.Background(), requestID)
			tc.call(t, svc, ctx)

			entries := logs.All()
			if len(entries) != 1 {
				t.Fatalf("warn entries = %d, want 1", len(entries))
			}
			fields := entries[0].ContextMap()
			keys := make([]string, 0, len(fields))
			for k := range fields {
				keys = append(keys, k)
			}
			slices.Sort(keys)
			if !slices.Equal(keys, []string{"error", "request_id", "tenant_id"}) {
				t.Errorf("log keys = %v, want [error request_id tenant_id]", keys)
			}
			if fields["tenant_id"] != examSchoolA || fields["request_id"] != requestID {
				t.Errorf("fields = %v, want tenant_id=%q request_id=%q", fields, examSchoolA, requestID)
			}
			serialized, _ := json.Marshal(fields)
			line := entries[0].Message + " " + string(serialized)
			for _, pii := range []string{studentMine, studentSectioned, "Mathematics", "88", "sub-math"} {
				if strings.Contains(line, pii) {
					t.Errorf("warn log leaked %q: %s", pii, line)
				}
			}
		})
	}
}

// TestQA_Subj_PortalHTTPHandler_EndToEndWithAcademicClient exercises PortalHTTPHandler ->
// PortalService -> real academicclient.Client -> httptest academic /api/v1/internal/subjects with
// signed service-token verification, tenant isolation, and graceful 200 fallback when down.
func TestQA_Subj_PortalHTTPHandler_EndToEndWithAcademicClient(t *testing.T) {
	t.Parallel()

	type academicCall struct {
		tenant string
		ids    string
	}
	var (
		mu       sync.Mutex
		calls    []academicCall
		downMode bool
	)
	verifier := servicetokentest.ServiceVerifier("academic-service", "assessment-service")
	academicSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/internal/subjects" {
			http.NotFound(w, r)
			return
		}
		claims, err := verifier.Verify(r.Header.Get(servicetoken.Header))
		if err != nil {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		mu.Lock()
		calls = append(calls, academicCall{tenant: claims.TenantID, ids: r.URL.Query().Get("ids")})
		isDown := downMode
		mu.Unlock()

		if isDown {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		// Return only subjects belonging to the token's tenant.
		type row struct {
			ID   string `json:"id"`
			Code string `json:"code"`
			Name string `json:"name"`
		}
		bySchool := map[string]map[string]row{
			examSchoolA: {
				"sub-math": {ID: "sub-math", Code: "MATH-101", Name: "Mathematics"},
				"sub-sci":  {ID: "sub-sci", Code: "SCI-101", Name: "Science"},
			},
			examSchoolB: {
				"sub-math": {ID: "sub-math", Code: "MATH-B", Name: "School B Maths"},
			},
		}
		var data []row
		for _, id := range strings.Split(r.URL.Query().Get("ids"), ",") {
			if sub, ok := bySchool[claims.TenantID][id]; ok {
				data = append(data, sub)
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": data})
	}))
	t.Cleanup(academicSrv.Close)

	repo := newHomeworkFixtureRepo(t)
	seedExam(t, repo, examSchoolA, examPublished, domain.ExamStatusPublished, "2026-10-01", classMine)
	if err := repo.UpsertBatchExamResults(context.Background(), []*domain.ExamResult{{
		ID: "res-qa-e2e", SchoolID: examSchoolA, ExamID: examPublished, ExamScheduleID: "sch-" + examPublished + "-" + classMine,
		StudentID: studentMine, SubjectID: "sub-math", MarksObtained: 92, MaxMarks: 100, Percentage: 92, Grade: "A", GPAPoint: 4.0, IsPassed: true,
	}}); err != nil {
		t.Fatalf("seed result: %v", err)
	}

	client := academicclient.NewClient(academicSrv.URL, servicetokentest.ServiceSigner("assessment-service"),
		academicclient.WithRetryDelays(time.Millisecond))
	app := setupTestPortalAppWithLookup(t, repo, newMockAttendanceRepository(), newFakeMembersServer(t), client)

	routes := []struct {
		path string
		user string
		role string
	}{
		{"/api/v1/student/homework", userStudent, "STUDENT"},
		{"/api/v1/parent/children/" + studentMine + "/homework", userParent, "PARENT"},
		{"/api/v1/student/exams/" + examPublished + "/results", userStudent, "STUDENT"},
		{"/api/v1/parent/children/" + studentMine + "/exams/" + examPublished + "/results", userParent, "PARENT"},
		{"/api/v1/student/report-cards/" + examPublished, userStudent, "STUDENT"},
		{"/api/v1/parent/children/" + studentMine + "/report-cards/" + examPublished, userParent, "PARENT"},
	}

	// Academic up: 200 with batched lookup (1 call per request) and populated names.
	for _, rt := range routes {
		mu.Lock()
		calls = nil
		mu.Unlock()

		got := doPortal(t, app, portalReq{path: rt.path, user: rt.user, role: rt.role, tenant: examSchoolA})
		if got.status != 200 {
			t.Fatalf("%s status = %d, body %s", rt.path, got.status, got.body)
		}
		mu.Lock()
		gotCalls := slices.Clone(calls)
		mu.Unlock()
		if len(gotCalls) != 1 {
			t.Fatalf("%s academic calls = %d, want 1", rt.path, len(gotCalls))
		}
		if gotCalls[0].tenant != examSchoolA {
			t.Errorf("%s token tenant = %q, want %q", rt.path, gotCalls[0].tenant, examSchoolA)
		}
		for _, item := range subjectNamesIn(t, rt.path, got.env.Data) {
			if item.subjectID == "sub-math" && item.name != "Mathematics" {
				t.Errorf("%s sub-math name = %q, want Mathematics", rt.path, item.name)
			}
			if item.subjectID == "sub-sci" && item.name != "Science" {
				t.Errorf("%s sub-sci name = %q, want Science", rt.path, item.name)
			}
		}
	}

	// Academic down (503): 200 with data intact and empty subject names.
	mu.Lock()
	downMode = true
	mu.Unlock()
	for _, rt := range routes {
		got := doPortal(t, app, portalReq{path: rt.path, user: rt.user, role: rt.role, tenant: examSchoolA})
		if got.status != 200 {
			t.Fatalf("%s while academic down: status = %d, body %s", rt.path, got.status, got.body)
		}
		items := subjectNamesIn(t, rt.path, got.env.Data)
		if len(items) == 0 {
			t.Fatalf("%s while academic down: expected data rows", rt.path)
		}
		for _, item := range items {
			if item.name != "" {
				t.Errorf("%s while academic down: %s name = %q, want empty", rt.path, item.subjectID, item.name)
			}
		}
	}
}
