package infrastructure_test

import (
	"context"
	"encoding/json"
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
	if err := s.repo.UpdateSubjectNames(ctx, "b", "a-subject", "TAKEN", "Taken over", "ផ្សេង"); !errors.Is(err, domain.ErrSubjectNotFound) {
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

// The Khmer name is optional on create and edit, saved trimmed, at most 100 characters (else 400 with
// nothing written and no event). On edit an absent name_km keeps the stored one and "" clears it.
// Another school can neither set nor see it.
func TestSubjectNameKm_CreateAndEdit(t *testing.T) {
	s := newParentStack(t)
	s.addSchool(t, "a")
	s.addSchool(t, "b")
	const khmer = "គណិតវិទ្យា"
	nameKm := func(id string) string {
		return s.text(t, `SELECT name_km FROM subjects WHERE id = $1`, id)
	}
	events := func() int { return s.count(t, `SELECT count(*) FROM outbox_events`) }
	schoolB := s.rowText(t, `SELECT * FROM subjects WHERE school_id = 'b'`)

	t.Run("create without a Khmer name stores and answers an empty one", func(t *testing.T) {
		status, answer := s.post(t, "a", "SCHOOL_ADMIN", "/subjects", map[string]any{"code": "PLAIN", "name": "Plain"})
		if status != http.StatusCreated || !strings.Contains(answer, `"name_km":""`) {
			t.Fatalf("create = %d %s, want 201 with name_km \"\"", status, answer)
		}
		if n := s.count(t, `SELECT count(*) FROM subjects WHERE code = 'PLAIN' AND name_km = ''`); n != 1 {
			t.Error("the subject was not stored with an empty Khmer name")
		}
	})
	t.Run("create with a Khmer name stores it trimmed", func(t *testing.T) {
		status, answer := s.post(t, "a", "SCHOOL_ADMIN", "/subjects", map[string]any{"code": "KM", "name": "Math", "name_km": "  " + khmer + " "})
		if status != http.StatusCreated || !strings.Contains(answer, `"name_km":"`+khmer+`"`) {
			t.Fatalf("create = %d %s, want 201 with the trimmed Khmer name", status, answer)
		}
		if n := s.count(t, `SELECT count(*) FROM subjects WHERE code = 'KM' AND name_km = $1`, khmer); n != 1 {
			t.Error("the Khmer name was not stored trimmed")
		}
	})
	t.Run("create with a 101-character Khmer name is refused and writes nothing", func(t *testing.T) {
		subjects, before := s.count(t, `SELECT count(*) FROM subjects`), events()
		status, answer := s.post(t, "a", "SCHOOL_ADMIN", "/subjects", map[string]any{"code": "LONG", "name": "Long", "name_km": strings.Repeat("ក", 101)})
		if status != http.StatusBadRequest || !strings.Contains(answer, "khmer name must be at most 100 characters") {
			t.Errorf("create = %d %s, want 400 with the Khmer name length message", status, answer)
		}
		if s.count(t, `SELECT count(*) FROM subjects`) != subjects || events() != before {
			t.Error("the refused create stored a subject or an event")
		}
	})

	for _, tt := range []struct {
		name string
		body map[string]any
		want string
	}{
		{"edit with a Khmer name sets it trimmed", map[string]any{"code": "a-subject", "name": "-subject", "name_km": " " + khmer + "  "}, khmer},
		{"edit without name_km keeps the Khmer name", map[string]any{"code": "a-subject", "name": "Renamed"}, khmer},
		{"edit with an empty name_km clears it", map[string]any{"code": "a-subject", "name": "Renamed", "name_km": ""}, ""},
		{"edit with a blank name_km clears it", map[string]any{"code": "a-subject", "name": "Renamed", "name_km": "   "}, ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			status, answer := s.put(t, "a", "SCHOOL_ADMIN", "/subjects/a-subject", tt.body)
			if status != http.StatusOK || !strings.Contains(answer, `"name_km":"`+tt.want+`"`) {
				t.Fatalf("edit = %d %s, want 200 with name_km %q", status, answer, tt.want)
			}
			if got := nameKm("a-subject"); got != tt.want {
				t.Errorf("stored name_km = %q, want %q", got, tt.want)
			}
		})
	}

	s.exec(t, `UPDATE subjects SET name_km = $1 WHERE id = 'a-subject'`, khmer)
	t.Run("edit with a 101-character Khmer name is refused and changes nothing", func(t *testing.T) {
		row, before := s.rowText(t, `SELECT * FROM subjects WHERE id = 'a-subject'`), events()
		status, answer := s.put(t, "a", "SCHOOL_ADMIN", "/subjects/a-subject", map[string]any{"code": "a-subject", "name": "X", "name_km": strings.Repeat("ក", 101)})
		if status != http.StatusBadRequest || !strings.Contains(answer, "khmer name must be at most 100 characters") {
			t.Errorf("edit = %d %s, want 400 with the Khmer name length message", status, answer)
		}
		if s.rowText(t, `SELECT * FROM subjects WHERE id = 'a-subject'`) != row || events() != before {
			t.Error("the refused edit changed the subject or stored an event")
		}
	})
	t.Run("another school cannot set the Khmer name", func(t *testing.T) {
		before := events()
		status, answer := s.put(t, "b", "SCHOOL_ADMIN", "/subjects/a-subject", map[string]any{"code": "a-subject", "name": "Taken", "name_km": "ផ្សេង"})
		if status != http.StatusNotFound || !strings.Contains(answer, "subject not found") {
			t.Errorf("school b's edit = %d %s, want 404", status, answer)
		}
		if got := nameKm("a-subject"); got != khmer || events() != before {
			t.Errorf("school b's edit changed the Khmer name to %q or stored an event", got)
		}
	})
	if got := s.rowText(t, `SELECT * FROM subjects WHERE school_id = 'b'`); got != schoolB {
		t.Errorf("school a's writes changed school b's subjects:\nbefore %s\nafter  %s", schoolB, got)
	}
}

// Every academic read that promises the Khmer name returns it (ADR-006 section 4): the subject list
// and get, the service lookup, mappings, timetable slots and a teacher's schedule, lesson plans,
// study materials and a teacher's dashboard. A subject with none reads "". Another school reading
// the same routes never sees it.
func TestSubjectNameKm_EveryAcademicReaderReturnsIt(t *testing.T) {
	s := newParentStack(t)
	ctx := context.Background()
	s.addSchool(t, "a")
	s.addSchool(t, "b")
	const khmer = "គណិតវិទ្យា"
	s.exec(t, `UPDATE subjects SET name_km = $1 WHERE id = 'a-subject'`, khmer)
	created := func(path string, body map[string]any) string {
		t.Helper()
		status, answer := s.post(t, "a", "SCHOOL_ADMIN", path, body)
		if status != http.StatusCreated {
			t.Fatalf("POST %s = %d %s", path, status, answer)
		}
		var out struct {
			Data struct {
				ID string `json:"id"`
			} `json:"data"`
		}
		if err := json.Unmarshal([]byte(answer), &out); err != nil || out.Data.ID == "" {
			t.Fatalf("POST %s answer without an id: %s", path, answer)
		}
		return out.Data.ID
	}
	created("/curriculum/mappings", map[string]any{"class_id": "a-class", "subject_id": "a-subject"})
	slotID := created("/timetable/slots", map[string]any{"academic_year_id": "a-year", "class_id": "a-class", "subject_id": "a-subject",
		"teacher_id": "a-staff", "period_id": "a-period", "day_of_week": "MONDAY"})
	materialID := created("/materials", map[string]any{"title": "Notes", "file_url": "https://example.test/a.pdf",
		"class_id": "a-class", "subject_id": "a-subject", "teacher_id": "a-staff"})

	get := func(t *testing.T, school string, path string) string {
		t.Helper()
		status, answer, err := s.request(http.MethodGet, school, "SCHOOL_ADMIN", path, nil)
		if err != nil || status != http.StatusOK {
			t.Fatalf("GET %s as %s = %d %s %v", path, school, status, answer, err)
		}
		return answer
	}
	readers := []struct{ name, path, field string }{
		{"subject list", "/subjects", "name_km"},
		{"subject by ID", "/subjects/a-subject", "name_km"},
		{"curriculum mappings", "/curriculum/mappings", "subject_name_km"},
		{"timetable slots", "/timetable/slots", "subject_name_km"},
		{"timetable slot by ID", "/timetable/slots/" + slotID, "subject_name_km"},
		{"teacher schedule", "/timetable/teachers/a-staff", "subject_name_km"},
		{"lesson plans", "/lesson-plans", "subject_name_km"},
		{"lesson plan by ID", "/lesson-plans/a-plan", "subject_name_km"},
		{"study materials", "/materials", "subject_name_km"},
		{"study material by ID", "/materials/" + materialID, "subject_name_km"},
		{"teacher dashboard syllabus progress", "/teachers/a-staff/dashboard", "subject_name_km"},
	}
	for _, r := range readers {
		t.Run(r.name+" returns the Khmer name", func(t *testing.T) {
			if answer := get(t, "a", r.path); !strings.Contains(answer, `"`+r.field+`":"`+khmer+`"`) {
				t.Errorf("GET %s has no %s %q: %s", r.path, r.field, khmer, answer)
			}
		})
	}
	t.Run("a subject without a Khmer name reads empty", func(t *testing.T) {
		if answer := get(t, "a", "/subjects/a-subject2"); !strings.Contains(answer, `"name_km":""`) {
			t.Errorf("GET /subjects/a-subject2 = %s, want name_km \"\"", answer)
		}
		if answer := get(t, "a", "/lesson-plans/a-plan3"); !strings.Contains(answer, `"subject_name_km":""`) {
			t.Errorf("GET /lesson-plans/a-plan3 = %s, want subject_name_km \"\"", answer)
		}
	})
	t.Run("the service lookup returns the Khmer name", func(t *testing.T) {
		subjects, err := s.repo.ListSubjectsByIDs(ctx, "a", []string{"a-subject", "a-subject2"})
		if err != nil || len(subjects) != 2 {
			t.Fatalf("lookup = %v, %v", subjects, err)
		}
		got := map[string]string{subjects[0].ID: subjects[0].NameKm, subjects[1].ID: subjects[1].NameKm}
		if got["a-subject"] != khmer || got["a-subject2"] != "" {
			t.Errorf("lookup Khmer names = %v", got)
		}
	})
	t.Run("another school never sees the Khmer name", func(t *testing.T) {
		for _, path := range []string{"/subjects", "/curriculum/mappings", "/timetable/slots", "/lesson-plans", "/materials", "/timetable/teachers/a-staff"} {
			if answer := get(t, "b", path); strings.Contains(answer, khmer) {
				t.Errorf("school b's GET %s shows school a's Khmer name: %s", path, answer)
			}
		}
		if subjects, err := s.repo.ListSubjectsByIDs(ctx, "b", []string{"a-subject"}); err != nil || len(subjects) != 0 {
			t.Errorf("school b's lookup of a-subject = %v, %v; want none", subjects, err)
		}
	})
}
