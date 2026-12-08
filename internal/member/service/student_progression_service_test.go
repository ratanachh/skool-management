package service_test

import (
	"context"
	"testing"

	"github.com/ratanachh/skool-management/internal/member/domain"
	"github.com/ratanachh/skool-management/internal/member/service"
)

func TestMemberService_StudentProgressionAndPromotions(t *testing.T) {
	repo := newMockMemberRepository()
	svc := newMemberServiceForTest(repo)
	ctx := context.Background()
	schoolID := "tenant-greenwood-uuid-001"

	// 1. Seed two students in Grade 9A
	s1, _ := svc.AdmitStudent(ctx, schoolID, service.AdmitStudentDTO{
		FirstName:      "Luke",
		LastName:       "Skywalker",
		ClassID:        "cls-g9",
		SectionID:      "sec-9a",
		AcademicYearID: "year-2025",
	})
	s2, _ := svc.AdmitStudent(ctx, schoolID, service.AdmitStudentDTO{
		FirstName:      "Leia",
		LastName:       "Organa",
		ClassID:        "cls-g9",
		SectionID:      "sec-9a",
		AcademicYearID: "year-2025",
	})

	// 2. Promote single student (Luke) to Grade 10A
	promoted, err := svc.PromoteStudent(ctx, schoolID, s1.ID, service.PromoteStudentDTO{
		TargetAcademicYearID: "year-2026",
		TargetClassID:        "cls-g10",
		TargetSectionID:      "sec-10a",
		Notes:                "High academic performance in galactic mechanics",
		ProcessedBy:          "usr-principal-01",
	})
	if err != nil {
		t.Fatalf("PromoteStudent() failed: %v", err)
	}
	if promoted.ClassID != "cls-g10" || promoted.Status != domain.StudentStatusPromoted {
		t.Errorf("Unexpected student state after promotion: %+v", promoted)
	}

	// 3. Check Progression Audit Log for Luke
	logs, err := svc.ListStudentProgressions(ctx, schoolID, s1.ID)
	if err != nil || len(logs) != 1 {
		t.Fatalf("Expected 1 progression log, got %d (err: %v)", len(logs), err)
	}
	if logs[0].Action != domain.ProgressionActionPromoted {
		t.Errorf("Expected PROMOTED action, got %s", logs[0].Action)
	}

	// 4. Batch Promote Remaining Students
	count, err := svc.BatchPromoteStudents(ctx, schoolID, service.BatchPromoteDTO{
		SourceAcademicYearID: "year-2025",
		SourceClassID:        "cls-g9",
		SourceSectionID:      "sec-9a",
		TargetAcademicYearID: "year-2026",
		TargetClassID:        "cls-g10",
		TargetSectionID:      "sec-10a",
		StudentIDs:           []string{s2.ID},
	})
	if err != nil || count != 1 {
		t.Fatalf("BatchPromoteStudents() failed: count=%d (err: %v)", count, err)
	}

	// 5. Withdraw Luke with Transfer Certificate
	withdrawn, err := svc.WithdrawStudent(ctx, schoolID, s1.ID, service.WithdrawStudentDTO{
		TransferCertNumber: "TC-2026-0099",
		Reason:             "Relocating to Tatooine Academy",
	})
	if err != nil {
		t.Fatalf("WithdrawStudent() failed: %v", err)
	}
	if withdrawn.Status != domain.StudentStatusWithdrawn || withdrawn.TransferCertificateNo != "TC-2026-0099" {
		t.Errorf("Unexpected withdrawn student state: %+v", withdrawn)
	}
}
