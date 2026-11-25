package assessment_test

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/ratanachh/skool-management/internal/assessment/domain"
	"github.com/ratanachh/skool-management/internal/assessment/service"
	"github.com/ratanachh/skool-management/pkg/academicclient"
	"github.com/ratanachh/skool-management/pkg/logger"
	"github.com/ratanachh/skool-management/pkg/memberclient/memberclienttest"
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
