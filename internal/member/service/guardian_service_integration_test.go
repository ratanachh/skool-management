package service_test

import (
	"context"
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
