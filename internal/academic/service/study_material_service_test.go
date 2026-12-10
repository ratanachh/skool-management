package service_test

import (
	"context"
	"testing"

	"github.com/ratanachh/skool-management/internal/academic/domain"
	"github.com/ratanachh/skool-management/internal/academic/service"
)

func TestAcademicService_StudyMaterialsAndDigitalContent(t *testing.T) {
	repo := newMockAcademicRepository()
	svc := newAcademicServiceForTest(repo)
	ctx := context.Background()
	schoolID := "tenant-greenwood-uuid-001"

	class, _ := svc.CreateClass(ctx, schoolID, service.CreateClassDTO{Name: "Grade 10", Code: "G10", GradeLevel: 10})
	subj, _ := svc.CreateSubject(ctx, schoolID, service.CreateSubjectDTO{Code: "ENG-101", Name: "English Literature"})
	teacherID := "usr-teacher-john"

	// 1. Upload study material
	mat, err := svc.CreateStudyMaterial(ctx, schoolID, asAdmin, service.CreateStudyMaterialDTO{
		TeacherID:     teacherID,
		ClassID:       class.ID,
		SubjectID:     subj.ID,
		Title:         "Macbeth Act I Analysis PDF",
		Description:   "Comprehensive reading notes and annotations",
		MaterialType:  domain.MaterialTypeDocument,
		FileURL:       "https://cdn.greenwood.edu/materials/macbeth-act1.pdf",
		FileSizeBytes: 1048576,
		MimeType:      "application/pdf",
		UnitChapter:   "Shakespearean Tragedy",
		Topic:         "Act I",
		Status:        domain.MaterialStatusPublished,
	})
	if err != nil {
		t.Fatalf("CreateStudyMaterial() failed: %v", err)
	}
	if mat.DownloadCount != 0 {
		t.Errorf("Expected initial download count 0, got %d", mat.DownloadCount)
	}

	// 2. Fetch and verify download count increments
	fetched, err := svc.GetStudyMaterial(ctx, schoolID, asAdmin, mat.ID)
	if err != nil {
		t.Fatalf("GetStudyMaterial() failed: %v", err)
	}
	if fetched.DownloadCount != 1 {
		t.Errorf("Expected download count 1 after fetch, got %d", fetched.DownloadCount)
	}

	// 3. List materials
	list, err := svc.ListStudyMaterials(ctx, schoolID, asAdmin, teacherID, class.ID, subj.ID, "PUBLISHED")
	if err != nil || len(list) != 1 {
		t.Fatalf("Expected 1 published study material, got %d (err: %v)", len(list), err)
	}
}
