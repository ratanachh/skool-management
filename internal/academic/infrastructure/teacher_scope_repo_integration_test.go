package infrastructure_test

import (
	"context"
	"slices"
	"testing"
	"time"
)

// A teacher's grants, a class's sections and a period's teacher come only from the asking school.
func TestTeacherScopeRepo_ScopedToSchool(t *testing.T) {
	s := twoSchools(t)
	ctx := context.Background()
	// The same staff ID in school B teaches there too; school A's rows must not join school B's.
	s.exec(t, `INSERT INTO class_subject_mappings (id, school_id, class_id, subject_id, teacher_id)
		VALUES ('b-mapping-shared', 'b', 'b-class2', 'b-subject2', 'a-staff')`)

	grants, err := s.repo.ListTeacherGrants(ctx, "a", "a-staff")
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, g := range grants {
		got = append(got, string(g.Source)+":"+g.ClassID+"/"+g.SectionID+"/"+g.SubjectID)
	}
	slices.Sort(got)
	want := []string{"head_teacher:a-class/a-section/", "mapping:a-class/a-section/a-subject", "timetable:a-class/a-section/a-subject"}
	if !slices.Equal(got, want) {
		t.Errorf("school A grants = %v, want %v", got, want)
	}
	if grants, _ := s.repo.ListTeacherGrants(ctx, "b", "a-staff"); len(grants) != 1 || grants[0].ClassID != "b-class2" {
		t.Errorf("school B grants of the shared staff ID = %+v, want only b-class2", grants)
	}
	if grants, _ := s.repo.ListTeacherGrants(ctx, "b", "b-nobody"); len(grants) != 0 {
		t.Errorf("an unknown teacher has %d grants", len(grants))
	}

	sections, err := s.repo.ListSectionIDsByClass(ctx, "b", []string{"a-class", "b-class"})
	if err != nil {
		t.Fatal(err)
	}
	if len(sections["a-class"]) != 0 || !slices.Equal(sections["b-class"], []string{"b-section"}) {
		t.Errorf("school B's sections = %v, want only b-class's", sections)
	}

	monday := time.Date(2026, 11, 30, 0, 0, 0, 0, time.UTC)
	slots, err := s.repo.LookupPeriodSlots(ctx, "a", "a-period", "a-class", "a-section", monday)
	if err != nil {
		t.Fatal(err)
	}
	if !slots.PeriodExists || len(slots.Slots) != 1 || slots.Slots[0].TeacherID != "a-staff" {
		t.Errorf("school A's Monday period = %+v, want a-staff", slots)
	}
	if slots, _ := s.repo.LookupPeriodSlots(ctx, "a", "a-period", "a-class", "a-section", monday.AddDate(0, 0, 1)); len(slots.Slots) != 0 {
		t.Errorf("Tuesday = %+v, want free", slots)
	}
	if slots, _ := s.repo.LookupPeriodSlots(ctx, "b", "a-period", "a-class", "a-section", monday); slots.PeriodExists || len(slots.Slots) != 0 {
		t.Errorf("school A's period asked by school B = %+v, want unknown", slots)
	}
	if slots, _ := s.repo.LookupPeriodSlots(ctx, "b", "b-period", "a-class", "a-section", monday); len(slots.Slots) != 0 {
		t.Errorf("school A's class in school B's period = %+v, want free", slots)
	}
}
