package assessment_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"

	"github.com/ratanachh/skool-management/internal/assessment/domain"
	"github.com/ratanachh/skool-management/internal/assessment/service"
	"github.com/ratanachh/skool-management/pkg/memberclient"
)

// -------------------------------------------------------------
// Mock repository: portal homework query (FU-W4-10)
// -------------------------------------------------------------

func (m *mockAssessmentRepository) ListPublishedAssignmentsForStudent(ctx context.Context, schoolID string, classID string, sectionID string, subjectID string) ([]*domain.Assignment, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	list := make([]*domain.Assignment, 0)
	for _, a := range m.assignments {
		if a.SchoolID != schoolID || a.ClassID != classID || a.Status != domain.AssignmentStatusPublished {
			continue
		}
		if a.SectionID != "" && a.SectionID != sectionID {
			continue
		}
		if subjectID != "" && a.SubjectID != subjectID {
			continue
		}
		copyA := *a
		list = append(list, &copyA)
	}
	sort.Slice(list, func(i int, j int) bool {
		if !list[i].DueDate.Equal(list[j].DueDate) {
			return list[i].DueDate.Before(list[j].DueDate)
		}
		return list[i].ID < list[j].ID
	})
	return list, nil
}

// leakyAssignmentRepo ignores every filter, standing in for a repository regression.
type leakyAssignmentRepo struct {
	*mockAssessmentRepository
}

func (l *leakyAssignmentRepo) ListPublishedAssignmentsForStudent(ctx context.Context, schoolID string, classID string, sectionID string, subjectID string) ([]*domain.Assignment, error) {
	return l.ListAssignments(ctx, "", "", "", "", "")
}

// failingAssignmentRepo fails the homework query.
type failingAssignmentRepo struct {
	*mockAssessmentRepository
	err error
}

func (f *failingAssignmentRepo) ListPublishedAssignmentsForStudent(ctx context.Context, schoolID string, classID string, sectionID string, subjectID string) ([]*domain.Assignment, error) {
	return nil, f.err
}

// -------------------------------------------------------------
// Fixture
// -------------------------------------------------------------

const (
	hwSection      = "sec-a"
	hwOtherSection = "sec-b"

	hwClassWide      = "asgn-class-wide"
	hwOwnSection     = "asgn-own-section"
	hwOtherSectionID = "asgn-other-section"
	hwDraft          = "asgn-draft"
	hwClosed         = "asgn-closed"
	hwOtherClass     = "asgn-other-class"
	hwOtherSchool    = "asgn-other-school"
	hwScience        = "asgn-science"

	studentSectioned = "std-sectioned"
	userSectioned    = "kc-student-sectioned"
)

func seedAssignment(t *testing.T, repo *mockAssessmentRepository, schoolID string, id string, classID string, sectionID string, subjectID string, status domain.AssignmentStatus, due time.Time) {
	t.Helper()
	err := repo.CreateAssignment(context.Background(), &domain.Assignment{
		ID: id, SchoolID: schoolID, ClassID: classID, SectionID: sectionID, SubjectID: subjectID,
		TeacherID: "stf-1", Title: "Title " + id, Description: "secret description", DueDate: due,
		MaxMarks: 50, AttachmentURL: "https://files.example/secret", Status: status,
	})
	if err != nil {
		t.Fatalf("seed assignment %s: %v", id, err)
	}
}

func newHomeworkFixtureRepo(t *testing.T) *mockAssessmentRepository {
	t.Helper()
	repo := newMockAssessmentRepository()
	// Due dates stay in the future so submitting stays allowed whenever the test runs.
	base := time.Now().UTC().Truncate(time.Hour).Add(24 * time.Hour)
	pub := domain.AssignmentStatusPublished
	seedAssignment(t, repo, examSchoolA, hwClassWide, classMine, "", "sub-math", pub, base)
	seedAssignment(t, repo, examSchoolA, hwOwnSection, classMine, hwSection, "sub-math", pub, base.Add(24*time.Hour))
	seedAssignment(t, repo, examSchoolA, hwOtherSectionID, classMine, hwOtherSection, "sub-math", pub, base.Add(48*time.Hour))
	seedAssignment(t, repo, examSchoolA, hwScience, classMine, "", "sub-sci", pub, base.Add(72*time.Hour))
	seedAssignment(t, repo, examSchoolA, hwDraft, classMine, "", "sub-math", domain.AssignmentStatusDraft, base)
	seedAssignment(t, repo, examSchoolA, hwClosed, classMine, "", "sub-math", domain.AssignmentStatusClosed, base)
	seedAssignment(t, repo, examSchoolA, hwOtherClass, classOther, "", "sub-math", pub, base)
	seedAssignment(t, repo, examSchoolB, hwOtherSchool, classMine, "", "sub-math", pub, base)

	marks := 42.0
	graded := base.Add(time.Hour)
	subs := []*domain.AssignmentSubmission{
		{ID: "sub-mine", SchoolID: examSchoolA, AssignmentID: hwClassWide, StudentID: studentMine, SubmittedAt: base,
			Status: domain.SubmissionStatusGraded, MarksObtained: &marks, MaxMarks: 50, Feedback: "Well done",
			GradedBy: "stf-1", GradedAt: &graded, SubmissionText: "my answer", SubmissionFileURL: "https://files.example/mine"},
		// Another student's submission to the same assignment must never be attached.
		{ID: "sub-other", SchoolID: examSchoolA, AssignmentID: hwScience, StudentID: studentOtherFamily, SubmittedAt: base,
			Status: domain.SubmissionStatusSubmitted},
	}
	for _, sub := range subs {
		if err := repo.SubmitAssignment(context.Background(), sub); err != nil {
			t.Fatalf("seed submission %s: %v", sub.ID, err)
		}
	}
	return repo
}

func homeworkIDs(items []domain.PortalHomeworkItem) []string {
	ids := make([]string, 0, len(items))
	for _, it := range items {
		ids = append(ids, it.Assignment.ID)
	}
	return ids
}

func equalIDs(got []string, want []string) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range got {
		if got[i] != want[i] {
			return false
		}
	}
	return true
}

// -------------------------------------------------------------
// Domain
// -------------------------------------------------------------

func TestAssignment_IsPublished(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		a    *domain.Assignment
		want bool
	}{
		{name: "published", a: &domain.Assignment{Status: domain.AssignmentStatusPublished}, want: true},
		{name: "draft", a: &domain.Assignment{Status: domain.AssignmentStatusDraft}, want: false},
		{name: "closed", a: &domain.Assignment{Status: domain.AssignmentStatusClosed}, want: false},
		{name: "nil", a: nil, want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := tt.a.IsPublished(); got != tt.want {
				t.Errorf("IsPublished() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestNewPortalHomeworkItem_AllowListedKeys(t *testing.T) {
	t.Parallel()
	marks := 9.0
	graded := time.Now()
	full := &domain.Assignment{
		ID: "a", SchoolID: "s", ClassID: "c", ClassName: "C", SectionID: "x", SectionName: "X",
		SubjectID: "sub", SubjectName: "Sub", TeacherID: "t", TeacherName: "T", Title: "T",
		Description: "d", DueDate: graded, MaxMarks: 10, AttachmentURL: "u",
		Status: domain.AssignmentStatusPublished, SubmissionCount: 3, CreatedAt: graded, UpdatedAt: graded,
	}
	sub := &domain.AssignmentSubmission{
		ID: "i", SchoolID: "s", AssignmentID: "a", AssignmentTitle: "T", StudentID: "st", StudentName: "N",
		SubmittedAt: graded, SubmissionFileURL: "f", SubmissionText: "txt", Status: domain.SubmissionStatusGraded,
		MarksObtained: &marks, MaxMarks: 10, Feedback: "fb", GradedBy: "g", GradedAt: &graded,
		CreatedAt: graded, UpdatedAt: graded,
	}
	tests := []struct {
		name           string
		sub            *domain.AssignmentSubmission
		wantTop        []string
		wantSubmission []string
	}{
		{
			name:           "with graded submission",
			sub:            sub,
			wantTop:        []string{"assignment", "submission"},
			wantSubmission: []string{"feedback", "graded_at", "marks_obtained", "max_marks", "status", "submitted_at"},
		},
		{name: "not submitted", sub: nil, wantTop: []string{"assignment"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			raw, err := json.Marshal(domain.NewPortalHomeworkItem(full, tt.sub))
			if err != nil {
				t.Fatal(err)
			}
			var obj map[string]any
			if err := json.Unmarshal(raw, &obj); err != nil {
				t.Fatal(err)
			}
			assertKeySet(t, obj, tt.wantTop)
			assignment, _ := obj["assignment"].(map[string]any)
			assertKeySet(t, assignment, []string{"due_date", "id", "status", "subject_id", "title"})
			if tt.wantSubmission != nil {
				submission, _ := obj["submission"].(map[string]any)
				assertKeySet(t, submission, tt.wantSubmission)
			}
		})
	}
}

// -------------------------------------------------------------
// Service
// -------------------------------------------------------------

func newPortalServiceForHomeworkTest(repo domain.AssessmentRepository) *service.PortalService {
	attendanceRepo := newMockAttendanceRepository()
	return service.NewPortalService(newAssessmentServiceForTest(repo, attendanceRepo), newAttendanceServiceForTest(attendanceRepo), nil)
}

func TestPortalService_ListStudentHomework(t *testing.T) {
	t.Parallel()
	svc := newPortalServiceForHomeworkTest(newHomeworkFixtureRepo(t))
	tests := []struct {
		name      string
		schoolID  string
		studentID string
		classID   string
		sectionID string
		subjectID string
		want      []string
	}{
		{name: "own class, no section: class-wide only, drafts and closed excluded", schoolID: examSchoolA, studentID: studentMine, classID: classMine, want: []string{hwClassWide, hwScience}},
		{name: "own section adds section homework, not the other section", schoolID: examSchoolA, studentID: studentMine, classID: classMine, sectionID: hwSection, want: []string{hwClassWide, hwOwnSection, hwScience}},
		{name: "subject filter", schoolID: examSchoolA, studentID: studentMine, classID: classMine, sectionID: hwSection, subjectID: "sub-sci", want: []string{hwScience}},
		{name: "other class sees only its own", schoolID: examSchoolA, studentID: studentMine, classID: classOther, want: []string{hwOtherClass}},
		{name: "other school with same class ID", schoolID: examSchoolB, studentID: studentMine, classID: classMine, want: []string{hwOtherSchool}},
		{name: "no enrolment gives empty list", schoolID: examSchoolA, studentID: studentMine, classID: "", want: []string{}},
		{name: "class without homework gives empty list", schoolID: examSchoolA, studentID: studentMine, classID: "cls-empty", want: []string{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			items, err := svc.ListStudentHomework(context.Background(), tt.schoolID, tt.studentID, tt.classID, tt.sectionID, tt.subjectID)
			if err != nil {
				t.Fatalf("ListStudentHomework() error = %v", err)
			}
			if items == nil {
				t.Fatal("ListStudentHomework() returned nil, want a non-nil slice")
			}
			if got := homeworkIDs(items); !equalIDs(got, tt.want) {
				t.Errorf("assignments = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestPortalService_ListStudentHomework_OwnSubmissionOnly(t *testing.T) {
	t.Parallel()
	svc := newPortalServiceForHomeworkTest(newHomeworkFixtureRepo(t))
	items, err := svc.ListStudentHomework(context.Background(), examSchoolA, studentMine, classMine, "", "")
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range items {
		switch it.Assignment.ID {
		case hwClassWide:
			s := it.Submission
			if s == nil || s.Status != domain.SubmissionStatusGraded || s.MarksObtained == nil || *s.MarksObtained != 42 || s.Feedback != "Well done" {
				t.Errorf("graded item submission = %+v, want own graded submission", s)
			}
		case hwScience:
			if it.Submission != nil {
				t.Errorf("another student's submission was attached: %+v", it.Submission)
			}
		}
	}
}

func TestPortalService_ListStudentHomework_RepositoryRegression(t *testing.T) {
	t.Parallel()
	repo := &leakyAssignmentRepo{mockAssessmentRepository: newHomeworkFixtureRepo(t)}
	items, err := newPortalServiceForHomeworkTest(repo).ListStudentHomework(context.Background(), examSchoolA, studentMine, classMine, "", "")
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range items {
		if it.Assignment.Status != domain.AssignmentStatusPublished {
			t.Errorf("non-published assignment %s leaked", it.Assignment.ID)
		}
		if it.Assignment.ID == hwOtherClass {
			t.Errorf("other class assignment leaked")
		}
	}
}

func TestPortalService_ListStudentHomework_RepositoryError(t *testing.T) {
	t.Parallel()
	sentinel := errors.New("db down")
	repo := &failingAssignmentRepo{mockAssessmentRepository: newMockAssessmentRepository(), err: sentinel}
	_, err := newPortalServiceForHomeworkTest(repo).ListStudentHomework(context.Background(), examSchoolA, studentMine, classMine, "", "")
	if !errors.Is(err, sentinel) {
		t.Errorf("error = %v, want wrapped %v", err, sentinel)
	}
}

// -------------------------------------------------------------
// Handler
// -------------------------------------------------------------

func newHomeworkPortalApp(t *testing.T, repo domain.AssessmentRepository) (*fiber.App, *fakeMembers) {
	t.Helper()
	members := newFakeMembers()
	members.students[examSchoolA+"/"+studentSectioned] = memberclient.Student{ID: studentSectioned, SchoolID: examSchoolA, ClassID: classMine, SectionID: hwSection}
	members.link(examSchoolA, userSectioned, "STUDENT", studentSectioned)
	return newExamPortalApp(t, repo, members), members
}

func TestPortalHTTPHandler_Homework(t *testing.T) {
	t.Parallel()
	app, _ := newHomeworkPortalApp(t, newHomeworkFixtureRepo(t))
	studentPath := "/api/v1/student/homework"
	childPath := func(id string) string { return "/api/v1/parent/children/" + id + "/homework" }

	tests := []struct {
		name       string
		req        portalReq
		wantStatus int
		wantIDs    []string
	}{
		{name: "student own class", req: portalReq{path: studentPath, user: userStudent, role: "STUDENT"}, wantStatus: 200, wantIDs: []string{hwClassWide, hwScience}},
		{name: "student own section", req: portalReq{path: studentPath, user: userSectioned, role: "STUDENT"}, wantStatus: 200, wantIDs: []string{hwClassWide, hwOwnSection, hwScience}},
		{name: "class_id and section_id query ignored", req: portalReq{path: studentPath + "?class_id=" + classOther + "&section_id=" + hwOtherSection, user: userStudent, role: "STUDENT"}, wantStatus: 200, wantIDs: []string{hwClassWide, hwScience}},
		{name: "subject filter", req: portalReq{path: studentPath + "?subject_id=sub-sci", user: userStudent, role: "STUDENT"}, wantStatus: 200, wantIDs: []string{hwScience}},
		{name: "student without class gets empty list", req: portalReq{path: studentPath, user: "kc-student-no-class", role: "STUDENT"}, wantStatus: 200, wantIDs: []string{}},
		{name: "student in other school", req: portalReq{path: studentPath, user: userStudentB, role: "STUDENT", tenant: examSchoolB}, wantStatus: 200, wantIDs: []string{hwOtherSchool}},
		{name: "linked guardian", req: portalReq{path: childPath(studentMine), user: userParent, role: "PARENT"}, wantStatus: 200, wantIDs: []string{hwClassWide, hwScience}},
		{name: "guardian not linked", req: portalReq{path: childPath(studentMine), user: userOtherParent, role: "PARENT"}, wantStatus: 403},
		{name: "guardian with stale link to unknown student", req: portalReq{path: childPath("std-only-in-school-a"), user: userParentB, role: "PARENT", tenant: examSchoolB}, wantStatus: 404},
		{name: "teacher on student route", req: portalReq{path: studentPath, user: userTeacher, role: "TEACHER"}, wantStatus: 403},
		{name: "admin on student route", req: portalReq{path: studentPath, user: userAdmin, role: "SCHOOL_ADMIN"}, wantStatus: 403},
		{name: "parent on student route", req: portalReq{path: studentPath, user: userParent, role: "PARENT"}, wantStatus: 403},
		{name: "student on parent route", req: portalReq{path: childPath(studentMine), user: userStudent, role: "STUDENT"}, wantStatus: 403},
		{name: "teacher on parent route", req: portalReq{path: childPath(studentMine), user: userTeacher, role: "TEACHER"}, wantStatus: 403},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := doPortal(t, app, tt.req)
			if got.status != tt.wantStatus {
				t.Fatalf("status = %d, want %d; body %s", got.status, tt.wantStatus, got.body)
			}
			if tt.wantStatus != 200 {
				if len(got.env.Data) != 0 && string(got.env.Data) != "null" {
					t.Errorf("error response carried data: %s", got.body)
				}
				return
			}
			if strings.TrimSpace(string(got.env.Data)) == "null" {
				t.Fatalf("data is null, want an array")
			}
			var items []domain.PortalHomeworkItem
			if err := json.Unmarshal(got.env.Data, &items); err != nil {
				t.Fatalf("decode: %v; body %s", err, got.body)
			}
			if ids := homeworkIDs(items); !equalIDs(ids, tt.wantIDs) {
				t.Errorf("assignments = %v, want %v", ids, tt.wantIDs)
			}
		})
	}
}

func TestPortalHTTPHandler_Homework_ResponseHasNoExtraFields(t *testing.T) {
	t.Parallel()
	app, _ := newHomeworkPortalApp(t, newHomeworkFixtureRepo(t))
	got := doPortal(t, app, portalReq{path: "/api/v1/student/homework", user: userStudent, role: "STUDENT"})
	if got.status != 200 {
		t.Fatalf("status = %d; body %s", got.status, got.body)
	}
	for _, leak := range []string{"school_id", "class_id", "section_id", "teacher_id", "student_id", "graded_by", "secret", examSchoolA, "stf-1", "sub-mine"} {
		if strings.Contains(got.body, leak) {
			t.Errorf("response contains %q: %s", leak, got.body)
		}
	}
	var items []map[string]any
	if err := json.Unmarshal(got.env.Data, &items); err != nil {
		t.Fatal(err)
	}
	for _, it := range items {
		assignment, _ := it["assignment"].(map[string]any)
		assertKeySet(t, assignment, []string{"due_date", "id", "status", "subject_id", "title"})
		if sub, ok := it["submission"].(map[string]any); ok {
			assertKeySet(t, sub, []string{"feedback", "graded_at", "marks_obtained", "max_marks", "status", "submitted_at"})
		}
	}
}

func TestPortalHTTPHandler_Homework_RemovedGuardianLink(t *testing.T) {
	t.Parallel()
	app, members := newHomeworkPortalApp(t, newHomeworkFixtureRepo(t))
	path := "/api/v1/parent/children/" + studentMine + "/homework"
	if got := doPortal(t, app, portalReq{path: path, user: userParent, role: "PARENT"}); got.status != 200 {
		t.Fatalf("linked guardian: status %d, want 200", got.status)
	}
	members.link(examSchoolA, userParent, "PARENT")
	if got := doPortal(t, app, portalReq{path: path, user: userParent, role: "PARENT"}); got.status != 403 {
		t.Errorf("after link removal: status %d, want 403; body %s", got.status, got.body)
	}
}

func TestPortalHTTPHandler_Homework_Failures(t *testing.T) {
	t.Parallel()
	lookupDown := newFakeMembers()
	lookupDown.studentErr = http.StatusInternalServerError
	appLookupDown := newExamPortalApp(t, newHomeworkFixtureRepo(t), lookupDown)

	repoErr := &failingAssignmentRepo{mockAssessmentRepository: newMockAssessmentRepository(), err: errors.New("pq: secret table detail")}
	appRepoErr := newExamPortalApp(t, repoErr, newFakeMembers())

	tests := []struct {
		name       string
		app        *fiber.App
		req        portalReq
		wantStatus int
	}{
		{name: "student, student lookup down", app: appLookupDown, req: portalReq{path: "/api/v1/student/homework", user: userStudent, role: "STUDENT"}, wantStatus: 503},
		{name: "parent, student lookup down", app: appLookupDown, req: portalReq{path: "/api/v1/parent/children/" + studentMine + "/homework", user: userParent, role: "PARENT"}, wantStatus: 503},
		{name: "repository error is generic", app: appRepoErr, req: portalReq{path: "/api/v1/student/homework", user: userStudent, role: "STUDENT"}, wantStatus: 500},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := doPortal(t, tt.app, tt.req)
			if got.status != tt.wantStatus {
				t.Errorf("status = %d, want %d; body %s", got.status, tt.wantStatus, got.body)
			}
			if strings.Contains(got.body, "secret table") {
				t.Errorf("Go error text reached the client: %s", got.body)
			}
		})
	}
}

// -------------------------------------------------------------
// Web client compatibility
// -------------------------------------------------------------

// portalHomeworkWebAssignment mirrors client/web/internal/domain.PortalAssignment
// to verify wire compatibility between the assessment portal handler and what
// client/web portal_client.go ListMyHomework parses.
type portalHomeworkWebAssignment struct {
	ID            string    `json:"id"`
	ClassID       string    `json:"class_id,omitempty"`
	ClassName     string    `json:"class_name,omitempty"`
	SectionID     string    `json:"section_id,omitempty"`
	SectionName   string    `json:"section_name,omitempty"`
	SubjectID     string    `json:"subject_id,omitempty"`
	SubjectName   string    `json:"subject_name,omitempty"`
	TeacherID     string    `json:"teacher_id,omitempty"`
	TeacherName   string    `json:"teacher_name,omitempty"`
	Title         string    `json:"title"`
	Description   string    `json:"description,omitempty"`
	DueDate       time.Time `json:"due_date"`
	MaxMarks      float64   `json:"max_marks"`
	AttachmentURL string    `json:"attachment_url,omitempty"`
	Status        string    `json:"status"`
}

// portalHomeworkWebSubmission mirrors client/web/internal/domain.PortalSubmission.
type portalHomeworkWebSubmission struct {
	ID                string     `json:"id"`
	AssignmentID      string     `json:"assignment_id"`
	AssignmentTitle   string     `json:"assignment_title,omitempty"`
	StudentID         string     `json:"student_id"`
	StudentName       string     `json:"student_name,omitempty"`
	SubmittedAt       time.Time  `json:"submitted_at"`
	SubmissionFileURL string     `json:"submission_file_url,omitempty"`
	SubmissionText    string     `json:"submission_text,omitempty"`
	Status            string     `json:"status"`
	MarksObtained     *float64   `json:"marks_obtained,omitempty"`
	MaxMarks          float64    `json:"max_marks,omitempty"`
	Feedback          string     `json:"feedback,omitempty"`
	GradedBy          string     `json:"graded_by,omitempty"`
	GradedAt          *time.Time `json:"graded_at,omitempty"`
}

// portalHomeworkWebItem mirrors client/web/internal/domain.PortalHomeworkItem.
type portalHomeworkWebItem struct {
	Assignment *portalHomeworkWebAssignment `json:"assignment"`
	Submission *portalHomeworkWebSubmission `json:"submission,omitempty"`
}

func TestPortalHTTPHandler_Homework_DecodesIntoWebDomainType(t *testing.T) {
	t.Parallel()
	app, _ := newHomeworkPortalApp(t, newHomeworkFixtureRepo(t))

	tests := []struct {
		name string
		req  portalReq
	}{
		{name: "student route", req: portalReq{path: "/api/v1/student/homework", user: userStudent, role: "STUDENT"}},
		{name: "parent child route", req: portalReq{path: "/api/v1/parent/children/" + studentMine + "/homework", user: userParent, role: "PARENT"}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := doPortal(t, app, tt.req)
			if got.status != 200 {
				t.Fatalf("status = %d, want 200; body %s", got.status, got.body)
			}

			var webItems []portalHomeworkWebItem
			if err := json.Unmarshal(got.env.Data, &webItems); err != nil {
				t.Fatalf("failed to decode response data into web domain PortalHomeworkItem slice: %v; data: %s", err, string(got.env.Data))
			}

			if len(webItems) != 2 {
				t.Fatalf("expected 2 items, got %d", len(webItems))
			}

			var gradedItem *portalHomeworkWebItem
			var pendingItem *portalHomeworkWebItem
			for i := range webItems {
				if webItems[i].Assignment == nil {
					t.Fatalf("item[%d].Assignment is nil", i)
				}
				switch webItems[i].Assignment.ID {
				case hwClassWide:
					gradedItem = &webItems[i]
				case hwScience:
					pendingItem = &webItems[i]
				}
			}

			if gradedItem == nil {
				t.Fatalf("expected item for %s", hwClassWide)
			}
			if gradedItem.Assignment.Title != "Title "+hwClassWide {
				t.Errorf("assignment title = %q, want %q", gradedItem.Assignment.Title, "Title "+hwClassWide)
			}
			if gradedItem.Assignment.SubjectID != "sub-math" {
				t.Errorf("assignment subject_id = %q, want %q", gradedItem.Assignment.SubjectID, "sub-math")
			}
			if gradedItem.Assignment.Status != "PUBLISHED" {
				t.Errorf("assignment status = %q, want PUBLISHED", gradedItem.Assignment.Status)
			}
			if gradedItem.Assignment.DueDate.IsZero() {
				t.Errorf("assignment due_date is zero")
			}
			if gradedItem.Submission == nil {
				t.Fatalf("expected submission for %s", hwClassWide)
			}
			if gradedItem.Submission.Status != "GRADED" {
				t.Errorf("submission status = %q, want GRADED", gradedItem.Submission.Status)
			}
			if gradedItem.Submission.MarksObtained == nil || *gradedItem.Submission.MarksObtained != 42.0 {
				t.Errorf("submission marks = %v, want 42.0", gradedItem.Submission.MarksObtained)
			}
			if gradedItem.Submission.MaxMarks != 50.0 {
				t.Errorf("submission max_marks = %v, want 50.0", gradedItem.Submission.MaxMarks)
			}
			if gradedItem.Submission.Feedback != "Well done" {
				t.Errorf("submission feedback = %q, want 'Well done'", gradedItem.Submission.Feedback)
			}
			if gradedItem.Submission.SubmittedAt.IsZero() || gradedItem.Submission.GradedAt == nil || gradedItem.Submission.GradedAt.IsZero() {
				t.Errorf("submission timestamps missing or zero: %+v", gradedItem.Submission)
			}

			if pendingItem == nil {
				t.Fatalf("expected item for %s", hwScience)
			}
			if pendingItem.Submission != nil {
				t.Errorf("expected nil submission for pending item, got %+v", pendingItem.Submission)
			}
		})
	}
}
