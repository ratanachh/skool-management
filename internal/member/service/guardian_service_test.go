package service_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/ratanachh/skool-management/internal/member/domain"
	"github.com/ratanachh/skool-management/internal/member/service"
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

// The student user lookup takes 1 to 500 IDs, ignores blanks and repeats, and answers for the school only.
func TestStudentUserLinks_LimitsAndSchool(t *testing.T) {
	repo := newMockMemberRepository()
	repo.students["st-1"] = &domain.Student{ID: "st-1", SchoolID: "school-a", UserID: "u-st-1"}
	repo.students["st-b"] = &domain.Student{ID: "st-b", SchoolID: "school-b", UserID: "u-st-b"}
	svc := newMemberServiceForTest(repo)
	ctx := context.Background()

	tooMany := make([]string, service.MaxStudentUserLinkIDs+1)
	for i := range tooMany {
		tooMany[i] = "st-1"
	}
	for _, tt := range []struct {
		name    string
		ids     []string
		wantErr error
		want    int
	}{
		{"none", nil, service.ErrStudentUserLinkIDs, 0},
		{"too many", tooMany, service.ErrStudentUserLinkIDs, 0},
		{"exactly the cap", tooMany[:service.MaxStudentUserLinkIDs], nil, 1},
		{"blanks and repeats", []string{"", "st-1", "st-1"}, nil, 1},
		{"another school's student", []string{"st-b"}, nil, 0},
	} {
		t.Run(tt.name, func(t *testing.T) {
			links, err := svc.StudentUserLinks(ctx, "school-a", tt.ids)
			if !errors.Is(err, tt.wantErr) || len(links) != tt.want {
				t.Errorf("StudentUserLinks = %+v, %v; want %d links, error %v", links, err, tt.want, tt.wantErr)
			}
		})
	}
}

func TestGuardianEdits_EmitTheirEventsAndKeepTheLogin(t *testing.T) {
	ctx := context.Background()
	setup := func(t *testing.T) (*service.MemberService, *mockMemberRepository, *mockOutboxAppender) {
		t.Helper()
		repo := newMockMemberRepository()
		outboxMock := &mockOutboxAppender{}
		if err := repo.CreateStudent(ctx, &domain.Student{ID: "std-1", SchoolID: testSchoolID, FirstName: "Ana", LastName: "Lim"}); err != nil {
			t.Fatal(err)
		}
		if err := repo.CreateGuardian(ctx, &domain.Guardian{ID: "grd-1", SchoolID: testSchoolID, UserID: "kc-mai", FirstName: "Mai", LastName: "Lim"}); err != nil {
			t.Fatal(err)
		}
		if err := repo.LinkStudentGuardian(ctx, &domain.StudentGuardian{ID: "l-1", SchoolID: testSchoolID, StudentID: "std-1", GuardianID: "grd-1"}); err != nil {
			t.Fatal(err)
		}
		return service.NewMemberService(repo, &mockTxRunner{repo: repo}, outboxMock), repo, outboxMock
	}

	t.Run("an edit emits member.guardian.updated.v1 and keeps the parent account", func(t *testing.T) {
		svc, repo, outboxMock := setup(t)
		got, err := svc.UpdateGuardian(ctx, testSchoolID, "grd-1", service.UpdateGuardianDTO{FirstName: " Mai ", LastName: "Sok", Relationship: "MOTHER", Phone: "+855-2"})
		if err != nil {
			t.Fatalf("UpdateGuardian() failed: %v", err)
		}
		stored, _ := repo.GetGuardian(ctx, testSchoolID, "grd-1")
		if got.UserID != "kc-mai" || stored.UserID != "kc-mai" || stored.FirstName != "Mai" || stored.LastName != "Sok" || stored.Phone != "+855-2" {
			t.Fatalf("stored guardian = %+v", stored)
		}
		assertSingleEvent(t, outboxMock, domain.EventGuardianUpdated, func(payload domain.GuardianUpdatedPayload) {
			if payload.GuardianID != "grd-1" || payload.LastName != "Sok" {
				t.Errorf("unexpected payload: %+v", payload)
			}
		})
	})

	t.Run("an edit without a name is refused and emits nothing", func(t *testing.T) {
		svc, _, outboxMock := setup(t)
		if _, err := svc.UpdateGuardian(ctx, testSchoolID, "grd-1", service.UpdateGuardianDTO{FirstName: "Mai"}); !errors.Is(err, domain.ErrInvalidGuardianName) {
			t.Fatalf("err = %v, want ErrInvalidGuardianName", err)
		}
		if len(outboxMock.events()) != 0 {
			t.Fatal("a refused edit emitted an event")
		}
	})

	t.Run("another school cannot edit or unlink the guardian", func(t *testing.T) {
		svc, repo, _ := setup(t)
		if _, err := svc.UpdateGuardian(ctx, otherSchoolID, "grd-1", service.UpdateGuardianDTO{FirstName: "A", LastName: "B"}); !errors.Is(err, domain.ErrGuardianNotFound) {
			t.Fatalf("edit err = %v, want ErrGuardianNotFound", err)
		}
		if err := svc.UnlinkGuardianFromStudent(ctx, otherSchoolID, "std-1", "grd-1"); !errors.Is(err, domain.ErrStudentNotFound) {
			t.Fatalf("unlink err = %v, want ErrStudentNotFound", err)
		}
		if _, ok := repo.links["std-1:grd-1"]; !ok {
			t.Fatal("the link was removed by another school")
		}
	})

	t.Run("an unlink emits member.guardian.unlinked.v1 saying the guardian had a login", func(t *testing.T) {
		svc, repo, outboxMock := setup(t)
		if err := svc.UnlinkGuardianFromStudent(ctx, testSchoolID, "std-1", "grd-1"); err != nil {
			t.Fatalf("UnlinkGuardianFromStudent() failed: %v", err)
		}
		if _, ok := repo.links["std-1:grd-1"]; ok {
			t.Fatal("the link is still there")
		}
		assertSingleEvent(t, outboxMock, domain.EventGuardianUnlinked, func(payload domain.GuardianUnlinkedPayload) {
			if payload.GuardianID != "grd-1" || payload.StudentID != "std-1" || !payload.HadLogin {
				t.Errorf("unexpected payload: %+v", payload)
			}
		})
		if err := svc.UnlinkGuardianFromStudent(ctx, testSchoolID, "std-1", "grd-1"); !errors.Is(err, domain.ErrGuardianNotFound) {
			t.Fatalf("second unlink err = %v, want ErrGuardianNotFound", err)
		}
	})
}

// Once an admin has unlinked a guardian, self-registration with the contact on the student record is
// refused at both steps, and no guardian record is left behind.
func TestLinkGuardianUser_AfterAnUnlinkCreatesNothing(t *testing.T) {
	ctx := context.Background()
	repo := newMockMemberRepository()
	svc := newMemberServiceForTest(repo)
	birth := time.Date(2014, 5, 6, 0, 0, 0, 0, time.UTC)
	repo.students["std-1"] = &domain.Student{
		ID: "std-1", SchoolID: testSchoolID, AdmissionNumber: "ADM-1", FirstName: "Kid", LastName: "Lim", DateOfBirth: &birth,
		GuardianEmail: "sam@example.com", Status: domain.StudentStatusEnrolled,
	}
	repo.guardians["grd-1"] = &domain.Guardian{ID: "grd-1", SchoolID: testSchoolID, FirstName: "Sam", LastName: "Lim", Relationship: "FATHER", Email: "sam@example.com"}
	if err := svc.LinkGuardianToStudent(ctx, testSchoolID, "std-1", service.LinkGuardianDTO{GuardianID: "grd-1", Relationship: "FATHER"}); err != nil {
		t.Fatalf("LinkGuardianToStudent() failed: %v", err)
	}
	if err := svc.UnlinkGuardianFromStudent(ctx, testSchoolID, "std-1", "grd-1"); err != nil {
		t.Fatalf("UnlinkGuardianFromStudent() failed: %v", err)
	}

	if _, matched, err := svc.VerifyGuardianClaim(ctx, testSchoolID, "ADM-1", "2014-05-06", "sam@example.com"); err != nil || matched {
		t.Errorf("VerifyGuardianClaim() after the unlink matched = %v (%v), want a refusal", matched, err)
	}
	if err := svc.LinkGuardianUser(ctx, testSchoolID, "std-1", "sam@example.com", "idp-sam", "Sam", "Lim"); !errors.Is(err, domain.ErrGuardianEmailNotOnFile) {
		t.Errorf("LinkGuardianUser() after the unlink = %v, want ErrGuardianEmailNotOnFile", err)
	}
	if len(repo.guardians) != 1 || len(repo.links) != 0 {
		t.Errorf("after the refusal there are %d guardians and %d links, want 1 and 0", len(repo.guardians), len(repo.links))
	}
}
