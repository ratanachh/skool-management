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

	list, err := s.repo.ListVisibleStudyMaterials(ctx, "a", "", "", "")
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
			_, err := s.repo.GetVisibleStudyMaterial(ctx, "a", tt.id)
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
	if _, err := s.repo.GetVisibleStudyMaterial(ctx, "a", "b-material"); !errors.Is(err, domain.ErrMaterialNotFound) {
		t.Errorf("get school b's published material as school a: %v, want not found", err)
	}
}
