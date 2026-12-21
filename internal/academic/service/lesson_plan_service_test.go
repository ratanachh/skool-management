package service_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/ratanachh/skool-management/internal/academic/domain"
	"github.com/ratanachh/skool-management/internal/academic/service"
	"github.com/ratanachh/skool-management/pkg/rbac"
)

func TestAcademicService_LessonPlanningAndSyllabusProgress(t *testing.T) {
	repo := newMockAcademicRepository()
	svc := newAcademicServiceForTest(repo)
	ctx := context.Background()
	schoolID := "tenant-greenwood-uuid-001"

	year, _ := svc.CreateAcademicYear(ctx, schoolID, "actor-1", service.CreateAcademicYearDTO{
		Name:      "2026-2027",
		StartDate: time.Now(),
		EndDate:   time.Now().AddDate(1, 0, 0),
		IsCurrent: true,
	})
	class, _ := svc.CreateClass(ctx, schoolID, "actor-1", service.CreateClassDTO{Name: "Grade 10", Code: "G10", GradeLevel: 10})
	subj, _ := svc.CreateSubject(ctx, schoolID, "actor-1", service.CreateSubjectDTO{Code: "MTH-101", Name: "Mathematics"})

	teacherID := "usr-teacher-sarah"

	// 1. Create Lesson Plan
	target := time.Now().AddDate(0, 0, 3)
	plan, err := svc.CreateLessonPlan(ctx, schoolID, asAdmin, service.CreateLessonPlanDTO{
		TeacherID:          teacherID,
		AcademicYearID:     year.ID,
		ClassID:            class.ID,
		SubjectID:          subj.ID,
		Title:              "Quadratic Equations Unit 1",
		UnitChapter:        "Chapter 2",
		Topic:              "Factoring Polynomials",
		LearningObjectives: "Students can factor quadratic trinomials",
		PlannedActivities:  "Group whiteboard problem solving",
		DurationPeriods:    2,
		TargetDate:         &target,
	})
	if err != nil {
		t.Fatalf("CreateLessonPlan() failed: %v", err)
	}
	if plan.Status != domain.LessonPlanStatusPlanned || plan.CompletionPercentage != 0 {
		t.Errorf("Unexpected lesson plan state: %+v", plan)
	}

	// 2. Unhappy path: Missing title
	_, err = svc.CreateLessonPlan(ctx, schoolID, asAdmin, service.CreateLessonPlanDTO{
		TeacherID:      teacherID,
		AcademicYearID: year.ID,
		ClassID:        class.ID,
		SubjectID:      subj.ID,
		Title:          "",
	})
	if !errors.Is(err, domain.ErrInvalidLessonPlanTitle) {
		t.Errorf("Expected ErrInvalidLessonPlanTitle, got %v", err)
	}

	// 3. Update Progress to 100% (should auto-complete)
	updated, err := svc.UpdateLessonPlan(ctx, schoolID, asAdmin, plan.ID, service.UpdateLessonPlanDTO{
		CompletionPercentage: new(100),
	})
	if err != nil {
		t.Fatalf("UpdateLessonPlan() failed: %v", err)
	}
	if updated.Status != domain.LessonPlanStatusCompleted || updated.CompletedDate == nil {
		t.Errorf("Expected auto-completed status and completed_date, got %+v", updated)
	}
}

// Lesson plans and study materials decide what a teacher may touch with TeacherScopeService. When
// it is missing or member-service cannot answer, every teacher request fails closed and nothing is
// read or written; admins do not need it, and students and parents are never authors.
func TestLessonPlanAndMaterialAccess_FailsClosedForTeachers(t *testing.T) {
	t.Parallel()
	const school = "school-a"
	teacher := service.Caller{UserID: "u-t1", Role: rbac.RoleTeacher}
	student := service.Caller{UserID: "u-s1", Role: rbac.RoleStudent}
	seed := func() *mockAcademicRepository {
		repo := newMockAcademicRepository()
		repo.plans["plan-1"] = &domain.LessonPlan{ID: "plan-1", SchoolID: school, TeacherID: "stf-t1", AcademicYearID: "y", ClassID: "c", SubjectID: "s", Title: "P", DurationPeriods: 1}
		repo.materials["mat-1"] = &domain.StudyMaterial{ID: "mat-1", SchoolID: school, TeacherID: "stf-t1", ClassID: "c", SubjectID: "s", Title: "M", FileURL: "https://example.test/m", Status: domain.MaterialStatusPublished}
		return repo
	}
	ops := map[string]func(svc *service.AcademicService, who service.Caller) error{
		"list plans": func(svc *service.AcademicService, who service.Caller) error {
			_, err := svc.ListLessonPlans(context.Background(), school, who, "", "", "", "")
			return err
		},
		"get plan": func(svc *service.AcademicService, who service.Caller) error {
			_, err := svc.GetLessonPlan(context.Background(), school, who, "plan-1")
			return err
		},
		"create plan": func(svc *service.AcademicService, who service.Caller) error {
			_, err := svc.CreateLessonPlan(context.Background(), school, who, service.CreateLessonPlanDTO{AcademicYearID: "y", ClassID: "c", SubjectID: "s", Title: "New"})
			return err
		},
		"update plan": func(svc *service.AcademicService, who service.Caller) error {
			_, err := svc.UpdateLessonPlan(context.Background(), school, who, "plan-1", service.UpdateLessonPlanDTO{Title: "Changed", CompletionPercentage: new(-1)})
			return err
		},
		"delete plan": func(svc *service.AcademicService, who service.Caller) error {
			return svc.DeleteLessonPlan(context.Background(), school, who, "plan-1")
		},
		"list materials": func(svc *service.AcademicService, who service.Caller) error {
			_, err := svc.ListStudyMaterials(context.Background(), school, who, "", "", "", "")
			return err
		},
		"get material": func(svc *service.AcademicService, who service.Caller) error {
			_, err := svc.GetStudyMaterial(context.Background(), school, who, "mat-1")
			return err
		},
		"create material": func(svc *service.AcademicService, who service.Caller) error {
			_, err := svc.CreateStudyMaterial(context.Background(), school, who, service.CreateStudyMaterialDTO{ClassID: "c", SubjectID: "s", Title: "New", FileURL: "https://example.test/n"})
			return err
		},
		"update material": func(svc *service.AcademicService, who service.Caller) error {
			_, err := svc.UpdateStudyMaterial(context.Background(), school, who, "mat-1", service.UpdateStudyMaterialDTO{Title: "Changed"})
			return err
		},
		"delete material": func(svc *service.AcademicService, who service.Caller) error {
			return svc.DeleteStudyMaterial(context.Background(), school, who, "mat-1")
		},
	}
	unchanged := func(t *testing.T, repo *mockAcademicRepository) {
		t.Helper()
		if len(repo.plans) != 1 || repo.plans["plan-1"].Title != "P" || len(repo.materials) != 1 || repo.materials["mat-1"].Title != "M" || repo.materials["mat-1"].DownloadCount != 0 {
			t.Error("a refused request read or changed data")
		}
	}
	for name, op := range ops {
		t.Run(name+" without a teacher-scope resolver", func(t *testing.T) {
			t.Parallel()
			repo := seed()
			svc := service.NewAcademicService(repo, &mockTxRunner{repo: repo}, &mockOutboxAppender{}, service.WithStaffDirectory(&mockStaffDirectory{}))
			if err := op(svc, teacher); !errors.Is(err, domain.ErrTeacherScopeUnavailable) {
				t.Errorf("err = %v, want scope unavailable", err)
			}
			unchanged(t, repo)
		})
		t.Run(name+" when member-service is down", func(t *testing.T) {
			t.Parallel()
			repo := seed()
			staff := &mockStaffDirectory{byUserErr: errors.New("member-service down")}
			svc := service.NewAcademicService(repo, &mockTxRunner{repo: repo}, &mockOutboxAppender{},
				service.WithStaffDirectory(staff), service.WithTeacherScope(service.NewTeacherScopeService(&fakeGrantRepo{}, repo, staff)))
			if err := op(svc, teacher); !errors.Is(err, domain.ErrTeacherScopeUnavailable) {
				t.Errorf("err = %v, want scope unavailable", err)
			}
			unchanged(t, repo)
		})
		t.Run(name+" by an admin needs no resolver", func(t *testing.T) {
			t.Parallel()
			repo := seed()
			svc := service.NewAcademicService(repo, &mockTxRunner{repo: repo}, &mockOutboxAppender{}, service.WithStaffDirectory(&mockStaffDirectory{}))
			if err := op(svc, asAdmin); errors.Is(err, domain.ErrTeacherScopeUnavailable) {
				t.Errorf("err = %v, want the admin served", err)
			}
		})
	}
	t.Run("a student is never an author and sees no plans", func(t *testing.T) {
		t.Parallel()
		repo := seed()
		svc := newAcademicServiceForTest(repo)
		for _, name := range []string{"create plan", "create material"} {
			if err := ops[name](svc, student); !errors.Is(err, domain.ErrNotLessonAuthor) {
				t.Errorf("%s: err = %v, want not an author", name, err)
			}
		}
		for _, name := range []string{"get plan", "update plan", "delete plan", "update material", "delete material"} {
			if err := ops[name](svc, student); !errors.Is(err, domain.ErrLessonPlanNotFound) && !errors.Is(err, domain.ErrMaterialNotFound) {
				t.Errorf("%s: err = %v, want not found", name, err)
			}
		}
		if plans, err := svc.ListLessonPlans(context.Background(), school, student, "", "", "", ""); err != nil || len(plans) != 0 {
			t.Errorf("list = %v %v, want none", plans, err)
		}
		unchanged(t, repo)
	})
}
