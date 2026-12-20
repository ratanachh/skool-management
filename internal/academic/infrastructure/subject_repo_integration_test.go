package infrastructure_test

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/ratanachh/skool-management/internal/academic/domain"
	"github.com/ratanachh/skool-management/internal/academic/infrastructure"
	academicMigrations "github.com/ratanachh/skool-management/migrations/academic"
	"github.com/ratanachh/skool-management/pkg/testutil"
)

// ListSubjectsByIDs is tenant-scoped in SQL: asking with school A's tenant for school B's subject
// returns nothing, even when the ID is known.
func TestPostgresListSubjectsByIDs_TenantScoped(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping integration test in short mode")
	}
	ctx := context.Background()
	pool, cleanup := testutil.SetupTestPostgres(t, academicMigrations.MigrationFiles)
	defer cleanup()

	repo, err := infrastructure.NewPostgresAcademicRepository(pool)
	if err != nil {
		t.Fatalf("NewPostgresAcademicRepository() failed: %v", err)
	}
	now := time.Now().UTC()
	for _, s := range []*domain.Subject{
		{ID: "sub-a-math", SchoolID: "school-a", Code: "MATH", Name: "Mathematics"},
		{ID: "sub-a-sci", SchoolID: "school-a", Code: "SCI", Name: "Science"},
		{ID: "sub-b-math", SchoolID: "school-b", Code: "MATH", Name: "Maths of B"},
	} {
		s.Type, s.CreditHours, s.WeeklyPeriods, s.PassMarks, s.MaxMarks = domain.SubjectTypeCore, 1, 1, 40, 100
		s.CreatedAt, s.UpdatedAt = now, now
		if err := repo.CreateSubject(ctx, s); err != nil {
			t.Fatalf("CreateSubject(%s): %v", s.ID, err)
		}
	}

	tests := []struct {
		name     string
		schoolID string
		ids      []string
		want     []string
	}{
		{name: "own subjects", schoolID: "school-a", ids: []string{"sub-a-math", "sub-a-sci"}, want: []string{"sub-a-math", "sub-a-sci"}},
		{name: "another school's subject is not returned", schoolID: "school-a", ids: []string{"sub-b-math"}, want: nil},
		{name: "mixed ids keep only the tenant's", schoolID: "school-a", ids: []string{"sub-a-math", "sub-b-math", "missing"}, want: []string{"sub-a-math"}},
		{name: "school B sees only its own", schoolID: "school-b", ids: []string{"sub-a-math", "sub-b-math"}, want: []string{"sub-b-math"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := repo.ListSubjectsByIDs(ctx, tt.schoolID, tt.ids)
			if err != nil {
				t.Fatalf("ListSubjectsByIDs: %v", err)
			}
			if got == nil {
				t.Fatal("got nil, want a non-nil list")
			}
			if len(got) != len(tt.want) {
				t.Fatalf("got %d subjects, want %v", len(got), tt.want)
			}
			for i, s := range got {
				if s.SchoolID != tt.schoolID {
					t.Errorf("subject %s belongs to %s, want %s", s.ID, s.SchoolID, tt.schoolID)
				}
				if s.ID != tt.want[i] {
					t.Errorf("subject[%d] = %s, want %s", i, s.ID, tt.want[i])
				}
			}
		})
	}
}

// School B reads, lists, changes and unmaps none of school A's subjects and curriculum mappings.
func TestSubjectRepo_ScopedToSchool(t *testing.T) {
	s := twoSchools(t)
	ctx := context.Background()

	if _, err := s.repo.GetSubject(ctx, "b", "a-subject"); !errors.Is(err, domain.ErrSubjectNotFound) {
		t.Errorf("get another school's subject: %v, want not found", err)
	}
	subjects, err := s.repo.ListSubjects(ctx, "b")
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, sub := range subjects {
		ids = append(ids, sub.ID)
	}
	assertOnlySchool(t, "subjects", "b", ids)
	if err := s.repo.UpdateSubjectCodeName(ctx, "b", "a-subject", "TAKEN", "Taken over"); !errors.Is(err, domain.ErrSubjectNotFound) {
		t.Errorf("update another school's subject: %v, want not found", err)
	}
	if subject, err := s.repo.GetSubject(ctx, "a", "a-subject"); err != nil || subject.Name == "Taken over" {
		t.Errorf("another school's edit changed the subject: %+v, %v", subject, err)
	}

	mappings, err := s.repo.ListClassSubjectMappings(ctx, "b", "", "")
	if err != nil {
		t.Fatal(err)
	}
	ids = ids[:0]
	for _, m := range mappings {
		ids = append(ids, m.ID)
	}
	assertOnlySchool(t, "mappings", "b", ids)
	if mappings, _ := s.repo.ListClassSubjectMappings(ctx, "b", "a-class", ""); len(mappings) != 0 {
		t.Errorf("school B lists %d mappings of school A's class", len(mappings))
	}
	if err := s.repo.DeleteMapping(ctx, "b", "a-mapping"); !errors.Is(err, domain.ErrMappingNotFound) {
		t.Errorf("delete another school's mapping: %v, want not found", err)
	}
	if n := s.count(t, `SELECT count(*) FROM subjects s JOIN class_subject_mappings m ON m.subject_id = s.id
		WHERE s.id = 'a-subject' AND s.name = '-subject' AND m.id = 'a-mapping'`); n != 1 {
		t.Error("school A's subject or mapping was changed or deleted")
	}
}

// A subject code is unique in its school only: a repeat is a 409 without database text, and another
// school may use the same code.
func TestCreateSubject_DuplicateCodeIsAConflict(t *testing.T) {
	s := newParentStack(t)
	body := map[string]any{"code": "MATH", "name": "Mathematics", "pass_marks": 40, "max_marks": 100}
	if status, answer := s.post(t, "a", "SCHOOL_ADMIN", "/subjects", body); status >= 300 {
		t.Fatalf("first = %d %s", status, answer)
	}
	events := s.count(t, `SELECT count(*) FROM outbox_events`)
	status, answer := s.post(t, "a", "SCHOOL_ADMIN", "/subjects", body)
	if status != http.StatusConflict || !strings.Contains(answer, "subject code already exists for this school") {
		t.Errorf("repeat = %d %s, want 409 with the duplicate code message", status, answer)
	}
	if n := s.count(t, `SELECT count(*) FROM subjects WHERE school_id = 'a' AND code = 'MATH'`); n != 1 {
		t.Errorf("%d MATH subjects in school a, want 1", n)
	}
	if n := s.count(t, `SELECT count(*) FROM outbox_events`); n != events {
		t.Errorf("the refused create stored %d events", n-events)
	}
	for _, leak := range []string{"SQLSTATE", "uq_subjects", "duplicate key", "violates"} {
		if strings.Contains(answer, leak) {
			t.Errorf("answer leaks %q: %s", leak, answer)
		}
	}
	if status, answer := s.post(t, "b", "SCHOOL_ADMIN", "/subjects", body); status >= 300 {
		t.Errorf("same code in another school = %d %s, want it accepted", status, answer)
	}
}

// A subject edit replaces only its code and name and stamps updated_at. A code another subject of the
// school has is a 409 without database text that changes nothing; the same code in another school is
// no conflict, and keeping the subject's own code is none either.
func TestUpdateSubject_DuplicateCodeIsAConflictAndOnlyCodeAndNameChange(t *testing.T) {
	s := newParentStack(t)
	s.addSchool(t, "a")
	s.addSchool(t, "b")
	s.exec(t, `UPDATE subjects SET type = 'LANGUAGE', credit_hours = 2.5, weekly_periods = 6, pass_marks = 45, max_marks = 90,
		description = 'kept', updated_at = '2020-01-02 03:04:05+00' WHERE school_id = 'a'`)
	const kept = `SELECT id, school_id, type, credit_hours, weekly_periods, pass_marks, max_marks, description, created_at FROM subjects`
	const named = `SELECT id, code, name, updated_at FROM subjects`
	before, names, events := s.rowText(t, kept), s.rowText(t, named), s.count(t, `SELECT count(*) FROM outbox_events`)

	status, answer := s.put(t, "a", "SCHOOL_ADMIN", "/subjects/a-subject2", map[string]any{"code": "a-subject", "name": "Clash"})
	if status != http.StatusConflict || !strings.Contains(answer, "subject code already exists for this school") {
		t.Errorf("code of another subject = %d %s, want 409 with the duplicate code message", status, answer)
	}
	for _, leak := range []string{"SQLSTATE", "uq_subjects", "duplicate key", "violates"} {
		if strings.Contains(answer, leak) {
			t.Errorf("answer leaks %q: %s", leak, answer)
		}
	}
	if s.rowText(t, named) != names || s.count(t, `SELECT count(*) FROM outbox_events`) != events {
		t.Error("the refused edit changed a subject or stored an event")
	}

	if status, answer := s.put(t, "a", "SCHOOL_ADMIN", "/subjects/a-subject", map[string]any{"code": "a-subject", "name": " Renamed "}); status != http.StatusOK {
		t.Errorf("rename keeping the code = %d %s, want 200", status, answer)
	}
	if status, answer := s.put(t, "a", "SCHOOL_ADMIN", "/subjects/a-subject2", map[string]any{"code": "b-subject", "name": "Same code as school b"}); status != http.StatusOK {
		t.Errorf("school b's code in school a = %d %s, want 200", status, answer)
	}
	if n := s.count(t, `SELECT count(*) FROM subjects WHERE id = 'a-subject' AND name = 'Renamed' AND updated_at > '2020-01-03'`); n != 1 {
		t.Error("the rename was not saved trimmed with a new updated_at")
	}
	if after := s.rowText(t, kept); after != before {
		t.Errorf("an edit changed other columns:\nbefore %s\nafter  %s", before, after)
	}
	if n := s.count(t, `SELECT count(*) FROM outbox_events WHERE event_type = 'academic.subject.updated.v1'`); n != 2 {
		t.Errorf("%d subject update events, want 2", n)
	}
}
