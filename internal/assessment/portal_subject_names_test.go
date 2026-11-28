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
	"github.com/ratanachh/skool-management/pkg/memberclient/memberclienttest"
	"github.com/ratanachh/skool-management/pkg/servicetoken"
	"github.com/ratanachh/skool-management/pkg/servicetoken/servicetokentest"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
)

// fakeSubjectLookup stands in for academic-service: it records every call and answers from names
// (or with err).
type fakeSubjectLookup struct {
	mu      sync.Mutex
	calls   [][]string
	tenants []string
	err     error
}

var subjectCatalog = map[string]academicclient.Subject{
	"sub-math": {Code: "MATH-101", Name: "Mathematics"},
	"sub-sci":  {Code: "SCI-101", Name: "Science"},
}

func (f *fakeSubjectLookup) SubjectNames(ctx context.Context, schoolID string, ids []string) (map[string]academicclient.Subject, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, slices.Clone(ids))
	f.tenants = append(f.tenants, schoolID)
	if f.err != nil {
		return nil, f.err
	}
	out := map[string]academicclient.Subject{}
	for _, id := range ids {
		if s, ok := subjectCatalog[id]; ok {
			out[id] = s
		}
	}
	return out, nil
}

// assertOneCall checks the lookup was made exactly once, for the tenant, with exactly the distinct ids.
func (f *fakeSubjectLookup) assertOneCall(t *testing.T, tenant string, wantIDs ...string) {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.calls) != 1 {
		t.Fatalf("lookup calls = %d (%v), want 1", len(f.calls), f.calls)
	}
	got := slices.Clone(f.calls[0])
	slices.Sort(got)
	want := slices.Clone(wantIDs)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("lookup ids = %v, want %v", got, want)
	}
	if f.tenants[0] != tenant {
		t.Errorf("lookup tenant = %q, want %q", f.tenants[0], tenant)
	}
}

func newPortalServiceWithLookup(repo domain.AssessmentRepository, lookup service.SubjectLookup) *service.PortalService {
	attendanceRepo := newMockAttendanceRepository()
	return service.NewPortalService(newAssessmentServiceForTest(repo, attendanceRepo), newAttendanceServiceForTest(attendanceRepo), lookup)
}

// newSubjectResultsRepo seeds a published exam of classMine with two unnamed results for
// studentMine, in two subjects, as the real repository stores them (subject_id only).
func newSubjectResultsRepo(t *testing.T) *mockAssessmentRepository {
	t.Helper()
	repo := newMockAssessmentRepository()
	seedExam(t, repo, examSchoolA, examPublished, domain.ExamStatusPublished, "2026-10-01", classMine)
	var results []*domain.ExamResult
	for _, subjectID := range []string{"sub-math", "sub-sci", "sub-unknown"} {
		results = append(results, &domain.ExamResult{
			ID: "res-" + subjectID, SchoolID: examSchoolA, ExamID: examPublished, ExamScheduleID: "sch-" + examPublished + "-" + subjectID,
			StudentID: studentMine, SubjectID: subjectID, MarksObtained: 70, MaxMarks: 100, Percentage: 70, Grade: "B", GPAPoint: 3, IsPassed: true,
		})
	}
	if err := repo.UpsertBatchExamResults(context.Background(), results); err != nil {
		t.Fatalf("seed results: %v", err)
	}
	return repo
}

func TestPortalService_SubjectNames(t *testing.T) {
	t.Parallel()
	lookupDown := errors.New("academic-service unavailable")

	tests := []struct {
		name      string
		lookupErr error
		wantNames map[string]string // subject_id -> name expected on the response
		wantCodes map[string]string // subject_id -> code expected on report cards
	}{
		{
			name:      "names filled from the lookup; unknown subjects stay blank",
			wantNames: map[string]string{"sub-math": "Mathematics", "sub-sci": "Science", "sub-unknown": ""},
			wantCodes: map[string]string{"sub-math": "MATH-101", "sub-sci": "SCI-101", "sub-unknown": ""},
		},
		{
			name:      "lookup fails: data still returned, names empty",
			lookupErr: lookupDown,
			wantNames: map[string]string{"sub-math": "", "sub-sci": "", "sub-unknown": ""},
			wantCodes: map[string]string{"sub-math": "", "sub-sci": "", "sub-unknown": ""},
		},
	}
	for _, tt := range tests {
		t.Run("homework/"+tt.name, func(t *testing.T) {
			t.Parallel()
			lookup := &fakeSubjectLookup{err: tt.lookupErr}
			items, err := newPortalServiceWithLookup(newHomeworkFixtureRepo(t), lookup).
				ListStudentHomework(context.Background(), examSchoolA, studentSectioned, classMine, hwSection, "")
			if err != nil {
				t.Fatalf("ListStudentHomework: %v", err)
			}
			if len(items) != 3 {
				t.Fatalf("items = %d, want 3", len(items))
			}
			for _, item := range items {
				if got := item.Assignment.SubjectName; got != tt.wantNames[item.Assignment.SubjectID] {
					t.Errorf("%s subject_name = %q, want %q", item.Assignment.ID, got, tt.wantNames[item.Assignment.SubjectID])
				}
			}
			// Class-wide and own-section math plus science: one call with the two distinct ids.
			lookup.assertOneCall(t, examSchoolA, "sub-math", "sub-sci")
		})
		t.Run("results/"+tt.name, func(t *testing.T) {
			t.Parallel()
			lookup := &fakeSubjectLookup{err: tt.lookupErr}
			results, err := newPortalServiceWithLookup(newSubjectResultsRepo(t), lookup).
				ListStudentExamResults(context.Background(), examSchoolA, examPublished, studentMine)
			if err != nil {
				t.Fatalf("ListStudentExamResults: %v", err)
			}
			if len(results) != 3 {
				t.Fatalf("results = %d, want 3", len(results))
			}
			for _, r := range results {
				if r.SubjectName != tt.wantNames[r.SubjectID] {
					t.Errorf("%s subject_name = %q, want %q", r.SubjectID, r.SubjectName, tt.wantNames[r.SubjectID])
				}
				if r.MarksObtained != 70 {
					t.Errorf("%s marks = %v, want 70", r.SubjectID, r.MarksObtained)
				}
			}
			lookup.assertOneCall(t, examSchoolA, "sub-math", "sub-sci", "sub-unknown")
		})
		t.Run("report card/"+tt.name, func(t *testing.T) {
			t.Parallel()
			lookup := &fakeSubjectLookup{err: tt.lookupErr}
			card, err := newPortalServiceWithLookup(newSubjectResultsRepo(t), lookup).
				GetStudentReportCard(context.Background(), examSchoolA, examPublished, studentMine)
			if err != nil {
				t.Fatalf("GetStudentReportCard: %v", err)
			}
			if len(card.Subjects) != 3 {
				t.Fatalf("subjects = %d, want 3", len(card.Subjects))
			}
			for _, s := range card.Subjects {
				if s.SubjectName != tt.wantNames[s.SubjectID] || s.SubjectCode != tt.wantCodes[s.SubjectID] {
					t.Errorf("%s = (%q, %q), want (%q, %q)", s.SubjectID, s.SubjectCode, s.SubjectName, tt.wantCodes[s.SubjectID], tt.wantNames[s.SubjectID])
				}
			}
			lookup.assertOneCall(t, examSchoolA, "sub-math", "sub-sci", "sub-unknown")
		})
	}
}

// No subjects to name means no call to academic-service.
func TestPortalService_SubjectNames_NoCallWithoutSubjects(t *testing.T) {
	t.Parallel()
	lookup := &fakeSubjectLookup{}
	svc := newPortalServiceWithLookup(newHomeworkFixtureRepo(t), lookup)
	items, err := svc.ListStudentHomework(context.Background(), examSchoolA, studentMine, "", "", "")
	if err != nil || len(items) != 0 {
		t.Fatalf("items = %v, err = %v", items, err)
	}
	items, err = svc.ListStudentHomework(context.Background(), examSchoolA, studentMine, "cls-empty", "", "")
	if err != nil || len(items) != 0 {
		t.Fatalf("items = %v, err = %v", items, err)
	}
	results, err := svc.ListStudentExamResults(context.Background(), examSchoolA, examPublished, "std-nobody")
	if err != nil || len(results) != 0 {
		t.Fatalf("results = %v, err = %v", results, err)
	}
	if len(lookup.calls) != 0 {
		t.Errorf("lookup calls = %d, want 0", len(lookup.calls))
	}
}

// A failed lookup logs one warning carrying the tenant, the request ID and the error, and nothing
// about the student: no names, marks or student IDs. Not parallel: it swaps the global logger.
func TestPortalService_SubjectNames_FailureLogsIDsOnly(t *testing.T) {
	core, logs := observer.New(zapcore.WarnLevel)
	previous := logger.Log
	logger.Log = zap.New(core)
	t.Cleanup(func() { logger.Log = previous })

	const requestID = "0b7c4c1e-8a4f-4d5e-9f3a-2c1d0e9b8a7f"
	lookup := &fakeSubjectLookup{err: errors.New("academic-service subjects endpoint returned status 503")}
	ctx := service.WithRequestID(context.Background(), requestID)
	if _, err := newPortalServiceWithLookup(newSubjectResultsRepo(t), lookup).ListStudentExamResults(ctx, examSchoolA, examPublished, studentMine); err != nil {
		t.Fatalf("ListStudentExamResults: %v", err)
	}

	entries := logs.All()
	if len(entries) != 1 {
		t.Fatalf("log entries = %d, want 1", len(entries))
	}
	fields := entries[0].ContextMap()
	if fields["tenant_id"] != examSchoolA || fields["request_id"] != requestID || fields["error"] == nil {
		t.Errorf("fields = %v, want tenant_id, request_id and error", fields)
	}
	keys := make([]string, 0, len(fields))
	for k := range fields {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	if !slices.Equal(keys, []string{"error", "request_id", "tenant_id"}) {
		t.Errorf("log keys = %v, want exactly error, request_id, tenant_id", keys)
	}
	line := entries[0].Message + " " + strings.Join(keys, " ")
	for _, v := range fields {
		line += " " + toString(v)
	}
	for _, leak := range []string{studentMine, "Mathematics", "70", "sub-math"} {
		if strings.Contains(line, leak) {
			t.Errorf("log line contains %q: %s", leak, line)
		}
	}
}

func toString(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func TestWithRequestID_DropsNonUUIDs(t *testing.T) {
	t.Parallel()
	for _, id := range []string{"", "not-a-uuid", "0b7c4c1e8a4f4d5e9f3a2c1d0e9b8a7f", strings.Repeat("a", 200)} {
		ctx := service.WithRequestID(context.Background(), id)
		if ctx != context.Background() {
			t.Errorf("WithRequestID(%q) kept a non-UUID", id)
		}
	}
}

// -------------------------------------------------------------
// Handler: subject names on the portal routes
// -------------------------------------------------------------

func TestPortalHTTPHandler_SubjectNames(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name      string
		lookupErr error
		wantName  string
	}{
		{name: "lookup up", wantName: "Mathematics"},
		{name: "lookup down", lookupErr: errors.New("breaker open"), wantName: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			for _, route := range []struct {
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
			} {
				repo := newHomeworkFixtureRepo(t)
				seedExam(t, repo, examSchoolA, examPublished, domain.ExamStatusPublished, "2026-10-01", classMine)
				if err := repo.UpsertBatchExamResults(context.Background(), []*domain.ExamResult{{
					ID: "res-1", SchoolID: examSchoolA, ExamID: examPublished, ExamScheduleID: "sch-" + examPublished + "-" + classMine,
					StudentID: studentMine, SubjectID: "sub-math", MarksObtained: 81, MaxMarks: 100, Percentage: 81, Grade: "A", GPAPoint: 3.7, IsPassed: true,
				}}); err != nil {
					t.Fatal(err)
				}
				lookup := &fakeSubjectLookup{err: tt.lookupErr}
				srv := newFakeMembersServer(t)
				app := setupTestPortalAppWithLookup(t, repo, newMockAttendanceRepository(), srv, lookup)

				got := doPortal(t, app, portalReq{path: route.path, user: route.user, role: route.role, tenant: examSchoolA})
				if got.status != 200 {
					t.Fatalf("%s: status = %d, body %s", route.path, got.status, got.body)
				}
				if len(lookup.calls) != 1 {
					t.Errorf("%s: lookup calls = %d, want 1", route.path, len(lookup.calls))
				}
				names := subjectNamesIn(t, route.path, got.env.Data)
				if len(names) == 0 {
					t.Fatalf("%s: no subjects in %s", route.path, got.body)
				}
				for _, n := range names {
					if strings.Contains(route.path, "homework") && n.subjectID == "sub-sci" {
						if want := map[bool]string{true: "Science", false: ""}[tt.lookupErr == nil]; n.name != want {
							t.Errorf("%s: sub-sci name = %q, want %q", route.path, n.name, want)
						}
						continue
					}
					if n.name != tt.wantName {
						t.Errorf("%s: %s name = %q, want %q", route.path, n.subjectID, n.name, tt.wantName)
					}
				}
			}
		})
	}
}

type subjectName struct{ subjectID, name string }

// subjectNamesIn pulls (subject_id, subject_name) out of a homework, results or report-card body.
func subjectNamesIn(t *testing.T, path string, data json.RawMessage) []subjectName {
	t.Helper()
	var out []subjectName
	switch {
	case strings.Contains(path, "homework"):
		var items []struct {
			Assignment struct {
				SubjectID   string `json:"subject_id"`
				SubjectName string `json:"subject_name"`
			} `json:"assignment"`
		}
		if err := json.Unmarshal(data, &items); err != nil {
			t.Fatal(err)
		}
		for _, it := range items {
			out = append(out, subjectName{it.Assignment.SubjectID, it.Assignment.SubjectName})
		}
	case strings.Contains(path, "results"):
		var items []struct {
			SubjectID   string `json:"subject_id"`
			SubjectName string `json:"subject_name"`
		}
		if err := json.Unmarshal(data, &items); err != nil {
			t.Fatal(err)
		}
		for _, it := range items {
			out = append(out, subjectName{it.SubjectID, it.SubjectName})
		}
	default:
		var card struct {
			Subjects []struct {
				SubjectID   string `json:"subject_id"`
				SubjectName string `json:"subject_name"`
			} `json:"subjects"`
		}
		if err := json.Unmarshal(data, &card); err != nil {
			t.Fatal(err)
		}
		for _, s := range card.Subjects {
			out = append(out, subjectName{s.SubjectID, s.SubjectName})
		}
	}
	return out
}

// The homework DTO's key set now includes subject_name, and nothing else changed.
func TestPortalHTTPHandler_Homework_KeySetWithSubjectName(t *testing.T) {
	t.Parallel()
	srv := newFakeMembersServer(t)
	app := setupTestPortalAppWithLookup(t, newHomeworkFixtureRepo(t), newMockAttendanceRepository(), srv, &fakeSubjectLookup{})
	got := doPortal(t, app, portalReq{path: "/api/v1/student/homework", user: userStudent, role: "STUDENT"})
	if got.status != 200 {
		t.Fatalf("status = %d; body %s", got.status, got.body)
	}
	var items []map[string]any
	if err := json.Unmarshal(got.env.Data, &items); err != nil {
		t.Fatal(err)
	}
	if len(items) == 0 {
		t.Fatal("no homework items")
	}
	for _, it := range items {
		assignment, _ := it["assignment"].(map[string]any)
		assertKeySet(t, assignment, []string{"due_date", "id", "status", "subject_id", "subject_name", "title"})
	}
}

// A school B caller never gets school A's names: the lookup is asked with the caller's tenant.
func TestPortalHTTPHandler_SubjectNames_UseCallerTenant(t *testing.T) {
	t.Parallel()
	repo := newHomeworkFixtureRepo(t)
	lookup := &fakeSubjectLookup{}
	app := setupTestPortalAppWithLookup(t, repo, newMockAttendanceRepository(), newFakeMembersServer(t), lookup)
	got := doPortal(t, app, portalReq{path: "/api/v1/student/homework", user: userStudentB, role: "STUDENT", tenant: examSchoolB})
	if got.status != 200 {
		t.Fatalf("status = %d; body %s", got.status, got.body)
	}
	for _, tenant := range lookup.tenants {
		if tenant != examSchoolB {
			t.Errorf("lookup tenant = %q, want %q", tenant, examSchoolB)
		}
	}
}

func newFakeMembersServer(t *testing.T) string {
	t.Helper()
	return memberclienttest.NewServer(t, newFakeMembers().serve).URL
}

// renamableSubjectLookup changes subject names on the fly and records every call, proving no cache is kept.
type renamableSubjectLookup struct {
	mu      sync.Mutex
	catalog map[string]academicclient.Subject
	calls   int
}

func (q *renamableSubjectLookup) SubjectNames(ctx context.Context, schoolID string, ids []string) (map[string]academicclient.Subject, error) {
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

func (q *renamableSubjectLookup) setName(id string, name string) {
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

// TestPortalService_SubjectNames_NoCacheOnRepeatedCalls checks C-03: homework, exam results and report
// cards never cache subject names across requests.
func TestPortalService_SubjectNames_NoCacheOnRepeatedCalls(t *testing.T) {
	t.Parallel()
	lookup := &renamableSubjectLookup{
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

// TestPortalService_SubjectNames_FailureLogsOnceWithoutPIIOnAllEndpoints verifies that homework, exam
// results, and report cards each emit exactly one warn log with tenant_id, request_id, and error
// (no student ID, marks, or subject names) when the subject lookup fails. Not parallel (global logger).
func TestPortalService_SubjectNames_FailureLogsOnceWithoutPIIOnAllEndpoints(t *testing.T) {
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

// TestPortalHTTPHandler_SubjectNames_EndToEndWithAcademicClient exercises PortalHTTPHandler ->
// PortalService -> real academicclient.Client -> httptest academic /api/v1/internal/subjects with
// signed service-token verification, tenant isolation, and graceful 200 fallback when down.
func TestPortalHTTPHandler_SubjectNames_EndToEndWithAcademicClient(t *testing.T) {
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
