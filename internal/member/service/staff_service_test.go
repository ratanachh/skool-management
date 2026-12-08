package service_test

import (
	"context"
	"errors"
	"testing"

	"github.com/ratanachh/skool-management/internal/member/domain"
	"github.com/ratanachh/skool-management/internal/member/service"
)

// -------------------------------------------------------------
// Test Cases
// -------------------------------------------------------------

func TestMemberService_StaffLifecycleAndWorkload(t *testing.T) {
	repo := newMockMemberRepository()
	svc := newMemberServiceForTest(repo)
	ctx := context.Background()
	schoolID := "tenant-greenwood-uuid-001"

	dto := service.CreateStaffDTO{
		FirstName:     "Robert",
		LastName:      "Pattinson",
		Email:         "robert.p@greenwood.edu",
		Phone:         "+1-555-0911",
		Department:    "Science",
		Designation:   "Physics Teacher",
		Role:          domain.StaffRoleTeacher,
		Qualification: "M.Sc. Applied Physics",
		SubjectIDs:    []string{"PHY-101", "PHY-102"},
	}

	staff, err := svc.CreateStaff(ctx, schoolID, dto)
	if err != nil {
		t.Fatalf("CreateStaff() failed: %v", err)
	}

	if staff.FirstName != "Robert" || staff.Role != domain.StaffRoleTeacher {
		t.Errorf("Unexpected staff properties: %+v", staff)
	}

	invalidDTO := service.CreateStaffDTO{
		FirstName: "",
		LastName:  "Smith",
		Email:     "smith@example.com",
	}
	_, err = svc.CreateStaff(ctx, schoolID, invalidDTO)
	if !errors.Is(err, domain.ErrInvalidStaffName) {
		t.Errorf("Expected ErrInvalidStaffName, got %v", err)
	}

	workload, err := svc.GetStaffWorkload(ctx, schoolID, staff.ID)
	if err != nil {
		t.Fatalf("GetStaffWorkload() failed: %v", err)
	}
	if workload.SubjectCount != 2 || workload.TotalHours != 8.0 {
		t.Errorf("Expected 2 subjects and 8.0 hours, got %d subjects, %.1f hours", workload.SubjectCount, workload.TotalHours)
	}
}
