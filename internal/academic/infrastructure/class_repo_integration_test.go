package infrastructure_test

import (
	"context"
	"errors"
	"testing"

	"github.com/ratanachh/skool-management/internal/academic/domain"
)

// School B reads, lists and changes none of school A's classes and sections.
func TestClassRepo_ScopedToSchool(t *testing.T) {
	s := twoSchools(t)
	ctx := context.Background()

	if _, err := s.repo.GetClass(ctx, "b", "a-class"); !errors.Is(err, domain.ErrClassNotFound) {
		t.Errorf("get another school's class: %v, want not found", err)
	}
	if _, err := s.repo.GetSection(ctx, "b", "a-section"); !errors.Is(err, domain.ErrSectionNotFound) {
		t.Errorf("get another school's section: %v, want not found", err)
	}
	classes, err := s.repo.ListClasses(ctx, "b")
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, c := range classes {
		ids = append(ids, c.ID)
	}
	assertOnlySchool(t, "classes", "b", ids)
	if sections, _ := s.repo.ListSections(ctx, "b", "a-class"); len(sections) != 0 {
		t.Errorf("school B lists %d sections of school A's class", len(sections))
	}

	class, err := s.repo.GetClass(ctx, "a", "a-class")
	if err != nil {
		t.Fatal(err)
	}
	class.SchoolID, class.Name = "b", "Taken over"
	if err := s.repo.UpdateClass(ctx, class); !errors.Is(err, domain.ErrClassNotFound) {
		t.Errorf("update another school's class: %v, want not found", err)
	}
	section, err := s.repo.GetSection(ctx, "a", "a-section")
	if err != nil {
		t.Fatal(err)
	}
	section.SchoolID, section.HeadTeacherID = "b", "b-staff"
	if err := s.repo.UpdateSection(ctx, section); !errors.Is(err, domain.ErrSectionNotFound) {
		t.Errorf("update another school's section: %v, want not found", err)
	}
	if n := s.count(t, `SELECT count(*) FROM classes c JOIN sections s ON s.class_id = c.id
		WHERE c.id = 'a-class' AND c.name = '-class' AND s.head_teacher_id = 'a-staff'`); n != 1 {
		t.Error("school A's class or section was changed")
	}
}
