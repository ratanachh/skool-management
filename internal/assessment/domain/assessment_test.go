package domain_test

import (
	"encoding/json"
	"reflect"
	"sort"
	"testing"
	"time"

	"github.com/ratanachh/skool-management/internal/assessment/domain"
)

// INC2-02 unit tests: GRADED-only marks (FU-W7-8), the grade precondition expected_submitted_at
// (I2-C11 change 4) and the staff resubmission read-back (FU-W7-4 part 1).

const unitSchool = "tenant-submission-unit"

var gradeOnlyKeys = []string{"marks_obtained", "feedback", "graded_at", "graded_by"}

// gradedLeftovers builds a submission that still carries marks, feedback and a grade date, as a
// row could before FU-W7-1, in the given status.
func gradedLeftovers(status domain.SubmissionStatus) *domain.AssignmentSubmission {
	marks := 17.0
	gradedAt := time.Date(2026, 11, 20, 9, 0, 0, 0, time.UTC)
	return &domain.AssignmentSubmission{
		ID: "sub-1", SchoolID: unitSchool, AssignmentID: "asg-1", StudentID: "std-1",
		SubmittedAt: time.Date(2026, 11, 21, 9, 0, 0, 0, time.UTC), SubmissionText: "my work",
		Status: status, MarksObtained: &marks, MaxMarks: 20, Feedback: "Good", GradedBy: "stf-1", GradedAt: &gradedAt,
	}
}

func jsonKeys(t *testing.T, v any) map[string]any {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func TestSubmissionViewsShowMarksOnlyWhenGraded(t *testing.T) {
	t.Parallel()
	tests := []struct {
		status    domain.SubmissionStatus
		wantMarks bool
	}{
		{domain.SubmissionStatusSubmitted, false},
		{domain.SubmissionStatusLate, false},
		{domain.SubmissionStatusGraded, true},
	}
	for _, tt := range tests {
		t.Run(string(tt.status), func(t *testing.T) {
			t.Parallel()
			sub := gradedLeftovers(tt.status)
			views := map[string]map[string]any{
				"staff view":            jsonKeys(t, sub.GradeView()),
				"portal submission":     jsonKeys(t, domain.NewPortalSubmission(sub)),
				"portal homework entry": jsonKeys(t, domain.NewPortalHomeworkItem(&domain.Assignment{ID: "asg-1"}, sub).Submission),
			}
			for name, keys := range views {
				for _, key := range gradeOnlyKeys {
					if key == "graded_by" && name != "staff view" {
						continue // the portal views never carry the grader
					}
					_, has := keys[key]
					if has != tt.wantMarks {
						t.Errorf("%s %s: key %q present = %v, want %v (%v)", name, tt.status, key, has, tt.wantMarks, keys)
					}
				}
				if keys["status"] != string(tt.status) {
					t.Errorf("%s: status = %v, want %s", name, keys["status"], tt.status)
				}
			}
			if sub.MarksObtained == nil || sub.Feedback == "" {
				t.Error("GradeView must not change the submission it copies")
			}
		})
	}
	if (*domain.AssignmentSubmission)(nil).GradeView() != nil {
		t.Error("GradeView of nil = non-nil")
	}
}

// -------------------------------------------------------------
// Domain
// -------------------------------------------------------------

func TestExam_IsPublished(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		exam *domain.Exam
		want bool
	}{
		{name: "published", exam: &domain.Exam{Status: domain.ExamStatusPublished}, want: true},
		{name: "scheduled", exam: &domain.Exam{Status: domain.ExamStatusScheduled}},
		{name: "ongoing", exam: &domain.Exam{Status: domain.ExamStatusOngoing}},
		{name: "completed", exam: &domain.Exam{Status: domain.ExamStatusCompleted}},
		{name: "empty status", exam: &domain.Exam{}},
		{name: "lower-case lookalike", exam: &domain.Exam{Status: "published"}},
		{name: "nil exam", exam: nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := tt.exam.IsPublished(); got != tt.want {
				t.Errorf("IsPublished() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestNewPortalExam_AllowListedKeys(t *testing.T) {
	t.Parallel()
	exam := &domain.Exam{
		ID: "e1", SchoolID: "school-secret", AcademicYearID: "ay", TermID: "t", Name: "Midterm",
		ExamType: domain.ExamTypeMidTerm, StartDate: "2026-10-01", EndDate: "2026-10-07",
		GradingScaleID: "scale-secret", Status: domain.ExamStatusPublished,
	}
	raw, err := json.Marshal(domain.NewPortalExam(exam))
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	assertKeySet(t, got, portalExamKeys)
	if got["name"] != "Midterm" || got["status"] != "PUBLISHED" || got["start_date"] != "2026-10-01" {
		t.Errorf("unexpected values: %v", got)
	}
}

var portalExamKeys = []string{"academic_year_id", "end_date", "exam_type", "id", "name", "start_date", "status", "term_id"}

func assertKeySet(t *testing.T, obj map[string]any, want []string) {
	t.Helper()
	keys := make([]string, 0, len(obj))
	for k := range obj {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	if !reflect.DeepEqual(keys, want) {
		t.Errorf("JSON keys = %v, want exactly %v", keys, want)
	}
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

func TestCanPublishExam(t *testing.T) {
	t.Parallel()
	admin := domain.AdminScope()
	wholeTeacher := domain.NewTeacherScope("stf-1",
		[]domain.ScopeGrant{{ClassID: "c1", SubjectID: "math", Source: domain.GrantSourceMapping}},
		[]domain.ScopeClassSubject{{ClassID: "c1", SubjectID: "math"}},
	)
	partialTeacher := domain.NewTeacherScope("stf-2",
		[]domain.ScopeGrant{{ClassID: "c1", SectionID: "s1", SubjectID: "math", Source: domain.GrantSourceMapping}},
		nil,
	)

	sched1 := []*domain.ExamSchedule{{ID: "sc1", ClassID: "c1", SubjectID: "math"}}
	sched2 := []*domain.ExamSchedule{
		{ID: "sc1", ClassID: "c1", SubjectID: "math"},
		{ID: "sc2", ClassID: "c1", SubjectID: "eng"},
	}

	tests := []struct {
		name       string
		exam       *domain.Exam
		schedules  []*domain.ExamSchedule
		scope      domain.Scope
		wantOK     bool
		wantReason string
	}{
		{
			name:       "already published",
			exam:       &domain.Exam{Status: domain.ExamStatusPublished},
			schedules:  sched1,
			scope:      admin,
			wantOK:     false,
			wantReason: domain.PublishBlockedAlreadyPublished,
		},
		{
			name:       "no schedules",
			exam:       &domain.Exam{Status: domain.ExamStatusScheduled},
			schedules:  nil,
			scope:      admin,
			wantOK:     false,
			wantReason: domain.PublishBlockedNoSchedules,
		},
		{
			name:       "admin with schedules",
			exam:       &domain.Exam{Status: domain.ExamStatusScheduled},
			schedules:  sched2,
			scope:      admin,
			wantOK:     true,
			wantReason: domain.PublishBlockedNone,
		},
		{
			name:       "whole-class teacher owns all schedules",
			exam:       &domain.Exam{Status: domain.ExamStatusCompleted},
			schedules:  sched1,
			scope:      wholeTeacher,
			wantOK:     true,
			wantReason: domain.PublishBlockedNone,
		},
		{
			name:       "whole-class teacher missing one schedule",
			exam:       &domain.Exam{Status: domain.ExamStatusScheduled},
			schedules:  sched2,
			scope:      wholeTeacher,
			wantOK:     false,
			wantReason: domain.PublishBlockedNotWholeClassOwner,
		},
		{
			name:       "partial-section teacher cannot publish whole-class paper",
			exam:       &domain.Exam{Status: domain.ExamStatusScheduled},
			schedules:  sched1,
			scope:      partialTeacher,
			wantOK:     false,
			wantReason: domain.PublishBlockedNotWholeClassOwner,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			ok, reason := domain.CanPublishExam(tt.exam, tt.schedules, tt.scope)
			if ok != tt.wantOK || reason != tt.wantReason {
				t.Errorf("CanPublishExam() = (%v, %q), want (%v, %q)", ok, reason, tt.wantOK, tt.wantReason)
			}
		})
	}
}

func TestGradingScale_CalculateGrade(t *testing.T) {
	t.Parallel()
	scale := &domain.GradingScale{
		Rules: []domain.GradeRule{
			{MinScore: 90, MaxScore: 100, Grade: "A", GPAPoint: 4.0},
			{MinScore: 80, MaxScore: 89.99, Grade: "B", GPAPoint: 3.0},
		},
	}
	if g, gpa := scale.CalculateGrade(95); g != "A" || gpa != 4.0 {
		t.Errorf("CalculateGrade(95) = (%q, %v), want (A, 4.0)", g, gpa)
	}
	if g, gpa := scale.CalculateGrade(50); g != "F" || gpa != 0.0 {
		t.Errorf("CalculateGrade(50) = (%q, %v), want (F, 0.0)", g, gpa)
	}
	if g, gpa := scale.CalculateGrade(-5); g != "F" || gpa != 0.0 {
		t.Errorf("CalculateGrade(-5) = (%q, %v), want (F, 0.0)", g, gpa)
	}
}

func TestAssignment_Validate(t *testing.T) {
	t.Parallel()
	base := func() domain.Assignment {
		return domain.Assignment{
			SchoolID:  "s1",
			ClassID:   "c1",
			SubjectID: "sub1",
			TeacherID: "t1",
			Title:     "Essay",
		}
	}
	a := base()
	if err := a.Validate(); err != nil {
		t.Fatalf("valid assignment failed: %v", err)
	}
	if a.MaxMarks != 100.0 || a.Status != domain.AssignmentStatusPublished {
		t.Errorf("defaults not applied: max=%v status=%s", a.MaxMarks, a.Status)
	}

	for _, tc := range []struct {
		name  string
		build func(*domain.Assignment)
	}{
		{"missing school", func(x *domain.Assignment) { x.SchoolID = "" }},
		{"missing title", func(x *domain.Assignment) { x.Title = "  " }},
		{"missing class", func(x *domain.Assignment) { x.ClassID = "" }},
		{"missing subject", func(x *domain.Assignment) { x.SubjectID = "" }},
		{"missing teacher", func(x *domain.Assignment) { x.TeacherID = "" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			x := base()
			tc.build(&x)
			if err := x.Validate(); err == nil {
				t.Errorf("%s: expected validation error", tc.name)
			}
		})
	}
}

func TestExam_Validate(t *testing.T) {
	t.Parallel()
	base := func() domain.Exam {
		return domain.Exam{SchoolID: "s1", AcademicYearID: "ay1", Name: "Midterm"}
	}
	e := base()
	if err := e.Validate(); err != nil {
		t.Fatalf("valid exam failed: %v", err)
	}
	if e.ExamType != domain.ExamTypeMidTerm || e.Status != domain.ExamStatusScheduled {
		t.Errorf("defaults not applied: type=%s status=%s", e.ExamType, e.Status)
	}

	for _, tc := range []struct {
		name  string
		build func(*domain.Exam)
	}{
		{"missing school", func(x *domain.Exam) { x.SchoolID = "" }},
		{"missing name", func(x *domain.Exam) { x.Name = "" }},
		{"name too long", func(x *domain.Exam) { x.Name = string(make([]byte, domain.ExamNameMaxLength+1)) }},
		{"missing academic year", func(x *domain.Exam) { x.AcademicYearID = "" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			x := base()
			tc.build(&x)
			if err := x.Validate(); err == nil {
				t.Errorf("%s: expected validation error", tc.name)
			}
		})
	}
}
