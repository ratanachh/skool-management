package infrastructure_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/ratanachh/skool-management/internal/member/domain"
	"github.com/ratanachh/skool-management/internal/member/infrastructure"
)

func addGuardian(t *testing.T, repo *infrastructure.PostgresMemberRepository, id string, school string, userID string, last string) {
	t.Helper()
	now := time.Now()
	if err := repo.CreateGuardian(context.Background(), &domain.Guardian{
		ID: id, SchoolID: school, UserID: userID, FirstName: "Guard", LastName: last, Relationship: "MOTHER",
		Email: id + "@example.com", Phone: "+855-" + id, Address: "Street " + id, CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("CreateGuardian(%s) failed: %v", id, err)
	}
}

func addBareStudent(t *testing.T, repo *infrastructure.PostgresMemberRepository, id string, school string, class string) {
	t.Helper()
	if err := repo.CreateStudent(context.Background(), &domain.Student{
		ID: id, SchoolID: school, AdmissionNumber: "ADM-" + id, FirstName: "Kid", LastName: id, Gender: "F",
		ClassID: class, Status: domain.StudentStatusEnrolled, GuardianName: "Guardian",
	}); err != nil {
		t.Fatalf("CreateStudent(%s) failed: %v", id, err)
	}
}

func linkGuardian(t *testing.T, repo *infrastructure.PostgresMemberRepository, id string, school string, studentID string, guardianID string) {
	t.Helper()
	now := time.Now()
	if err := repo.LinkStudentGuardian(context.Background(), &domain.StudentGuardian{
		ID: id, SchoolID: school, StudentID: studentID, GuardianID: guardianID, Relationship: "MOTHER", CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("LinkStudentGuardian(%s) failed: %v", id, err)
	}
}

func TestPostgresGuardianRepository_SchoolScoping(t *testing.T) {
	repo, pool := newMemberRepoAndPool(t)
	ctx := context.Background()
	const schoolA, schoolB = "grd-school-a", "grd-school-b"
	addGuardian(t, repo, "g-a1", schoolA, "parent-a1", "Lim")
	addGuardian(t, repo, "g-a2", schoolA, "", "Chan")
	addGuardian(t, repo, "g-b1", schoolB, "parent-b1", "Lim")
	addBareStudent(t, repo, "gs-a1", schoolA, "c1")
	addBareStudent(t, repo, "gs-a2", schoolA, "c1")
	addBareStudent(t, repo, "gs-b1", schoolB, "c1")
	linkGuardian(t, repo, "gl-a1", schoolA, "gs-a1", "g-a1")
	linkGuardian(t, repo, "gl-a2", schoolA, "gs-a2", "g-a1")
	linkGuardian(t, repo, "gl-b1", schoolB, "gs-b1", "g-b1")

	t.Run("a login already linked to a guardian of the school is refused cleanly", func(t *testing.T) {
		now := time.Now()
		err := repo.CreateGuardian(ctx, &domain.Guardian{
			ID: "g-a1-again", SchoolID: schoolA, UserID: "parent-a1", FirstName: "Guard", LastName: "Again",
			Relationship: "MOTHER", CreatedAt: now, UpdatedAt: now,
		})
		if !errors.Is(err, domain.ErrGuardianLoginTaken) {
			t.Errorf("CreateGuardian with a linked login = %v, want ErrGuardianLoginTaken", err)
		}
		g, err := repo.GetGuardian(ctx, schoolA, "g-a2")
		if err != nil {
			t.Fatalf("GetGuardian(g-a2): %v", err)
		}
		g.UserID = "parent-a1"
		if err := repo.UpdateGuardian(ctx, g); !errors.Is(err, domain.ErrGuardianLoginTaken) {
			t.Errorf("UpdateGuardian to a linked login = %v, want ErrGuardianLoginTaken", err)
		}
	})

	t.Run("reads by id and login stay in the school", func(t *testing.T) {
		if g, err := repo.GetGuardian(ctx, schoolA, "g-a1"); err != nil || g.Address != "Street g-a1" {
			t.Errorf("GetGuardian own = %+v, %v", g, err)
		}
		if _, err := repo.GetGuardian(ctx, schoolA, "g-b1"); !errors.Is(err, domain.ErrGuardianNotFound) {
			t.Errorf("GetGuardian of another school: err = %v, want ErrGuardianNotFound", err)
		}
		if _, err := repo.GetGuardianByUserID(ctx, schoolA, "parent-b1"); err == nil {
			t.Errorf("GetGuardianByUserID found another school's login")
		}
		if g, err := repo.GetGuardianByUserID(ctx, schoolA, "parent-a1"); err != nil || g.ID != "g-a1" {
			t.Errorf("GetGuardianByUserID own = %+v, %v", g, err)
		}
	})

	t.Run("the guardian list and search stay in the school", func(t *testing.T) {
		all, err := repo.ListGuardians(ctx, schoolA, "")
		if err != nil || len(all) != 2 {
			t.Errorf("ListGuardians = %d rows, %v; want 2", len(all), err)
		}
		lims, err := repo.ListGuardians(ctx, schoolA, "lim")
		if err != nil || len(lims) != 1 || lims[0].ID != "g-a1" {
			t.Errorf("ListGuardians(lim) = %+v, %v; want only g-a1", lims, err)
		}
	})

	t.Run("links read back in both directions within the school", func(t *testing.T) {
		guardians, err := repo.ListStudentGuardians(ctx, schoolA, "gs-a1")
		if err != nil || len(guardians) != 1 || guardians[0].ID != "g-a1" {
			t.Errorf("ListStudentGuardians = %+v, %v", guardians, err)
		}
		children, err := repo.ListGuardianStudents(ctx, schoolA, "g-a1")
		if err != nil || len(children) != 2 {
			t.Errorf("ListGuardianStudents = %d, %v; want 2", len(children), err)
		}
		if g, _ := repo.ListStudentGuardians(ctx, schoolA, "gs-b1"); len(g) != 0 {
			t.Errorf("ListStudentGuardians of another school's student = %+v", g)
		}
		if s, _ := repo.ListGuardianStudents(ctx, schoolA, "g-b1"); len(s) != 0 {
			t.Errorf("ListGuardianStudents of another school's guardian = %+v", s)
		}
	})

	t.Run("relinking the same pair updates it instead of duplicating", func(t *testing.T) {
		now := time.Now()
		if err := repo.LinkStudentGuardian(ctx, &domain.StudentGuardian{
			ID: "gl-a1-again", SchoolID: schoolA, StudentID: "gs-a1", GuardianID: "g-a1", Relationship: "FATHER", IsPrimary: true, CreatedAt: now, UpdatedAt: now,
		}); err != nil {
			t.Fatalf("relink: %v", err)
		}
		if g, _ := repo.ListStudentGuardians(ctx, schoolA, "gs-a1"); len(g) != 1 {
			t.Errorf("relink left %d guardians, want 1", len(g))
		}
	})

	t.Run("an update cannot reach another school's guardian", func(t *testing.T) {
		victim, err := repo.GetGuardian(ctx, schoolB, "g-b1")
		if err != nil {
			t.Fatalf("GetGuardian: %v", err)
		}
		hijack := *victim
		hijack.SchoolID = schoolA
		hijack.UserID = "parent-a1"
		_ = repo.UpdateGuardian(ctx, &hijack)
		if after, _ := repo.GetGuardian(ctx, schoolB, "g-b1"); after.UserID != "parent-b1" {
			t.Errorf("school B's guardian login changed to %q", after.UserID)
		}
	})

	t.Run("a link cannot join or change records of another school", func(t *testing.T) {
		now := time.Now()
		crossing := []*domain.StudentGuardian{
			{ID: "gl-cross-1", SchoolID: schoolA, StudentID: "gs-b1", GuardianID: "g-a1", CreatedAt: now, UpdatedAt: now},
			{ID: "gl-cross-2", SchoolID: schoolA, StudentID: "gs-a1", GuardianID: "g-b1", CreatedAt: now, UpdatedAt: now},
			{ID: "gl-cross-3", SchoolID: schoolA, StudentID: "gs-b1", GuardianID: "g-b1", Relationship: "STRANGER", IsPrimary: true, CreatedAt: now, UpdatedAt: now},
		}
		for _, link := range crossing {
			if err := repo.LinkStudentGuardian(ctx, link); err == nil {
				t.Errorf("link %s (school %s, student %s, guardian %s) was stored", link.ID, link.SchoolID, link.StudentID, link.GuardianID)
			}
		}
	})

	t.Run("a link of another school is never updated through this school", func(t *testing.T) {
		// A link stored under school B before links were school-checked, joining school A records.
		if _, err := pool.Exec(ctx, `INSERT INTO student_guardians (id, school_id, student_id, guardian_id, relationship, is_primary)
			VALUES ('gl-legacy', $1, 'gs-a2', 'g-a2', 'MOTHER', FALSE)`, schoolB); err != nil {
			t.Fatalf("insert legacy link: %v", err)
		}
		now := time.Now()
		err := repo.LinkStudentGuardian(ctx, &domain.StudentGuardian{ID: "gl-upsert", SchoolID: schoolA, StudentID: "gs-a2", GuardianID: "g-a2",
			Relationship: "STRANGER", IsPrimary: true, CreatedAt: now, UpdatedAt: now})
		if err == nil {
			t.Errorf("the upsert reported success on another school's link")
		}
		var school, relationship string
		var primary bool
		if err := pool.QueryRow(ctx, `SELECT school_id, relationship, is_primary FROM student_guardians WHERE student_id = 'gs-a2' AND guardian_id = 'g-a2'`).
			Scan(&school, &relationship, &primary); err != nil {
			t.Fatalf("read link: %v", err)
		}
		if school != schoolB || relationship != "MOTHER" || primary {
			t.Errorf("school B's link became %s/%s/%v", school, relationship, primary)
		}
	})

	t.Run("guardians of students are listed once each, within the school", func(t *testing.T) {
		got, err := repo.ListGuardiansOfStudents(ctx, schoolA, []string{"gs-a1", "gs-a2", "gs-b1"})
		if err != nil {
			t.Fatalf("ListGuardiansOfStudents: %v", err)
		}
		ids := make([]string, 0, len(got))
		for _, g := range got {
			ids = append(ids, g.ID)
		}
		if strings.Join(ids, ",") != "g-a1" {
			t.Errorf("guardians = %v, want only g-a1 (once)", ids)
		}
		if none, err := repo.ListGuardiansOfStudents(ctx, schoolA, nil); err != nil || len(none) != 0 {
			t.Errorf("no students = %v, %v; want none", none, err)
		}
	})

	t.Run("one login cannot be linked to guardian records twice", func(t *testing.T) {
		second, err := repo.GetGuardian(ctx, schoolA, "g-a2")
		if err != nil {
			t.Fatalf("GetGuardian: %v", err)
		}
		second.UserID = "parent-a1"
		if err := repo.UpdateGuardian(ctx, second); err == nil {
			t.Errorf("a second guardian record took a login already linked to g-a1")
		}
	})
}

// Student user links name only users of the asked school: a student or guardian of another school,
// a guardian without a login and a student with no linked user are never returned.
func TestPostgresGuardianRepository_StudentUserLinksStayInTheSchool(t *testing.T) {
	repo, _ := newMemberRepoAndPool(t)
	ctx := context.Background()
	const schoolA, schoolB = "links-school-a", "links-school-b"
	addStudentWithUser := func(id string, school string, userID string) {
		t.Helper()
		if err := repo.CreateStudent(ctx, &domain.Student{
			ID: id, SchoolID: school, UserID: userID, AdmissionNumber: "ADM-" + id, FirstName: "Kid", LastName: id,
			Gender: "F", ClassID: "c1", Status: domain.StudentStatusEnrolled, GuardianName: "Guardian",
		}); err != nil {
			t.Fatalf("CreateStudent(%s): %v", id, err)
		}
	}
	addStudentWithUser("ls-a1", schoolA, "stu-a1")
	addStudentWithUser("ls-a2", schoolA, "")
	addStudentWithUser("ls-a3", schoolA, "")
	addStudentWithUser("ls-b1", schoolB, "stu-b1")
	addGuardian(t, repo, "lg-a1", schoolA, "par-a1", "Lim")
	addGuardian(t, repo, "lg-a2", schoolA, "par-a2", "Chan")
	addGuardian(t, repo, "lg-a3", schoolA, "", "Nologin")
	addGuardian(t, repo, "lg-b1", schoolB, "par-b1", "Lim")
	linkGuardian(t, repo, "ll-a1", schoolA, "ls-a1", "lg-a1")
	linkGuardian(t, repo, "ll-a2", schoolA, "ls-a1", "lg-a2")
	linkGuardian(t, repo, "ll-a3", schoolA, "ls-a2", "lg-a1")
	linkGuardian(t, repo, "ll-a4", schoolA, "ls-a3", "lg-a3")
	linkGuardian(t, repo, "ll-b1", schoolB, "ls-b1", "lg-b1")

	links, err := repo.ListStudentUserLinks(ctx, schoolA, []string{"ls-a1", "ls-a2", "ls-a3", "ls-b1", "missing"})
	if err != nil {
		t.Fatalf("ListStudentUserLinks: %v", err)
	}
	want := []domain.StudentUserLinks{
		{StudentID: "ls-a1", StudentUserID: "stu-a1", GuardianUserIDs: []string{"par-a1", "par-a2"}},
		{StudentID: "ls-a2", StudentUserID: "", GuardianUserIDs: []string{"par-a1"}},
	}
	if len(links) != len(want) {
		t.Fatalf("links = %+v, want %+v", links, want)
	}
	for i := range want {
		if links[i].StudentID != want[i].StudentID || links[i].StudentUserID != want[i].StudentUserID ||
			strings.Join(links[i].GuardianUserIDs, ",") != strings.Join(want[i].GuardianUserIDs, ",") {
			t.Errorf("links[%d] = %+v, want %+v", i, links[i], want[i])
		}
	}

	other, err := repo.ListStudentUserLinks(ctx, schoolB, []string{"ls-a1"})
	if err != nil || len(other) != 0 {
		t.Errorf("school B asking for a school A student = %+v, %v; want nothing", other, err)
	}
}

func TestPostgresGuardianRepository_UnlinkAndPrimaryStayInTheSchool(t *testing.T) {
	repo, _ := newMemberRepoAndPool(t)
	ctx := context.Background()
	const schoolA, schoolB = "unl-school-a", "unl-school-b"
	addGuardian(t, repo, "u-mom", schoolA, "parent-u-mom", "Lim")
	addGuardian(t, repo, "u-dad", schoolA, "", "Lim")
	addGuardian(t, repo, "u-far", schoolB, "parent-u-far", "Far")
	addBareStudent(t, repo, "us-a1", schoolA, "c1")
	addBareStudent(t, repo, "us-a2", schoolA, "c1")
	addBareStudent(t, repo, "us-b1", schoolB, "c1")
	linkGuardian(t, repo, "ul-mom-1", schoolA, "us-a1", "u-mom")
	linkGuardian(t, repo, "ul-mom-2", schoolA, "us-a2", "u-mom")
	linkGuardian(t, repo, "ul-far", schoolB, "us-b1", "u-far")
	now := time.Now()
	if err := repo.LinkStudentGuardian(ctx, &domain.StudentGuardian{ID: "ul-dad-1", SchoolID: schoolA, StudentID: "us-a1", GuardianID: "u-dad", Relationship: "FATHER", IsPrimary: true, CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}

	t.Run("another school cannot unlink a link", func(t *testing.T) {
		if err := repo.UnlinkStudentGuardian(ctx, schoolA, "us-b1", "u-far"); !errors.Is(err, domain.ErrGuardianNotFound) {
			t.Fatalf("err = %v, want ErrGuardianNotFound", err)
		}
		if guardians, _ := repo.ListStudentGuardians(ctx, schoolB, "us-b1"); len(guardians) != 1 {
			t.Fatalf("school B's link is gone: %v", guardians)
		}
	})

	t.Run("another school cannot change who is primary", func(t *testing.T) {
		if err := repo.ClearOtherPrimaryGuardians(ctx, schoolB, "us-a1", "none"); err != nil {
			t.Fatal(err)
		}
		guardians, _ := repo.ListStudentGuardians(ctx, schoolA, "us-a1")
		if len(guardians) != 2 || guardians[0].ID != "u-dad" || !guardians[0].IsPrimary {
			t.Fatalf("the father must still be primary: %+v", guardians)
		}
	})

	t.Run("clearing keeps only the named guardian primary for that student", func(t *testing.T) {
		if err := repo.LinkStudentGuardian(ctx, &domain.StudentGuardian{ID: "ul-mom-1b", SchoolID: schoolA, StudentID: "us-a1", GuardianID: "u-mom", Relationship: "MOTHER", IsPrimary: true, CreatedAt: now, UpdatedAt: now}); err != nil {
			t.Fatal(err)
		}
		if err := repo.ClearOtherPrimaryGuardians(ctx, schoolA, "us-a1", "u-mom"); err != nil {
			t.Fatal(err)
		}
		guardians, _ := repo.ListStudentGuardians(ctx, schoolA, "us-a1")
		primary := map[string]bool{}
		for _, g := range guardians {
			primary[g.ID] = g.IsPrimary
		}
		if !primary["u-mom"] || primary["u-dad"] {
			t.Fatalf("primary = %v, want only the mother", primary)
		}
	})

	t.Run("unlinking ends the parent's link to that child only", func(t *testing.T) {
		if err := repo.UnlinkStudentGuardian(ctx, schoolA, "us-a1", "u-mom"); err != nil {
			t.Fatalf("UnlinkStudentGuardian() failed: %v", err)
		}
		children, err := repo.ListGuardianStudents(ctx, schoolA, "u-mom")
		if err != nil || len(children) != 1 || children[0].ID != "us-a2" {
			t.Fatalf("children = %v (%v), want only us-a2", children, err)
		}
		if err := repo.UnlinkStudentGuardian(ctx, schoolA, "us-a1", "u-mom"); !errors.Is(err, domain.ErrGuardianNotFound) {
			t.Fatalf("second unlink err = %v, want ErrGuardianNotFound", err)
		}
		if _, err := repo.GetGuardian(ctx, schoolA, "u-mom"); err != nil {
			t.Fatalf("the guardian record must stay: %v", err)
		}
	})
}

func TestPostgresGuardianRepository_DetailsUpdateKeepsTheLoginAndTheSchool(t *testing.T) {
	repo, _ := newMemberRepoAndPool(t)
	ctx := context.Background()
	const schoolA, schoolB = "det-school-a", "det-school-b"
	addGuardian(t, repo, "d-a", schoolA, "", "Lim")
	addGuardian(t, repo, "d-b", schoolB, "parent-d-b", "Far")

	// A parent registers after the admin opened the edit: the login lands between read and write.
	read, err := repo.GetGuardian(ctx, schoolA, "d-a")
	if err != nil {
		t.Fatal(err)
	}
	registered := *read
	registered.UserID = "parent-d-a"
	if err := repo.UpdateGuardian(ctx, &registered); err != nil {
		t.Fatal(err)
	}
	read.LastName, read.Phone, read.UserID = "Lim-Sok", "+855-77", ""
	if err := repo.UpdateGuardianDetails(ctx, read); err != nil {
		t.Fatalf("UpdateGuardianDetails() failed: %v", err)
	}
	got, err := repo.GetGuardian(ctx, schoolA, "d-a")
	if err != nil || got.LastName != "Lim-Sok" || got.Phone != "+855-77" || got.UserID != "parent-d-a" {
		t.Fatalf("guardian = %+v (%v); want the new details and the parent's login kept", got, err)
	}

	intruder := &domain.Guardian{ID: "d-b", SchoolID: schoolA, FirstName: "Taken", LastName: "Over"}
	if err := repo.UpdateGuardianDetails(ctx, intruder); !errors.Is(err, domain.ErrGuardianNotFound) {
		t.Fatalf("err = %v, want ErrGuardianNotFound for another school's guardian", err)
	}
	if far, _ := repo.GetGuardian(ctx, schoolB, "d-b"); far.FirstName != "Guard" || far.LastName != "Far" {
		t.Fatalf("school B's guardian changed: %+v", far)
	}
}
