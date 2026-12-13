package infrastructure_test

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/ratanachh/skool-management/internal/academic/domain"
)

// School B reads, lists, changes, counts and deletes none of school A's study materials.
func TestStudyMaterialRepo_ScopedToSchool(t *testing.T) {
	s := twoSchools(t)
	ctx := context.Background()

	if _, err := s.repo.GetStudyMaterial(ctx, "b", "a-material"); !errors.Is(err, domain.ErrMaterialNotFound) {
		t.Errorf("get another school's material: %v, want not found", err)
	}
	list, err := s.repo.ListStudyMaterials(ctx, "b", "", "", "", "")
	if err != nil {
		t.Fatal(err)
	}
	ids := make([]string, 0, len(list))
	for _, m := range list {
		ids = append(ids, m.ID)
	}
	assertOnlySchool(t, "materials", "b", ids)
	if list, _ := s.repo.ListStudyMaterials(ctx, "b", "a-staff", "", "", ""); len(list) != 0 {
		t.Errorf("filtering by school A's teacher lists %d materials for school B", len(list))
	}

	material, err := s.repo.GetStudyMaterial(ctx, "a", "a-material")
	if err != nil {
		t.Fatal(err)
	}
	material.SchoolID, material.FileURL = "b", "https://elsewhere.test/x"
	if err := s.repo.UpdateStudyMaterial(ctx, material); !errors.Is(err, domain.ErrMaterialNotFound) {
		t.Errorf("update another school's material: %v, want not found", err)
	}
	if err := s.repo.IncrementMaterialDownloadCount(ctx, "b", "a-material"); err != nil {
		t.Errorf("count a download of another school's material: %v", err)
	}
	if err := s.repo.DeleteStudyMaterial(ctx, "b", "a-material"); !errors.Is(err, domain.ErrMaterialNotFound) {
		t.Errorf("delete another school's material: %v, want not found", err)
	}
	if n := s.count(t, `SELECT count(*) FROM study_materials
		WHERE id = 'a-material' AND school_id = 'a' AND file_url = 'https://example.test/m' AND download_count = 0`); n != 1 {
		t.Error("school A's material was changed, counted or deleted")
	}
}

// Students and parents get only published materials whose publish time (if any) has come and
// scheduled ones whose time has come; drafts and future materials stay hidden. The rule is applied
// in SQL against the database clock, and stays inside the school.
func TestStudyMaterialRepo_VisibleToLearnersOnlyWhenPublished(t *testing.T) {
	s := twoSchools(t)
	ctx := context.Background()
	tests := []struct {
		id, status, publishAt string // publishAt is SQL, "NULL" for none
		visible               bool
	}{
		{"a-published", "PUBLISHED", "NULL", true},
		{"a-published-past", "PUBLISHED", "NOW() - INTERVAL '1 hour'", true},
		{"a-published-future", "PUBLISHED", "NOW() + INTERVAL '1 day'", false},
		{"a-scheduled-past", "SCHEDULED", "NOW() - INTERVAL '1 hour'", true},
		{"a-scheduled-future", "SCHEDULED", "NOW() + INTERVAL '1 day'", false},
		{"a-scheduled-no-time", "SCHEDULED", "NULL", false},
		{"a-draft", "DRAFT", "NULL", false},
		{"a-draft-past", "DRAFT", "NOW() - INTERVAL '1 hour'", false},
	}
	s.exec(t, `DELETE FROM study_materials WHERE school_id = 'a'`)
	for _, tt := range tests {
		s.exec(t, `INSERT INTO study_materials (id, school_id, teacher_id, class_id, subject_id, title, file_url, status, publish_at)
			VALUES ($1, 'a', 'a-staff', 'a-class', 'a-subject', 'Material', 'https://example.test/m', $2, `+tt.publishAt+`)`, tt.id, tt.status)
	}

	classA := []domain.LearnerClass{{ClassID: "a-class", SectionID: "a-section"}}
	list, err := s.repo.ListVisibleStudyMaterials(ctx, "a", "", "", "", classA)
	if err != nil {
		t.Fatal(err)
	}
	listed := make(map[string]bool, len(list))
	for _, m := range list {
		listed[m.ID] = true
		if m.SchoolID != "a" {
			t.Errorf("school %s's material %s listed for school a", m.SchoolID, m.ID)
		}
	}
	for _, tt := range tests {
		t.Run(tt.id, func(t *testing.T) {
			if listed[tt.id] != tt.visible {
				t.Errorf("listed = %v, want %v", listed[tt.id], tt.visible)
			}
			_, err := s.repo.GetVisibleStudyMaterial(ctx, "a", tt.id, classA)
			if tt.visible && err != nil {
				t.Errorf("get: %v, want it", err)
			}
			if !tt.visible && !errors.Is(err, domain.ErrMaterialNotFound) {
				t.Errorf("get: %v, want not found", err)
			}
			if all, _ := s.repo.ListStudyMaterials(ctx, "a", "", "", "", tt.status); !slices.ContainsFunc(all, func(m *domain.StudyMaterial) bool { return m.ID == tt.id }) {
				t.Error("the unfiltered list (admins and the owner) misses it")
			}
		})
	}
	if _, err := s.repo.GetVisibleStudyMaterial(ctx, "a", "b-material", classA); !errors.Is(err, domain.ErrMaterialNotFound) {
		t.Errorf("get school b's published material as school a: %v, want not found", err)
	}
}

// A learner sees only the published materials of their own classes: a material for a class (any
// section), for their exact section, or for the whole school (no class, no section). A student of
// class A gets nothing of class B, of another section of class A, or of another school; a parent
// with children in two classes gets both; a caller with no class gets only the school's materials.
func TestStudyMaterialRepo_VisibleToLearnersOnlyInTheirClasses(t *testing.T) {
	s := twoSchools(t)
	ctx := context.Background()
	s.exec(t, `DELETE FROM study_materials WHERE school_id = 'a'`)
	s.exec(t, `INSERT INTO sections (id, school_id, class_id, name) VALUES ('a-section-other', 'a', 'a-class', 'Other')`)
	materials := []struct{ id, class, section string }{ // "" stores NULL
		{"a-whole-school", "", ""},
		{"a-class-a", "a-class", ""},
		{"a-class-a-own-section", "a-class", "a-section"},
		{"a-class-a-other-section", "a-class", "a-section-other"},
		{"a-class-b", "a-class2", ""},
		{"a-class-b-section", "a-class2", "a-section2"},
		{"a-section-only", "", "a-section"},
	}
	for _, m := range materials {
		s.exec(t, `INSERT INTO study_materials (id, school_id, teacher_id, class_id, section_id, subject_id, title, file_url, status)
			VALUES ($1, 'a', 'a-staff', NULLIF($2, ''), NULLIF($3, ''), 'a-subject', 'Material', 'https://example.test/m', 'PUBLISHED')`,
			m.id, m.class, m.section)
	}
	s.exec(t, `INSERT INTO study_materials (id, school_id, teacher_id, class_id, subject_id, title, file_url, status)
		VALUES ('b-class', 'b', 'b-staff', 'b-class', 'b-subject', 'Material', 'https://example.test/m', 'PUBLISHED')`)

	studentA := []domain.LearnerClass{{ClassID: "a-class", SectionID: "a-section"}}
	tests := []struct {
		name    string
		classes []domain.LearnerClass
		want    []string
	}{
		{"student of class A, section A", studentA,
			[]string{"a-whole-school", "a-class-a", "a-class-a-own-section", "a-section-only"}},
		{"student of class A with no section", []domain.LearnerClass{{ClassID: "a-class"}},
			[]string{"a-whole-school", "a-class-a"}},
		{"student of class B", []domain.LearnerClass{{ClassID: "a-class2", SectionID: "a-section2"}},
			[]string{"a-whole-school", "a-class-b", "a-class-b-section"}},
		{"parent of children in class A and class B", append(slices.Clone(studentA), domain.LearnerClass{ClassID: "a-class2", SectionID: "a-section2"}),
			[]string{"a-whole-school", "a-class-a", "a-class-a-own-section", "a-section-only", "a-class-b", "a-class-b-section"}},
		{"learner with no class", nil, []string{"a-whole-school"}},
		{"class of another school", []domain.LearnerClass{{ClassID: "b-class", SectionID: "b-section"}}, []string{"a-whole-school"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			list, err := s.repo.ListVisibleStudyMaterials(ctx, "a", "", "", "", tt.classes)
			if err != nil {
				t.Fatal(err)
			}
			got := make([]string, 0, len(list))
			for _, m := range list {
				got = append(got, m.ID)
			}
			slices.Sort(got)
			want := slices.Clone(tt.want)
			slices.Sort(want)
			if !slices.Equal(got, want) {
				t.Errorf("listed %v, want %v", got, want)
			}
			for _, m := range materials {
				_, err := s.repo.GetVisibleStudyMaterial(ctx, "a", m.id, tt.classes)
				visible := slices.Contains(tt.want, m.id)
				if visible && err != nil {
					t.Errorf("get %s: %v, want it", m.id, err)
				}
				if !visible && !errors.Is(err, domain.ErrMaterialNotFound) {
					t.Errorf("get %s: %v, want not found", m.id, err)
				}
			}
			if _, err := s.repo.GetVisibleStudyMaterial(ctx, "a", "b-class", tt.classes); !errors.Is(err, domain.ErrMaterialNotFound) {
				t.Errorf("get school b's material as school a: %v, want not found", err)
			}
		})
	}

	// The class filter of the list narrows within the learner's classes and never widens them.
	list, err := s.repo.ListVisibleStudyMaterials(ctx, "a", "", "a-class2", "", studentA)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range list {
		if m.ClassID == "a-class2" {
			t.Errorf("class filter for class B lists %s to a student of class A", m.ID)
		}
	}
}
