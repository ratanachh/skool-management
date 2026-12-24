package service_test

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/ratanachh/skool-management/internal/member/domain"
	"github.com/ratanachh/skool-management/internal/member/infrastructure"
	"github.com/ratanachh/skool-management/internal/member/service"
	memberMigrations "github.com/ratanachh/skool-management/migrations/member"
	"github.com/ratanachh/skool-management/pkg/outbox"
	"github.com/ratanachh/skool-management/pkg/testutil"
)

func TestPostgresGuardianClaim_WithTestcontainers(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping integration test in short mode")
	}
	pool, cleanup := testutil.SetupTestPostgres(t, memberMigrations.MigrationFiles)
	defer cleanup()

	ctx := context.Background()
	repo, err := infrastructure.NewPostgresMemberRepository(pool)
	if err != nil {
		t.Fatalf("Failed to initialize repository: %v", err)
	}
	svc := service.NewMemberService(repo, repo, outbox.NewStore())

	const schoolA, schoolB = "claim-school-a", "claim-school-b"
	birth := time.Date(2012, 5, 1, 0, 0, 0, 0, time.UTC)
	addStudent := func(id string, school string, admission string, email string, status domain.StudentStatus) {
		t.Helper()
		if err := repo.CreateStudent(ctx, &domain.Student{
			ID: id, SchoolID: school, AdmissionNumber: admission, FirstName: "Child", LastName: "One", Gender: "F", DateOfBirth: &birth,
			GuardianName: "Mary Morgan", GuardianEmail: email, Status: status,
		}); err != nil {
			t.Fatalf("CreateStudent(%s) failed: %v", id, err)
		}
	}
	addStudent("kid-1", schoolA, "ADM-1", "mary@example.com", domain.StudentStatusEnrolled)
	addStudent("kid-2", schoolA, "ADM-1000", "other@example.com", domain.StudentStatusEnrolled)
	addStudent("kid-3", schoolA, "ADM-3", "gone@example.com", domain.StudentStatusWithdrawn)
	addStudent("kid-9", schoolB, "ADM-9", "mary@example.com", domain.StudentStatusEnrolled)

	tests := []struct {
		name      string
		school    string
		admission string
		birth     string
		email     string
		want      string
	}{
		{name: "full match, ignoring email case", school: schoolA, admission: "ADM-1", birth: "2012-05-01", email: "MARY@example.com", want: "kid-1"},
		{name: "partial admission number doesn't match", school: schoolA, admission: "ADM", birth: "2012-05-01", email: "mary@example.com"},
		{name: "wrong date of birth", school: schoolA, admission: "ADM-1", birth: "2012-05-02", email: "mary@example.com"},
		{name: "unparseable date of birth", school: schoolA, admission: "ADM-1", birth: "yesterday", email: "mary@example.com"},
		{name: "another child's guardian", school: schoolA, admission: "ADM-1000", birth: "2012-05-01", email: "mary@example.com"},
		{name: "withdrawn student", school: schoolA, admission: "ADM-3", birth: "2012-05-01", email: "gone@example.com"},
		{name: "another school's child", school: schoolA, admission: "ADM-9", birth: "2012-05-01", email: "mary@example.com"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			studentID, matched, err := svc.VerifyGuardianClaim(ctx, tt.school, tt.admission, tt.birth, tt.email)
			if err != nil {
				t.Fatalf("VerifyGuardianClaim failed: %v", err)
			}
			if matched != (tt.want != "") || studentID != tt.want {
				t.Errorf("got %q (matched %v), want %q", studentID, matched, tt.want)
			}
		})
	}

	// Linking creates the guardian record, and the portal then finds the child through the account.
	if err := svc.LinkGuardianUser(ctx, schoolA, "kid-1", "mary@example.com", "idp-mary", "Mary", "Morgan"); err != nil {
		t.Fatalf("LinkGuardianUser failed: %v", err)
	}
	children, err := svc.ListMyChildren(ctx, schoolA, "idp-mary")
	if err != nil {
		t.Fatalf("ListMyChildren failed: %v", err)
	}
	if len(children) != 1 || children[0].ID != "kid-1" {
		t.Errorf("children = %+v, want kid-1", children)
	}

	// Linking again, now that a record exists, can't take it over for a different account.
	if err := svc.LinkGuardianUser(ctx, schoolA, "kid-1", "mary@example.com", "idp-attacker", "A", "B"); err == nil {
		t.Error("a guardian's account was replaced")
	}
}

func TestPostgresGuardianAccountLinks_WithTestcontainers(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping integration test in short mode")
	}
	pool, cleanup := testutil.SetupTestPostgres(t, memberMigrations.MigrationFiles)
	defer cleanup()

	ctx := context.Background()
	repo, err := infrastructure.NewPostgresMemberRepository(pool)
	if err != nil {
		t.Fatalf("Failed to initialize repository: %v", err)
	}
	svc := service.NewMemberService(repo, repo, outbox.NewStore())

	const schoolA, schoolB = "link-school-a", "link-school-b"
	birth := time.Date(2013, 2, 3, 0, 0, 0, 0, time.UTC)
	for _, s := range []*domain.Student{
		{ID: "lk-a1", SchoolID: schoolA, AdmissionNumber: "LK-1", FirstName: "Kid", LastName: "One", Gender: "M", DateOfBirth: &birth, GuardianName: "Sam", GuardianEmail: "sam@example.com", Status: domain.StudentStatusEnrolled},
		{ID: "lk-a2", SchoolID: schoolA, AdmissionNumber: "LK-2", FirstName: "Kid", LastName: "Two", Gender: "F", DateOfBirth: &birth, GuardianName: "Pat", GuardianEmail: "pat@example.com", Status: domain.StudentStatusEnrolled},
		{ID: "lk-b1", SchoolID: schoolB, AdmissionNumber: "LK-9", FirstName: "Kid", LastName: "Far", Gender: "F", DateOfBirth: &birth, GuardianName: "Sam", GuardianEmail: "sam@example.com", Status: domain.StudentStatusEnrolled},
	} {
		if err := repo.CreateStudent(ctx, s); err != nil {
			t.Fatalf("CreateStudent(%s): %v", s.ID, err)
		}
	}

	t.Run("a student of another school cannot be linked through this school", func(t *testing.T) {
		if err := svc.LinkGuardianUser(ctx, schoolA, "lk-b1", "sam@example.com", "idp-sam", "Sam", "Far"); err == nil {
			t.Errorf("school A linked a parent to school B's student")
		}
		if children, _ := svc.ListMyChildren(ctx, schoolB, "idp-sam"); len(children) != 0 {
			t.Errorf("school B now shows children %+v to the account", children)
		}
	})

	t.Run("a parent account is linked only with the guardian email on file", func(t *testing.T) {
		if err := svc.LinkGuardianUser(ctx, schoolA, "lk-a2", "stranger@example.com", "idp-stranger", "Str", "Anger"); err == nil {
			t.Errorf("an account with an email not on file was linked as the student's guardian")
		}
		if children, _ := svc.ListMyChildren(ctx, schoolA, "idp-stranger"); len(children) != 0 {
			t.Errorf("the stranger's account now sees %+v", children)
		}
	})

	t.Run("parallel links of one parent create one guardian record", func(t *testing.T) {
		const callers = 6
		var wg sync.WaitGroup
		errs := make([]error, callers)
		start := make(chan struct{})
		for i := range callers {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				<-start
				errs[i] = svc.LinkGuardianUser(ctx, schoolA, "lk-a1", "sam@example.com", "idp-sam-a", "Sam", "One")
			}(i)
		}
		close(start)
		wg.Wait()
		for i, err := range errs {
			if err != nil {
				t.Errorf("sign-up %d of the same account failed: %v, want linked", i, err)
			}
		}
		guardians, err := repo.ListStudentGuardians(ctx, schoolA, "lk-a1")
		if err != nil {
			t.Fatalf("ListStudentGuardians: %v", err)
		}
		if len(guardians) != 1 {
			t.Errorf("student has %d guardian records after %d parallel links, want 1", len(guardians), callers)
		}
	})
}

// Unlinking a guardian with a parent account ends that account's access to the child at once, in the
// real database: the parent's child list and the access check other services make both drop it.
func TestPostgresGuardianUnlink_EndsTheParentsAccess_WithTestcontainers(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping integration test in short mode")
	}
	pool, cleanup := testutil.SetupTestPostgres(t, memberMigrations.MigrationFiles)
	defer cleanup()

	ctx := context.Background()
	repo, err := infrastructure.NewPostgresMemberRepository(pool)
	if err != nil {
		t.Fatalf("Failed to initialize repository: %v", err)
	}
	svc := service.NewMemberService(repo, repo, outbox.NewStore())

	const school, other = "unlink-school", "unlink-other"
	birth := time.Date(2014, 5, 6, 0, 0, 0, 0, time.UTC)
	for _, s := range []*domain.Student{
		{ID: "un-1", SchoolID: school, AdmissionNumber: "UN-1", FirstName: "Kid", LastName: "One", Gender: "M", DateOfBirth: &birth, GuardianName: "Sam", GuardianEmail: "sam@example.com", Status: domain.StudentStatusEnrolled},
		{ID: "un-2", SchoolID: school, AdmissionNumber: "UN-2", FirstName: "Kid", LastName: "Two", Gender: "F", DateOfBirth: &birth, GuardianName: "Sam", GuardianEmail: "sam@example.com", Status: domain.StudentStatusEnrolled},
	} {
		if err := repo.CreateStudent(ctx, s); err != nil {
			t.Fatalf("CreateStudent(%s): %v", s.ID, err)
		}
	}
	if err := svc.LinkGuardianUser(ctx, school, "un-1", "sam@example.com", "idp-sam", "Sam", "Lim"); err != nil {
		t.Fatalf("LinkGuardianUser: %v", err)
	}
	guardian, err := repo.GetGuardianByUserID(ctx, school, "idp-sam")
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.LinkGuardianToStudent(ctx, school, "un-2", service.LinkGuardianDTO{GuardianID: guardian.ID, Relationship: "FATHER"}); err != nil {
		t.Fatalf("LinkGuardianToStudent: %v", err)
	}
	if children, _ := svc.ListMyChildren(ctx, school, "idp-sam"); len(children) != 2 {
		t.Fatalf("before unlinking the parent sees %d children, want 2", len(children))
	}

	if err := svc.UnlinkGuardianFromStudent(ctx, other, "un-1", guardian.ID); err == nil {
		t.Fatal("another school unlinked the guardian")
	}
	if err := svc.UnlinkGuardianFromStudent(ctx, school, "un-1", guardian.ID); err != nil {
		t.Fatalf("UnlinkGuardianFromStudent: %v", err)
	}

	children, err := svc.ListMyChildren(ctx, school, "idp-sam")
	if err != nil || len(children) != 1 || children[0].ID != "un-2" {
		t.Fatalf("after unlinking the parent sees %+v (%v), want only un-2", children, err)
	}
	authorized, err := svc.ResolveAuthorizedStudents(ctx, school, "idp-sam")
	if err != nil {
		t.Fatalf("ResolveAuthorizedStudents: %v", err)
	}
	for _, id := range authorized.StudentIDs {
		if id == "un-1" {
			t.Fatalf("the access check still grants the unlinked child: %v", authorized)
		}
	}
}

// Unlinking is final until an admin links again: self-registration with the details still on the
// student record neither matches nor creates a guardian, in the real database.
func TestPostgresGuardianUnlink_SelfRegistrationCannotLinkAgain_WithTestcontainers(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping integration test in short mode")
	}
	pool, cleanup := testutil.SetupTestPostgres(t, memberMigrations.MigrationFiles)
	defer cleanup()

	ctx := context.Background()
	repo, err := infrastructure.NewPostgresMemberRepository(pool)
	if err != nil {
		t.Fatalf("Failed to initialize repository: %v", err)
	}
	svc := service.NewMemberService(repo, repo, outbox.NewStore())

	const school, recordEmail = "relink-school", "sam@example.com"
	birth := time.Date(2014, 5, 6, 0, 0, 0, 0, time.UTC)
	tests := []struct {
		name          string
		studentID     string
		guardianEmail string
		guardianLogin string
	}{
		{name: "guardian without a login, same email as the student record", studentID: "rl-1", guardianEmail: recordEmail},
		{name: "guardian without a login, another email on the student record", studentID: "rl-2", guardianEmail: "sam.new@example.com"},
		{name: "guardian without an email", studentID: "rl-3"},
		{name: "guardian with a login, another email on the student record", studentID: "rl-4", guardianEmail: "sam.login@example.com", guardianLogin: "idp-old"},
	}
	for i, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			admission, newLogin := "RL-"+tt.studentID, "idp-new-"+tt.studentID
			if err := repo.CreateStudent(ctx, &domain.Student{
				ID: tt.studentID, SchoolID: school, AdmissionNumber: admission, FirstName: "Kid", LastName: "Lim", Gender: "M",
				DateOfBirth: &birth, GuardianName: "Sam", GuardianEmail: recordEmail, Status: domain.StudentStatusEnrolled,
			}); err != nil {
				t.Fatalf("CreateStudent: %v", err)
			}
			if _, matched, err := svc.VerifyGuardianClaim(ctx, school, admission, "2014-05-06", recordEmail); err != nil || !matched {
				t.Fatalf("before the unlink the claim matched = %v (%v), want true", matched, err)
			}
			guardian := &domain.Guardian{
				ID: "rl-g" + tt.studentID, SchoolID: school, UserID: tt.guardianLogin, FirstName: "Sam", LastName: "Lim",
				Relationship: "FATHER", Email: tt.guardianEmail, Phone: fmt.Sprintf("+8551200%d", i),
			}
			if err := repo.CreateGuardian(ctx, guardian); err != nil {
				t.Fatalf("CreateGuardian: %v", err)
			}
			link := service.LinkGuardianDTO{GuardianID: guardian.ID, Relationship: "FATHER"}
			if err := svc.LinkGuardianToStudent(ctx, school, tt.studentID, link); err != nil {
				t.Fatalf("LinkGuardianToStudent: %v", err)
			}
			if err := svc.UnlinkGuardianFromStudent(ctx, school, tt.studentID, guardian.ID); err != nil {
				t.Fatalf("UnlinkGuardianFromStudent: %v", err)
			}

			if _, matched, err := svc.VerifyGuardianClaim(ctx, school, admission, "2014-05-06", recordEmail); err != nil || matched {
				t.Errorf("after the unlink the claim matched = %v (%v), want a refusal", matched, err)
			}
			if err := svc.LinkGuardianUser(ctx, school, tt.studentID, recordEmail, newLogin, "Sam", "Lim"); !errors.Is(err, domain.ErrGuardianEmailNotOnFile) {
				t.Errorf("LinkGuardianUser() after the unlink = %v, want ErrGuardianEmailNotOnFile", err)
			}
			if guardians, err := repo.ListStudentGuardians(ctx, school, tt.studentID); err != nil || len(guardians) != 0 {
				t.Errorf("the student has %d guardians (%v), want none", len(guardians), err)
			}
			// The refused account has no guardian profile, so it sees no child at all.
			if children, err := svc.ListMyChildren(ctx, school, newLogin); !errors.Is(err, domain.ErrGuardianNotFound) || len(children) != 0 {
				t.Errorf("the new account sees %d children (%v), want none and ErrGuardianNotFound", len(children), err)
			}

			// An admin linking the guardian again lets that guardian register.
			if tt.guardianEmail == "" || tt.guardianLogin != "" {
				return
			}
			if err := svc.LinkGuardianToStudent(ctx, school, tt.studentID, link); err != nil {
				t.Fatalf("LinkGuardianToStudent again: %v", err)
			}
			if err := svc.LinkGuardianUser(ctx, school, tt.studentID, tt.guardianEmail, newLogin, "Sam", "Lim"); err != nil {
				t.Errorf("LinkGuardianUser() after the admin linked again = %v", err)
			}
			if children, err := svc.ListMyChildren(ctx, school, newLogin); err != nil || len(children) != 1 {
				t.Errorf("after the admin linked again the account sees %d children (%v), want 1", len(children), err)
			}
		})
	}
}
