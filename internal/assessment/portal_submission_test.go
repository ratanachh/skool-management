package assessment_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/internal/assessment/domain"
	"github.com/ratanachh/skool-management/internal/assessment/service"
)

// QA-INC1-30-01 and FU-W4-18: the Student Portal submission routes.

func TestAssignment_IsVisibleToStudent(t *testing.T) {
	t.Parallel()
	pub := domain.AssignmentStatusPublished
	tests := []struct {
		name      string
		asgn      *domain.Assignment
		classID   string
		sectionID string
		want      bool
	}{
		{name: "published class-wide", asgn: &domain.Assignment{ClassID: "c1", Status: pub}, classID: "c1", sectionID: "s1", want: true},
		{name: "published own section", asgn: &domain.Assignment{ClassID: "c1", SectionID: "s1", Status: pub}, classID: "c1", sectionID: "s1", want: true},
		{name: "published other section", asgn: &domain.Assignment{ClassID: "c1", SectionID: "s2", Status: pub}, classID: "c1", sectionID: "s1"},
		{name: "sectioned assignment, student without section", asgn: &domain.Assignment{ClassID: "c1", SectionID: "s1", Status: pub}, classID: "c1"},
		{name: "published other class", asgn: &domain.Assignment{ClassID: "c2", Status: pub}, classID: "c1", sectionID: "s1"},
		{name: "draft", asgn: &domain.Assignment{ClassID: "c1", Status: domain.AssignmentStatusDraft}, classID: "c1"},
		{name: "closed", asgn: &domain.Assignment{ClassID: "c1", Status: domain.AssignmentStatusClosed}, classID: "c1"},
		{name: "student without class", asgn: &domain.Assignment{ClassID: "", Status: pub}, classID: ""},
		{name: "nil assignment", asgn: nil, classID: "c1"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := tt.asgn.IsVisibleToStudent(tt.classID, tt.sectionID); got != tt.want {
				t.Errorf("IsVisibleToStudent(%q, %q) = %v, want %v", tt.classID, tt.sectionID, got, tt.want)
			}
		})
	}
}

func TestNewPortalSubmission_AllowListedKeys(t *testing.T) {
	t.Parallel()
	marks := 18.0
	graded := time.Date(2026, 12, 2, 9, 0, 0, 0, time.UTC)
	view := domain.NewPortalSubmission(&domain.AssignmentSubmission{
		ID: "sub-1", SchoolID: "school-1", AssignmentID: "asgn-1", AssignmentTitle: "Secret title",
		StudentID: "std-1", StudentName: "Student Name", SubmittedAt: graded, SubmissionText: "answer",
		SubmissionFileURL: "https://files.example/a", Status: domain.SubmissionStatusGraded,
		MarksObtained: &marks, MaxMarks: 20, Feedback: "Good", GradedBy: "stf-1", GradedAt: &graded,
		CreatedAt: graded, UpdatedAt: graded,
	})
	raw, err := json.Marshal(view)
	if err != nil {
		t.Fatal(err)
	}
	var obj map[string]any
	if err := json.Unmarshal(raw, &obj); err != nil {
		t.Fatal(err)
	}
	assertKeySet(t, obj, portalSubmissionKeys)
}

var portalSubmissionKeys = []string{
	"assignment_id", "feedback", "graded_at", "marks_obtained", "max_marks", "status",
	"submission_file_url", "submission_text", "submitted_at",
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

func countStudentSubmissions(t *testing.T, repo *mockAssessmentRepository, schoolID string, studentID string) int {
	t.Helper()
	subs, err := repo.ListSubmissionsByStudent(context.Background(), schoolID, studentID)
	if err != nil {
		t.Fatal(err)
	}
	return len(subs)
}

func TestPortalHTTPHandler_SubmitMyHomework(t *testing.T) {
	t.Parallel()
	valid := `{"submission_text":"my homework"}`
	tests := []struct {
		name       string
		req        submissionReq
		wantStatus int
		// student whose submission count must change by wantWritten
		countSchool  string
		countStudent string
		wantWritten  int
	}{
		{name: "own class PUBLISHED class-wide", req: submissionReq{path: submitPath(hwScience), user: userStudent, body: valid}, wantStatus: 201, countSchool: examSchoolA, countStudent: studentMine, wantWritten: 1},
		{name: "own section PUBLISHED", req: submissionReq{path: submitPath(hwOwnSection), user: userSectioned, body: valid}, wantStatus: 201, countSchool: examSchoolA, countStudent: studentSectioned, wantWritten: 1},
		{name: "file only is a valid payload", req: submissionReq{path: submitPath(hwScience), user: userSectioned, body: `{"submission_file_url":"https://files.example/hw.pdf"}`}, wantStatus: 201, countSchool: examSchoolA, countStudent: studentSectioned, wantWritten: 1},
		{name: "other class", req: submissionReq{path: submitPath(hwOtherClass), user: userStudent, body: valid}, wantStatus: 404, countSchool: examSchoolA, countStudent: studentMine},
		{name: "other section", req: submissionReq{path: submitPath(hwOtherSectionID), user: userSectioned, body: valid}, wantStatus: 404, countSchool: examSchoolA, countStudent: studentSectioned},
		{name: "sectioned assignment, student without section", req: submissionReq{path: submitPath(hwOwnSection), user: userStudent, body: valid}, wantStatus: 404, countSchool: examSchoolA, countStudent: studentMine},
		{name: "DRAFT", req: submissionReq{path: submitPath(hwDraft), user: userStudent, body: valid}, wantStatus: 404, countSchool: examSchoolA, countStudent: studentMine},
		{name: "CLOSED", req: submissionReq{path: submitPath(hwClosed), user: userStudent, body: valid}, wantStatus: 404, countSchool: examSchoolA, countStudent: studentMine},
		{name: "cross-school assignment", req: submissionReq{path: submitPath(hwOtherSchool), user: userStudent, body: valid}, wantStatus: 404, countSchool: examSchoolA, countStudent: studentMine},
		{name: "cross-school caller", req: submissionReq{path: submitPath(hwClassWide), user: userStudentB, tenant: examSchoolB, body: valid}, wantStatus: 404, countSchool: examSchoolB, countStudent: studentMine},
		{name: "guessed assignment ID", req: submissionReq{path: submitPath("asgn-guessed"), user: userStudent, body: valid}, wantStatus: 404, countSchool: examSchoolA, countStudent: studentMine},
		{name: "student without class", req: submissionReq{path: submitPath(hwClassWide), user: "kc-student-no-class", body: valid}, wantStatus: 404, countSchool: examSchoolA, countStudent: "std-no-class"},
		{name: "malformed JSON", req: submissionReq{path: submitPath(hwClassWide), user: userStudent, body: `{"submission_text":`}, wantStatus: 400, countSchool: examSchoolA, countStudent: studentMine},
		{name: "empty payload", req: submissionReq{path: submitPath(hwClassWide), user: userStudent, body: `{"submission_text":"  "}`}, wantStatus: 400, countSchool: examSchoolA, countStudent: studentMine},
		{name: "unlinked caller", req: submissionReq{path: submitPath(hwClassWide), user: "kc-unknown", body: valid}, wantStatus: 403, countSchool: examSchoolA, countStudent: studentMine},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			repo := newHomeworkFixtureRepo(t)
			app, _ := newHomeworkPortalApp(t, repo)
			before := countStudentSubmissions(t, repo, tt.countSchool, tt.countStudent)
			tt.req.method = http.MethodPost
			got := doSubmissionRequest(t, app, tt.req)
			if got.status != tt.wantStatus {
				t.Fatalf("status = %d, want %d; body %s", got.status, tt.wantStatus, got.body)
			}
			if after := countStudentSubmissions(t, repo, tt.countSchool, tt.countStudent); after-before != tt.wantWritten {
				t.Errorf("submissions written = %d, want %d", after-before, tt.wantWritten)
			}
			if tt.wantStatus != 201 {
				if len(got.env.Data) != 0 && string(got.env.Data) != "null" {
					t.Errorf("error response carried data: %s", got.body)
				}
				for _, leak := range []string{"Title ", "secret"} {
					if strings.Contains(got.body, leak) {
						t.Errorf("error response leaked %q: %s", leak, got.body)
					}
				}
				return
			}
			var obj map[string]any
			if err := json.Unmarshal(got.env.Data, &obj); err != nil {
				t.Fatalf("decode: %v; body %s", err, got.body)
			}
			for key := range obj {
				if !slices.Contains(portalSubmissionKeys, key) {
					t.Errorf("unexpected key %q in %s", key, got.body)
				}
			}
			if obj["status"] != string(domain.SubmissionStatusSubmitted) {
				t.Errorf("status field = %v, want SUBMITTED", obj["status"])
			}
		})
	}
}

func TestPortalHTTPHandler_SubmitMyHomework_ResubmissionReturnsStoredRow(t *testing.T) {
	t.Parallel()
	repo := newHomeworkFixtureRepo(t)
	app, _ := newHomeworkPortalApp(t, repo)
	for i, text := range []string{"first", "second"} {
		got := doSubmissionRequest(t, app, submissionReq{method: http.MethodPost, path: submitPath(hwScience), user: userStudent, body: `{"submission_text":"` + text + `"}`})
		if got.status != 201 {
			t.Fatalf("submit #%d: status %d; body %s", i+1, got.status, got.body)
		}
	}
	got := doSubmissionRequest(t, app, submissionReq{method: http.MethodGet, path: "/api/v1/student/homework/" + hwScience + "/submission", user: userStudent})
	if got.status != 200 || !strings.Contains(got.body, "second") {
		t.Errorf("GET after resubmit = %d %s, want 200 with the latest text", got.status, got.body)
	}
}

func TestPortalHTTPHandler_GetMySubmission(t *testing.T) {
	t.Parallel()
	app, _ := newHomeworkPortalApp(t, newHomeworkFixtureRepo(t))
	path := func(id string) string { return "/api/v1/student/homework/" + id + "/submission" }
	tests := []struct {
		name       string
		req        submissionReq
		wantStatus int
	}{
		{name: "own submission", req: submissionReq{path: path(hwClassWide), user: userStudent}, wantStatus: 200},
		{name: "no submission", req: submissionReq{path: path(hwScience), user: userStudent}, wantStatus: 404},
		{name: "another student's submission", req: submissionReq{path: path(hwScience), user: userSectioned}, wantStatus: 404},
		{name: "same student ID in another school", req: submissionReq{path: path(hwClassWide), user: userStudentB, tenant: examSchoolB}, wantStatus: 404},
		{name: "guessed assignment ID", req: submissionReq{path: path("asgn-guessed"), user: userStudent}, wantStatus: 404},
		{name: "unlinked caller", req: submissionReq{path: path(hwClassWide), user: "kc-unknown"}, wantStatus: 403},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			tt.req.method = http.MethodGet
			got := doSubmissionRequest(t, app, tt.req)
			if got.status != tt.wantStatus {
				t.Fatalf("status = %d, want %d; body %s", got.status, tt.wantStatus, got.body)
			}
			if tt.wantStatus != 200 {
				return
			}
			var obj map[string]any
			if err := json.Unmarshal(got.env.Data, &obj); err != nil {
				t.Fatal(err)
			}
			// The fixture submission is graded and has every optional field set.
			assertKeySet(t, obj, portalSubmissionKeys)
			for _, leak := range []string{"sub-mine", examSchoolA, "stf-1", studentMine, "Title "} {
				if strings.Contains(got.body, leak) {
					t.Errorf("response contains %q: %s", leak, got.body)
				}
			}
		})
	}
}

// failingSubmissionRepo makes the repository calls behind the submission routes fail.
type failingSubmissionRepo struct {
	*mockAssessmentRepository
}

var errSubmissionRepoDown = errors.New("db down: pq secret detail")

func (f *failingSubmissionRepo) GetAssignment(ctx context.Context, schoolID string, id string) (*domain.Assignment, error) {
	return nil, errSubmissionRepoDown
}

func (f *failingSubmissionRepo) GetSubmissionByStudent(ctx context.Context, schoolID string, assignmentID string, studentID string) (*domain.AssignmentSubmission, error) {
	return nil, errSubmissionRepoDown
}

func TestPortalHTTPHandler_Submission_RepositoryFailureIs500(t *testing.T) {
	t.Parallel()
	app, _ := newHomeworkPortalApp(t, &failingSubmissionRepo{newHomeworkFixtureRepo(t)})
	for _, r := range []submissionReq{
		{method: http.MethodGet, path: "/api/v1/student/homework/" + hwClassWide + "/submission", user: userStudent},
		{method: http.MethodPost, path: submitPath(hwClassWide), user: userStudent, body: `{"submission_text":"x"}`},
	} {
		got := doSubmissionRequest(t, app, r)
		if got.status != 500 {
			t.Errorf("%s: status = %d, want 500; body %s", r.method, got.status, got.body)
		}
		if strings.Contains(got.body, "secret") || strings.Contains(got.body, "db down") {
			t.Errorf("%s: internal error leaked: %s", r.method, got.body)
		}
	}
}

func TestPortalHTTPHandler_Submit_MemberServiceDownIs503(t *testing.T) {
	t.Parallel()
	repo := newHomeworkFixtureRepo(t)
	app, members := newHomeworkPortalApp(t, repo)
	members.studentErr = http.StatusServiceUnavailable
	got := doSubmissionRequest(t, app, submissionReq{method: http.MethodPost, path: submitPath(hwClassWide), user: userStudent, body: `{"submission_text":"x"}`})
	if got.status != 503 {
		t.Errorf("status = %d, want 503; body %s", got.status, got.body)
	}
	if n := countStudentSubmissions(t, repo, examSchoolA, studentMine); n != 1 {
		t.Errorf("submissions = %d, want the 1 seeded", n)
	}
}

func TestPortalService_SubmitStudentHomework(t *testing.T) {
	t.Parallel()
	dto := service.SubmitAssignmentDTO{StudentID: "std-spoofed", SubmissionText: "answer"}
	tests := []struct {
		name      string
		studentID string
		classID   string
		sectionID string
		id        string
		dto       service.SubmitAssignmentDTO
		wantErr   error
	}{
		{name: "own class", studentID: studentMine, classID: classMine, id: hwScience, dto: dto},
		{name: "own section", studentID: studentMine, classID: classMine, sectionID: hwSection, id: hwOwnSection, dto: dto},
		{name: "other section", studentID: studentMine, classID: classMine, sectionID: hwSection, id: hwOtherSectionID, dto: dto, wantErr: domain.ErrAssignmentNotFound},
		{name: "other class", studentID: studentMine, classID: classMine, id: hwOtherClass, dto: dto, wantErr: domain.ErrAssignmentNotFound},
		{name: "draft", studentID: studentMine, classID: classMine, id: hwDraft, dto: dto, wantErr: domain.ErrAssignmentNotFound},
		{name: "other school", studentID: studentMine, classID: classMine, id: hwOtherSchool, dto: dto, wantErr: domain.ErrAssignmentNotFound},
		{name: "no class", studentID: studentMine, id: hwClassWide, dto: dto, wantErr: domain.ErrAssignmentNotFound},
		{name: "empty assignment ID", studentID: studentMine, classID: classMine, dto: dto, wantErr: domain.ErrAssignmentNotFound},
		{name: "empty payload", studentID: studentMine, classID: classMine, id: hwScience, wantErr: domain.ErrEmptySubmission},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			repo := newHomeworkFixtureRepo(t)
			svc := newPortalServiceForHomeworkTest(repo)
			before := countStudentSubmissions(t, repo, examSchoolA, tt.studentID)
			got, err := svc.SubmitStudentHomework(context.Background(), examSchoolA, tt.studentID, tt.classID, tt.sectionID, tt.id, tt.dto)
			after := countStudentSubmissions(t, repo, examSchoolA, tt.studentID)
			if tt.wantErr != nil {
				if !errors.Is(err, tt.wantErr) {
					t.Fatalf("err = %v, want %v", err, tt.wantErr)
				}
				if after != before {
					t.Errorf("rejected submission wrote rows: %d -> %d", before, after)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got.AssignmentID != tt.id || got.SubmissionText != "answer" {
				t.Errorf("view = %+v", got)
			}
			if after != before+1 {
				t.Errorf("submissions %d -> %d, want one more", before, after)
			}
			if _, err := repo.GetSubmissionByStudent(context.Background(), examSchoolA, tt.id, "std-spoofed"); !errors.Is(err, domain.ErrSubmissionNotFound) {
				t.Errorf("spoofed student_id was stored: %v", err)
			}
		})
	}
}

// seedPriorSubmission stores an earlier submission of studentMine to hwScience with the given
// status. A GRADED row carries a grade, as after a teacher's GradeSubmission.
func seedPriorSubmission(repo *mockAssessmentRepository, status domain.SubmissionStatus) {
	sub := &domain.AssignmentSubmission{
		ID: "sub-prior", SchoolID: examSchoolA, AssignmentID: hwScience, StudentID: studentMine,
		SubmittedAt: time.Now().Add(-time.Hour), SubmissionText: "first answer", Status: status,
	}
	if status == domain.SubmissionStatusGraded {
		marks := 17.5
		gradedAt := time.Now().Add(-time.Minute)
		sub.MarksObtained, sub.Feedback, sub.GradedBy, sub.GradedAt = &marks, "well done", "tch-1", &gradedAt
	}
	repo.mu.Lock()
	repo.submissions[sub.ID] = sub
	repo.mu.Unlock()
}

func storedPrior(t *testing.T, repo *mockAssessmentRepository) *domain.AssignmentSubmission {
	t.Helper()
	sub, err := repo.GetSubmissionByStudent(context.Background(), examSchoolA, hwScience, studentMine)
	if err != nil {
		t.Fatal(err)
	}
	return sub
}

// FU-W7-1: a GRADED submission cannot be resubmitted. Anything earlier can.
func TestPortalService_SubmitStudentHomework_GradedGuard(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		prior    domain.SubmissionStatus
		wantErr  error
		wantText string
	}{
		{name: "graded answers already graded", prior: domain.SubmissionStatusGraded, wantErr: domain.ErrSubmissionAlreadyGraded, wantText: "first answer"},
		{name: "submitted resubmits", prior: domain.SubmissionStatusSubmitted, wantText: "second answer"},
		{name: "late resubmits", prior: domain.SubmissionStatusLate, wantText: "second answer"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			repo := newHomeworkFixtureRepo(t)
			seedPriorSubmission(repo, tt.prior)
			svc := newPortalServiceForHomeworkTest(repo)
			_, err := svc.SubmitStudentHomework(context.Background(), examSchoolA, studentMine, classMine, "", hwScience, service.SubmitAssignmentDTO{SubmissionText: "second answer"})
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("err = %v, want %v", err, tt.wantErr)
			}
			got := storedPrior(t, repo)
			if got.SubmissionText != tt.wantText {
				t.Errorf("stored text = %q, want %q", got.SubmissionText, tt.wantText)
			}
			if tt.wantErr == nil {
				return
			}
			if got.Status != domain.SubmissionStatusGraded || got.MarksObtained == nil || *got.MarksObtained != 17.5 || got.Feedback != "well done" || got.GradedAt == nil {
				t.Errorf("grade changed by a rejected resubmission: %+v", got)
			}
		})
	}
}

func TestPortalHTTPHandler_SubmitMyHomework_GradedIs409(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name       string
		prior      domain.SubmissionStatus
		wantStatus int
	}{
		{name: "graded", prior: domain.SubmissionStatusGraded, wantStatus: http.StatusConflict},
		{name: "submitted", prior: domain.SubmissionStatusSubmitted, wantStatus: http.StatusCreated},
		{name: "late", prior: domain.SubmissionStatusLate, wantStatus: http.StatusCreated},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			repo := newHomeworkFixtureRepo(t)
			seedPriorSubmission(repo, tt.prior)
			app, _ := newHomeworkPortalApp(t, repo)
			before := countStudentSubmissions(t, repo, examSchoolA, studentMine)
			got := doSubmissionRequest(t, app, submissionReq{method: http.MethodPost, path: submitPath(hwScience), user: userStudent, body: `{"submission_text":"second answer"}`})
			if got.status != tt.wantStatus {
				t.Fatalf("status = %d, want %d; body %s", got.status, tt.wantStatus, got.body)
			}
			if tt.wantStatus != http.StatusConflict {
				return
			}
			if got.env.Success || !strings.Contains(got.body, "already been graded") {
				t.Errorf("409 body must carry the domain message: %s", got.body)
			}
			if len(got.env.Data) != 0 && string(got.env.Data) != "null" {
				t.Errorf("409 response carried data: %s", got.body)
			}
			if after := countStudentSubmissions(t, repo, examSchoolA, studentMine); after != before {
				t.Errorf("rejected resubmission wrote rows: %d -> %d", before, after)
			}
			if s := storedPrior(t, repo); s.SubmissionText != "first answer" || s.Status != domain.SubmissionStatusGraded {
				t.Errorf("graded row changed: %+v", s)
			}
		})
	}
}

func TestHandInRefusesLinksThatAreNotPlainHTTPS(t *testing.T) {
	t.Parallel()
	for _, link := range []string{"http://e.example", "HTTPS://e.example", "//e.example", "javascript:alert(1)", "data:text/html,x", "https://a@e.example", `https://e.example\\@x`, " https://e.example", `https://e.example\n`} {
		repo := newHomeworkFixtureRepo(t)
		app, _ := newHomeworkPortalApp(t, repo)
		before := countStudentSubmissions(t, repo, examSchoolA, studentMine)
		got := doSubmissionRequest(t, app, submissionReq{method: http.MethodPost, path: submitPath(hwScience), user: userStudent,
			body: `{"submission_text":"answer","submission_file_url":"` + link + `"}`})
		if got.status != http.StatusBadRequest || !strings.Contains(got.body, domain.ErrInvalidSubmissionLink.Error()) {
			t.Errorf("link %s: %d %s, want 400", link, got.status, got.body)
		}
		if n := countStudentSubmissions(t, repo, examSchoolA, studentMine); n != before {
			t.Errorf("link %s: %d rows written", link, n-before)
		}
	}
}

func TestHandInIgnoresIdentityAndStatusInTheBody(t *testing.T) {
	t.Parallel()
	repo := newHomeworkFixtureRepo(t)
	app, _ := newHomeworkPortalApp(t, repo)
	seeded := map[string]bool{}
	for id := range repo.submissions {
		seeded[id] = true
	}
	got := doSubmissionRequest(t, app, submissionReq{method: http.MethodPost, path: submitPath(hwScience), user: userStudent,
		body: `{"submission_text":"answer","student_id":"other","school_id":"other","status":"GRADED","marks_obtained":20}`})
	if got.status != http.StatusCreated {
		t.Fatalf("status %d %s", got.status, got.body)
	}
	for id, s := range repo.submissions {
		if seeded[id] {
			continue
		}
		if s.AssignmentID != hwScience || (s.StudentID != studentMine || s.SchoolID != examSchoolA || s.Status != domain.SubmissionStatusSubmitted || s.MarksObtained != nil) {
			t.Errorf("stored %+v", s)
		}
	}
}

func TestHandInRefusalsAreIdenticalForEveryForeignHomework(t *testing.T) {
	t.Parallel()
	repo := newHomeworkFixtureRepo(t)
	app, _ := newHomeworkPortalApp(t, repo)
	first := ""
	for _, id := range []string{hwOtherClass, hwOtherSectionID, hwOtherSchool, hwDraft, hwClosed, "unknown"} {
		got := doSubmissionRequest(t, app, submissionReq{method: http.MethodPost, path: submitPath(id), user: userStudent, body: `{"submission_text":"x"}`})
		if first == "" {
			first = got.body
		}
		if got.status != http.StatusNotFound || got.body != first {
			t.Errorf("%s: %d %s, want 404 %s", id, got.status, got.body, first)
		}
	}
}

func TestHandInAPIIsForStudentsOnly(t *testing.T) {
	t.Parallel()
	for user, role := range map[string]string{userTeacher: "TEACHER", userParent: "PARENT", userAdmin: "SCHOOL_ADMIN"} {
		repo := newHomeworkFixtureRepo(t)
		app, _ := newHomeworkPortalApp(t, repo)
		before := len(repo.submissions)
		req := httptest.NewRequest(http.MethodPost, submitPath(hwScience), strings.NewReader(`{"submission_text":"x"}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-User-ID", user)
		req.Header.Set("X-User-Role", role)
		resp, err := app.Test(req, 10000)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusForbidden || len(repo.submissions) != before {
			t.Errorf("%s: status %d, rows written %d", role, resp.StatusCode, len(repo.submissions)-before)
		}
	}
}
