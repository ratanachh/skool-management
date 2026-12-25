package service_test

import (
	"context"
	"errors"
	"testing"

	"github.com/ratanachh/skool-management/internal/academic/domain"
	"github.com/ratanachh/skool-management/internal/academic/service"
)

func TestAcademicService_SubjectsAndCurriculum(t *testing.T) {
	repo := newMockAcademicRepository()
	svc := newAcademicServiceForTest(repo)
	ctx := context.Background()
	schoolID := "tenant-greenwood-uuid-001"

	// 1. Create Subject
	subjDTO := service.CreateSubjectDTO{
		Code:          "MATH-101",
		Name:          "Advanced Mathematics",
		Type:          domain.SubjectTypeCore,
		CreditHours:   4.0,
		WeeklyPeriods: 5,
		PassMarks:     50.0,
		MaxMarks:      100.0,
	}

	subj, err := svc.CreateSubject(ctx, schoolID, "actor-1", subjDTO)
	if err != nil {
		t.Fatalf("CreateSubject() failed: %v", err)
	}

	// 2. Unhappy: pass marks > max marks
	invalidSubjDTO := service.CreateSubjectDTO{
		Code:      "SCI-101",
		Name:      "Physics",
		PassMarks: 110.0,
		MaxMarks:  100.0,
	}
	_, err = svc.CreateSubject(ctx, schoolID, "actor-1", invalidSubjDTO)
	if !errors.Is(err, domain.ErrInvalidMarksThreshold) {
		t.Errorf("Expected ErrInvalidMarksThreshold, got %v", err)
	}

	// 3. Map Subject to Class
	class, _ := svc.CreateClass(ctx, schoolID, "actor-1", service.CreateClassDTO{Name: "Grade 11", Code: "G11", GradeLevel: 11})
	mapping, err := svc.AssignClassSubject(ctx, schoolID, "actor-1", service.AssignClassSubjectDTO{
		ClassID:   class.ID,
		SubjectID: subj.ID,
	})
	if err != nil {
		t.Fatalf("AssignClassSubject() failed: %v", err)
	}

	mappings, err := svc.ListClassSubjectMappings(ctx, schoolID, class.ID, "")
	if err != nil || len(mappings) != 1 {
		t.Fatalf("Expected 1 mapping, got %d (err: %v)", len(mappings), err)
	}

	if err := svc.DeleteClassSubjectMapping(ctx, schoolID, "actor-1", mapping.ID); err != nil {
		t.Fatalf("DeleteClassSubjectMapping() failed: %v", err)
	}
}

// A subject edit publishes academic.subject.updated.v1 only when a stored value changes; a resent
// subject writes nothing and publishes nothing.
func TestUpdateSubject_PublishesOnlyWhenAValueChanges(t *testing.T) {
	t.Parallel()
	khmer := func(v string) *string { return &v }
	tests := []struct {
		name string
		dto  service.UpdateSubjectDTO
		want int
	}{
		{"resent as stored", service.UpdateSubjectDTO{Code: "MATH", Name: "Mathematics"}, 0},
		{"resent with padding", service.UpdateSubjectDTO{Code: " MATH ", Name: " Mathematics ", NameKm: khmer("")}, 0},
		{"name changed", service.UpdateSubjectDTO{Code: "MATH", Name: "Maths"}, 1},
		{"code changed", service.UpdateSubjectDTO{Code: "MATH-1", Name: "Mathematics"}, 1},
		{"Khmer name set", service.UpdateSubjectDTO{Code: "MATH", Name: "Mathematics", NameKm: khmer("គណិតវិទ្យា")}, 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			repo := newMockAcademicRepository()
			events := &mockOutboxAppender{}
			svc := service.NewAcademicService(repo, &mockTxRunner{repo: repo}, events, service.WithStaffDirectory(&mockStaffDirectory{}))
			subject, err := svc.CreateSubject(context.Background(), "s", "actor-1", service.CreateSubjectDTO{Code: "MATH", Name: "Mathematics"})
			if err != nil {
				t.Fatal(err)
			}
			events.appended = nil
			saved, err := svc.UpdateSubject(context.Background(), "s", "actor-1", subject.ID, tt.dto)
			if err != nil {
				t.Fatal(err)
			}
			if n := len(events.events()); n != tt.want {
				t.Errorf("%d events, want %d", n, tt.want)
			}
			for _, evt := range events.events() {
				if evt.Type != domain.EventSubjectUpdated {
					t.Errorf("event = %s, want %s", evt.Type, domain.EventSubjectUpdated)
				}
			}
			if saved == nil || saved.ID != subject.ID {
				t.Errorf("answer = %+v, want the subject", saved)
			}
		})
	}
}

// A mapping names only an ACTIVE TEACHER of the school: other staff, a teacher member-service no
// longer counts as active, and a lookup that cannot answer are refused before anything is stored.
func TestAcademicService_MappingTeacherMustBeAnActiveTeacher(t *testing.T) {
	teacherOnly := func(_ string, staffID string) bool { return staffID == "stf-teacher" }
	tests := []struct {
		name      string
		teacherID string
		directory *mockStaffDirectory
		want      error
	}{
		{name: "active teacher", teacherID: "stf-teacher", directory: &mockStaffDirectory{teachers: teacherOnly}},
		{name: "no teacher", teacherID: "", directory: &mockStaffDirectory{teachers: teacherOnly}},
		{name: "staff who is not a teacher", teacherID: "stf-clerk", directory: &mockStaffDirectory{teachers: teacherOnly}, want: domain.ErrNotActiveTeacher},
		{name: "another school's teacher", teacherID: "stf-teacher", directory: &mockStaffDirectory{teachers: teacherOnly, exists: func(schoolID string, _ string) bool { return schoolID == "school-b" }}, want: domain.ErrNotActiveTeacher},
		{name: "lookup down", teacherID: "stf-teacher", directory: &mockStaffDirectory{err: errors.New("down")}, want: domain.ErrStaffLookupUnavailable},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repo := newMockAcademicRepository()
			events := &mockOutboxAppender{}
			svc := service.NewAcademicService(repo, &mockTxRunner{repo: repo}, events, service.WithStaffDirectory(tt.directory))
			teacher := tt.teacherID
			_, err := svc.AssignClassSubject(context.Background(), "school-a", "actor-1", service.AssignClassSubjectDTO{ClassID: "c", SubjectID: "s", TeacherID: &teacher})
			if !errors.Is(err, tt.want) {
				t.Fatalf("err = %v, want %v", err, tt.want)
			}
			want := 0
			if tt.want == nil {
				want = 1
			}
			if len(repo.mappings) != want || len(events.events()) != want {
				t.Errorf("mappings %d, events %d, want %d", len(repo.mappings), len(events.events()), want)
			}
		})
	}
}
