package infrastructure_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/ratanachh/skool-management/internal/member/domain"
)

func TestPostgresStudentProgressionRepository_SchoolScoping(t *testing.T) {
	repo, pool := newMemberRepoAndPool(t)
	ctx := context.Background()
	const schoolA, schoolB = "prog-school-a", "prog-school-b"
	addBareStudent(t, repo, "ps-a1", schoolA, "c7")
	addBareStudent(t, repo, "ps-a2", schoolA, "c7")
	addBareStudent(t, repo, "ps-b1", schoolB, "c7")

	record := func(id string, school string, studentID string, created time.Time) error {
		return repo.RecordProgression(ctx, &domain.StudentProgression{
			ID: id, SchoolID: school, StudentID: studentID, FromClassID: "c7", ToClassID: "c8",
			Action: domain.ProgressionActionPromoted, Notes: "end of year", ProcessedBy: "admin", CreatedAt: created,
		})
	}
	base := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	if err := record("pg-a1-old", schoolA, "ps-a1", base); err != nil {
		t.Fatalf("RecordProgression: %v", err)
	}
	if err := record("pg-a1-new", schoolA, "ps-a1", base.Add(time.Hour)); err != nil {
		t.Fatalf("RecordProgression: %v", err)
	}
	if err := record("pg-b1", schoolB, "ps-b1", base); err != nil {
		t.Fatalf("RecordProgression: %v", err)
	}

	t.Run("a second promotion into the same academic year is refused by the database", func(t *testing.T) {
		promote := func(id string, year string, action domain.ProgressionAction) error {
			return repo.RecordProgression(ctx, &domain.StudentProgression{
				ID: id, SchoolID: schoolA, StudentID: "ps-a2", ToAcademicYearID: year, FromClassID: "c7", ToClassID: "c8",
				Action: action, ProcessedBy: "admin", CreatedAt: base,
			})
		}
		if err := promote("pg-a2-y27", "ay-27", domain.ProgressionActionPromoted); err != nil {
			t.Fatalf("first promotion: %v", err)
		}
		if err := promote("pg-a2-y27-again", "ay-27", domain.ProgressionActionPromoted); !errors.Is(err, domain.ErrAlreadyPromoted) {
			t.Errorf("second promotion into ay-27 = %v, want ErrAlreadyPromoted", err)
		}
		if err := promote("pg-a2-y27-retain", "ay-27", domain.ProgressionActionRetained); err != nil {
			t.Errorf("a retention into ay-27 = %v, want recorded", err)
		}
		if err := promote("pg-a2-y28", "ay-28", domain.ProgressionActionPromoted); err != nil {
			t.Errorf("a promotion into the next year = %v, want recorded", err)
		}
	})

	t.Run("a student's history is newest first and named", func(t *testing.T) {
		list, err := repo.ListStudentProgressions(ctx, schoolA, "ps-a1")
		if err != nil || len(list) != 2 || list[0].ID != "pg-a1-new" || list[0].StudentName != "Kid ps-a1" {
			t.Errorf("ListStudentProgressions = %+v, %v", list, err)
		}
	})

	t.Run("another school's history is not listed", func(t *testing.T) {
		if list, err := repo.ListStudentProgressions(ctx, schoolA, "ps-b1"); err != nil || len(list) != 0 {
			t.Errorf("ListStudentProgressions(other school's student) = %+v, %v", list, err)
		}
	})

	t.Run("a batch update moves only the school's students", func(t *testing.T) {
		if err := repo.BatchUpdateClassSection(ctx, schoolA, []string{"ps-a2", "ps-b1"}, "ay-2027", "c8", "s8", domain.StudentStatusPromoted); err != nil {
			t.Fatalf("BatchUpdateClassSection: %v", err)
		}
		if s, _ := repo.GetStudent(ctx, schoolA, "ps-a2"); s.ClassID != "c8" || s.Status != domain.StudentStatusPromoted {
			t.Errorf("own student = %+v", s)
		}
		if s, _ := repo.GetStudent(ctx, schoolB, "ps-b1"); s.ClassID != "c7" || s.Status != domain.StudentStatusEnrolled {
			t.Errorf("another school's student moved: %+v", s)
		}
	})

	t.Run("a progression cannot be recorded on another school's student", func(t *testing.T) {
		if err := record("pg-cross", schoolA, "ps-b1", base); err == nil {
			t.Errorf("a school A progression was stored on school B's student")
		}
		// A row stored under school A on school B's student before rows were school-checked.
		if _, err := pool.Exec(ctx, `INSERT INTO student_progressions (id, school_id, student_id, action, created_at)
			VALUES ('pg-legacy', $1, 'ps-b1', $2, NOW())`, schoolA, string(domain.ProgressionActionPromoted)); err != nil {
			t.Fatalf("insert legacy row: %v", err)
		}
		list, err := repo.ListStudentProgressions(ctx, schoolA, "ps-b1")
		if err != nil {
			t.Fatalf("list: %v", err)
		}
		for _, p := range list {
			if p.StudentName != "" {
				t.Errorf("school A reads school B's student name %q through its history", p.StudentName)
			}
		}
	})
}
