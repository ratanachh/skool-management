package infrastructure_test

import (
	"context"
	"errors"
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
