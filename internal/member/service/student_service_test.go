package service_test

import (
	"context"
	"testing"

	"github.com/ratanachh/skool-management/internal/member/service"
)

func TestMemberService_StudentAdmissionsAndGuardians(t *testing.T) {
	repo := newMockMemberRepository()
	svc := newMemberServiceForTest(repo)
	ctx := context.Background()
	schoolID := "tenant-greenwood-uuid-001"

	// 1. Admit elder child with guardian
	std1, err := svc.AdmitStudent(ctx, schoolID, service.AdmitStudentDTO{
		FirstName:      "Harry",
		LastName:       "Potter",
		Gender:         "MALE",
		ClassID:        "cls-g10",
		SectionID:      "sec-10a",
		Nationality:    "British",
		NativeLanguage: "English",
		Guardians: []service.CreateGuardianDTO{
			{
				FirstName:    "James",
				LastName:     "Potter",
				Relationship: "FATHER",
				Email:        "james.potter@hogwarts.uk",
				Phone:        "+44-7700-900077",
				IsPrimary:    true,
			},
		},
	})
	if err != nil {
		t.Fatalf("AdmitStudent() failed: %v", err)
	}
	if len(std1.Guardians) != 1 {
		t.Fatalf("Expected 1 linked guardian, got %d", len(std1.Guardians))
	}
	guardianID := std1.Guardians[0].ID

	// 2. Admit sibling and link same parent
	std2, err := svc.AdmitStudent(ctx, schoolID, service.AdmitStudentDTO{
		FirstName: "Ginny",
		LastName:  "Potter",
		Gender:    "FEMALE",
		ClassID:   "cls-g9",
		SectionID: "sec-9a",
	})
	if err != nil {
		t.Fatalf("AdmitStudent() sibling failed: %v", err)
	}

	err = svc.LinkGuardianToStudent(ctx, schoolID, std2.ID, service.LinkGuardianDTO{
		GuardianID:   guardianID,
		Relationship: "FATHER",
		IsPrimary:    true,
	})
	if err != nil {
		t.Fatalf("LinkGuardianToStudent() failed: %v", err)
	}

	// 3. Sibling discovery
	siblings, err := svc.GetStudentSiblings(ctx, schoolID, std1.ID)
	if err != nil {
		t.Fatalf("GetStudentSiblings() failed: %v", err)
	}
	if len(siblings) != 1 || siblings[0].ID != std2.ID {
		t.Errorf("Expected 1 sibling (Ginny), got %d", len(siblings))
	}
}
