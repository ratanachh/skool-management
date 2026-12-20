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

	subj, err := svc.CreateSubject(ctx, schoolID, subjDTO)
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
	_, err = svc.CreateSubject(ctx, schoolID, invalidSubjDTO)
	if !errors.Is(err, domain.ErrInvalidMarksThreshold) {
		t.Errorf("Expected ErrInvalidMarksThreshold, got %v", err)
	}

	// 3. Map Subject to Class
	class, _ := svc.CreateClass(ctx, schoolID, service.CreateClassDTO{Name: "Grade 11", Code: "G11", GradeLevel: 11})
	mapping, err := svc.AssignClassSubject(ctx, schoolID, service.AssignClassSubjectDTO{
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

	if err := svc.DeleteClassSubjectMapping(ctx, schoolID, mapping.ID); err != nil {
		t.Fatalf("DeleteClassSubjectMapping() failed: %v", err)
	}
}
