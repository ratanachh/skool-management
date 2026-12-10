package infrastructure_test

import (
	"context"
	"errors"
	"testing"

	"github.com/ratanachh/skool-management/internal/academic/domain"
)

// School B reads, lists, changes and deletes none of school A's lesson plans.
func TestLessonPlanRepo_ScopedToSchool(t *testing.T) {
	s := twoSchools(t)
	ctx := context.Background()

	if _, err := s.repo.GetLessonPlan(ctx, "b", "a-plan"); !errors.Is(err, domain.ErrLessonPlanNotFound) {
		t.Errorf("get another school's plan: %v, want not found", err)
	}
	list, err := s.repo.ListLessonPlans(ctx, "b", "", "", "", "")
	if err != nil {
		t.Fatal(err)
	}
	ids := make([]string, 0, len(list))
	for _, p := range list {
		ids = append(ids, p.ID)
	}
	assertOnlySchool(t, "plans", "b", ids)
	if list, _ := s.repo.ListLessonPlans(ctx, "b", "a-staff", "a-class", "a-subject", ""); len(list) != 0 {
		t.Errorf("filtering by school A's IDs lists %d plans for school B", len(list))
	}

	plan, err := s.repo.GetLessonPlan(ctx, "a", "a-plan")
	if err != nil {
		t.Fatal(err)
	}
	plan.SchoolID, plan.Title = "b", "Taken over"
	if err := s.repo.UpdateLessonPlan(ctx, plan); !errors.Is(err, domain.ErrLessonPlanNotFound) {
		t.Errorf("update another school's plan: %v, want not found", err)
	}
	if err := s.repo.DeleteLessonPlan(ctx, "b", "a-plan"); !errors.Is(err, domain.ErrLessonPlanNotFound) {
		t.Errorf("delete another school's plan: %v, want not found", err)
	}
	if n := s.count(t, `SELECT count(*) FROM lesson_plans WHERE id = 'a-plan' AND school_id = 'a' AND title = 'Plan'`); n != 1 {
		t.Error("school A's plan was changed or deleted")
	}
}
