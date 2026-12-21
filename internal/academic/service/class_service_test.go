package service_test

import (
	"context"
	"errors"
	"testing"

	"github.com/ratanachh/skool-management/internal/academic/domain"
	"github.com/ratanachh/skool-management/internal/academic/service"
)

func TestAcademicService_ClassAndSectionManagement(t *testing.T) {
	repo := newMockAcademicRepository()
	svc := newAcademicServiceForTest(repo)
	ctx := context.Background()
	schoolID := "tenant-greenwood-uuid-001"

	// 1. Create Grade Class
	classDTO := service.CreateClassDTO{
		Name:        "Grade 10",
		Code:        "G10",
		GradeLevel:  10,
		Description: "Sophomore Class",
	}

	class, err := svc.CreateClass(ctx, schoolID, "actor-1", classDTO)
	if err != nil {
		t.Fatalf("CreateClass() failed: %v", err)
	}

	// 2. Create Section
	secDTO := service.CreateSectionDTO{
		ClassID:       class.ID,
		Name:          "Section A",
		Capacity:      30,
		RoomNumber:    "Room 101",
		HeadTeacherID: "usr-teacher-001",
	}

	sec, err := svc.CreateSection(ctx, schoolID, "actor-1", secDTO)
	if err != nil {
		t.Fatalf("CreateSection() failed: %v", err)
	}

	if sec.Capacity != 30 {
		t.Errorf("Expected capacity 30, got %d", sec.Capacity)
	}

	// 3. Unhappy flow: Missing section name
	_, err = svc.CreateSection(ctx, schoolID, "actor-1", service.CreateSectionDTO{
		ClassID: class.ID,
		Name:    "",
	})
	if !errors.Is(err, domain.ErrInvalidSectionName) {
		t.Errorf("Expected ErrInvalidSectionName, got %v", err)
	}
}
