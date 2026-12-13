package service_test

import (
	"context"
	"testing"
	"time"

	"github.com/ratanachh/skool-management/internal/member/domain"
)

// signUpRaceRepository loses the first guardian insert to a parallel sign-up of the same account:
// it stores the winner's guardian record and link, then refuses the insert as the unique login
// index does.
type signUpRaceRepository struct {
	*mockMemberRepository
	lost bool
}

func (r *signUpRaceRepository) CreateGuardian(ctx context.Context, guardian *domain.Guardian) error {
	if r.lost {
		return r.mockMemberRepository.CreateGuardian(ctx, guardian)
	}
	r.lost = true
	winner := *guardian
	winner.ID = "grd-winner"
	if err := r.mockMemberRepository.CreateGuardian(ctx, &winner); err != nil {
		return err
	}
	if err := r.mockMemberRepository.LinkStudentGuardian(ctx, &domain.StudentGuardian{
		ID: "sg-winner", SchoolID: winner.SchoolID, StudentID: "stu-signup", GuardianID: winner.ID,
		Relationship: winner.Relationship, IsPrimary: true, CreatedAt: time.Now(), UpdatedAt: time.Now(),
	}); err != nil {
		return err
	}
	return domain.ErrGuardianLoginTaken
}

func TestLinkGuardianUser_LosingAParallelSignUpLinksTheWinnersRecord(t *testing.T) {
	base := newMockMemberRepository()
	ctx := context.Background()
	if err := base.CreateStudent(ctx, &domain.Student{
		ID: "stu-signup", SchoolID: accessSchool, AdmissionNumber: "SU-1", FirstName: "Kid", LastName: "One",
		GuardianEmail: "sam@example.com", Status: domain.StudentStatusEnrolled,
	}); err != nil {
		t.Fatalf("seed student: %v", err)
	}
	repo := &signUpRaceRepository{mockMemberRepository: base}
	svc := newMemberServiceForTest(repo)

	if err := svc.LinkGuardianUser(ctx, accessSchool, "stu-signup", "sam@example.com", "idp-sam", "Sam", "One"); err != nil {
		t.Fatalf("LinkGuardianUser after a lost race = %v, want linked", err)
	}
	guardians, err := base.ListStudentGuardians(ctx, accessSchool, "stu-signup")
	if err != nil {
		t.Fatalf("ListStudentGuardians: %v", err)
	}
	if len(guardians) != 1 || guardians[0].ID != "grd-winner" || guardians[0].UserID != "idp-sam" {
		t.Errorf("guardians = %+v, want only the winner's record linked to idp-sam", guardians)
	}
}
