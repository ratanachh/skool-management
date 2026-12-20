package domain_test

import (
	"strings"
	"testing"
	"time"

	"github.com/ratanachh/skool-management/internal/academic/domain"
)

func TestLessonPlanValidate(t *testing.T) {
	t.Parallel()
	valid := func() domain.LessonPlan {
		return domain.LessonPlan{Title: "Fractions", TeacherID: "stf-1", SubjectID: "sub-1", ClassID: "c1", AcademicYearID: "y1"}
	}
	tests := []struct {
		name    string
		edit    func(p *domain.LessonPlan)
		wantErr error
	}{
		{name: "a complete plan is valid", edit: func(*domain.LessonPlan) {}},
		{name: "0% completion is valid", edit: func(p *domain.LessonPlan) { p.CompletionPercentage = 0 }},
		{name: "100% completion is valid", edit: func(p *domain.LessonPlan) { p.CompletionPercentage = 100 }},
		{name: "a blank title is refused", edit: func(p *domain.LessonPlan) { p.Title = "  " }, wantErr: domain.ErrInvalidLessonPlanTitle},
		{name: "a missing teacher is refused", edit: func(p *domain.LessonPlan) { p.TeacherID = "" }, wantErr: domain.ErrInvalidLessonPlanTitle},
		{name: "a missing subject is refused", edit: func(p *domain.LessonPlan) { p.SubjectID = "" }, wantErr: domain.ErrInvalidLessonPlanTitle},
		{name: "a missing class is refused", edit: func(p *domain.LessonPlan) { p.ClassID = "" }, wantErr: domain.ErrInvalidLessonPlanTitle},
		{name: "a missing year is refused", edit: func(p *domain.LessonPlan) { p.AcademicYearID = "" }, wantErr: domain.ErrInvalidLessonPlanTitle},
		{name: "negative completion is refused", edit: func(p *domain.LessonPlan) { p.CompletionPercentage = -1 }, wantErr: domain.ErrInvalidCompletionPercentage},
		{name: "completion over 100 is refused", edit: func(p *domain.LessonPlan) { p.CompletionPercentage = 101 }, wantErr: domain.ErrInvalidCompletionPercentage},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			p := valid()
			tt.edit(&p)
			assertValidation(t, p.Validate(), tt.wantErr, "")
		})
	}

	t.Run("defaults fill an empty status and a non-positive duration", func(t *testing.T) {
		t.Parallel()
		p := valid()
		p.DurationPeriods = -3
		if err := p.Validate(); err != nil {
			t.Fatal(err)
		}
		if p.Status != domain.LessonPlanStatusPlanned || p.DurationPeriods != 1 {
			t.Errorf("status %q, duration %d; want PLANNED, 1", p.Status, p.DurationPeriods)
		}
	})
	t.Run("a set status and duration are kept", func(t *testing.T) {
		t.Parallel()
		p := valid()
		p.Status, p.DurationPeriods = domain.LessonPlanStatusInProgress, 4
		if err := p.Validate(); err != nil {
			t.Fatal(err)
		}
		if p.Status != domain.LessonPlanStatusInProgress || p.DurationPeriods != 4 {
			t.Errorf("status %q, duration %d; want IN_PROGRESS, 4", p.Status, p.DurationPeriods)
		}
	})
	t.Run("an unknown status is refused", func(t *testing.T) {
		p := valid()
		p.Status = "SHREDDED"
		if err := p.Validate(); err == nil {
			t.Error("Validate() = nil, want an error for an unknown status")
		}
	})
	t.Run("a title longer than the column is refused before the database", func(t *testing.T) {
		p := valid()
		p.Title = strings.Repeat("x", 201)
		if err := p.Validate(); err == nil {
			t.Error("Validate() = nil, want an error for a 201-character title")
		}
	})
}

func TestStudyMaterialValidate(t *testing.T) {
	t.Parallel()
	valid := func() domain.StudyMaterial {
		return domain.StudyMaterial{Title: "Worksheet", FileURL: "https://example.test/w.pdf", SubjectID: "sub-1", TeacherID: "stf-1"}
	}
	tests := []struct {
		name    string
		edit    func(m *domain.StudyMaterial)
		wantErr error
	}{
		{name: "a complete material is valid", edit: func(*domain.StudyMaterial) {}},
		{name: "a blank title is refused", edit: func(m *domain.StudyMaterial) { m.Title = " " }, wantErr: domain.ErrInvalidMaterialTitle},
		{name: "a blank file URL is refused", edit: func(m *domain.StudyMaterial) { m.FileURL = "\t" }, wantErr: domain.ErrInvalidMaterialTitle},
		{name: "a missing subject is refused", edit: func(m *domain.StudyMaterial) { m.SubjectID = "" }, wantErr: domain.ErrInvalidMaterialTitle},
		{name: "a missing teacher is refused", edit: func(m *domain.StudyMaterial) { m.TeacherID = "" }, wantErr: domain.ErrInvalidMaterialTitle},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			m := valid()
			tt.edit(&m)
			assertValidation(t, m.Validate(), tt.wantErr, "")
		})
	}

	t.Run("defaults fill an empty type and status", func(t *testing.T) {
		t.Parallel()
		m := valid()
		if err := m.Validate(); err != nil {
			t.Fatal(err)
		}
		if m.MaterialType != domain.MaterialTypeDocument || m.Status != domain.MaterialStatusPublished {
			t.Errorf("type %q, status %q; want DOCUMENT, PUBLISHED", m.MaterialType, m.Status)
		}
	})
	t.Run("an unknown type or status is refused", func(t *testing.T) {
		m := valid()
		m.MaterialType, m.Status = "EXECUTABLE", "LEAKED"
		if err := m.Validate(); err == nil {
			t.Error("Validate() = nil, want an error for an unknown type and status")
		}
	})
}

func TestStudyMaterialVisibleToLearners(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC)
	past, future := now.Add(-time.Hour), now.Add(time.Hour)
	tests := []struct {
		name      string
		status    domain.MaterialStatus
		publishAt *time.Time
		want      bool
	}{
		{"published", domain.MaterialStatusPublished, nil, true},
		{"published, publish time passed", domain.MaterialStatusPublished, &past, true},
		{"published, publish time now", domain.MaterialStatusPublished, &now, true},
		{"published, publish time ahead", domain.MaterialStatusPublished, &future, false},
		{"scheduled, time passed", domain.MaterialStatusScheduled, &past, true},
		{"scheduled, time ahead", domain.MaterialStatusScheduled, &future, false},
		{"scheduled with no time", domain.MaterialStatusScheduled, nil, false},
		{"draft", domain.MaterialStatusDraft, nil, false},
		{"draft with a past time", domain.MaterialStatusDraft, &past, false},
		{"unknown status", domain.MaterialStatus("ARCHIVED"), nil, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			m := domain.StudyMaterial{Status: tt.status, PublishAt: tt.publishAt}
			if got := m.VisibleToLearners(now); got != tt.want {
				t.Errorf("VisibleToLearners = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestLessonPlanAndMaterialValidate_EnumsAndLengths(t *testing.T) {
	t.Parallel()
	plan := func(edit func(p *domain.LessonPlan)) error {
		p := domain.LessonPlan{Title: "Fractions", TeacherID: "stf-1", SubjectID: "sub-1", ClassID: "c1", AcademicYearID: "y1"}
		edit(&p)
		return p.Validate()
	}
	material := func(edit func(m *domain.StudyMaterial)) error {
		m := domain.StudyMaterial{Title: "Worksheet", FileURL: "https://example.test/w.pdf", SubjectID: "sub-1", TeacherID: "stf-1"}
		edit(&m)
		return m.Validate()
	}
	tests := []struct {
		name    string
		err     error
		wantErr error
		wantMsg string
	}{
		{"every plan status is accepted", plan(func(p *domain.LessonPlan) { p.Status = domain.LessonPlanStatusCancelled }), nil, ""},
		{"a lower-case plan status is accepted", plan(func(p *domain.LessonPlan) { p.Status = "in_progress" }), nil, ""},
		{"an unknown plan status is refused", plan(func(p *domain.LessonPlan) { p.Status = "DONE" }), domain.ErrInvalidLessonPlanStatus, ""},
		{"a 200-character title is accepted", plan(func(p *domain.LessonPlan) { p.Title = strings.Repeat("t", 200) }), nil, ""},
		{"a 101-character topic is refused", plan(func(p *domain.LessonPlan) { p.Topic = strings.Repeat("t", 101) }), nil, "topic must be at most 100"},
		{"a 101-character unit is refused", plan(func(p *domain.LessonPlan) { p.UnitChapter = strings.Repeat("u", 101) }), nil, "unit_chapter must be at most 100"},
		{"overlong objectives are refused", plan(func(p *domain.LessonPlan) { p.LearningObjectives = strings.Repeat("o", 10001) }), nil, "learning_objectives must be at most"},
		{"every material type is accepted", material(func(m *domain.StudyMaterial) { m.MaterialType = domain.MaterialTypeVideoLink }), nil, ""},
		{"an unknown material type is refused", material(func(m *domain.StudyMaterial) { m.MaterialType = "EXECUTABLE" }), domain.ErrInvalidMaterialType, ""},
		{"an unknown material status is refused", material(func(m *domain.StudyMaterial) { m.Status = "LEAKED" }), domain.ErrInvalidMaterialStatus, ""},
		{"a lower-case material status is accepted", material(func(m *domain.StudyMaterial) { m.Status = "draft" }), nil, ""},
		{"a 201-character material title is refused", material(func(m *domain.StudyMaterial) { m.Title = strings.Repeat("t", 201) }), nil, "title must be at most 200"},
		{"an overlong file URL is refused", material(func(m *domain.StudyMaterial) { m.FileURL = "https://x.test/" + strings.Repeat("a", 2048) }), nil, "file_url must be at most"},
		{"an overlong MIME type is refused", material(func(m *domain.StudyMaterial) { m.MimeType = strings.Repeat("m", 101) }), nil, "mime_type must be at most 100"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			assertValidation(t, tt.err, tt.wantErr, tt.wantMsg)
		})
	}
	t.Run("statuses and types are stored upper-case", func(t *testing.T) {
		t.Parallel()
		p := domain.LessonPlan{Title: "F", TeacherID: "s", SubjectID: "s", ClassID: "c", AcademicYearID: "y", Status: "completed"}
		m := domain.StudyMaterial{Title: "W", FileURL: "u", SubjectID: "s", TeacherID: "t", MaterialType: "worksheet", Status: "scheduled"}
		if p.Validate() != nil || m.Validate() != nil {
			t.Fatal("valid values refused")
		}
		if p.Status != domain.LessonPlanStatusCompleted || m.MaterialType != domain.MaterialTypeWorksheet || m.Status != domain.MaterialStatusScheduled {
			t.Errorf("stored %q, %q, %q; want upper case", p.Status, m.MaterialType, m.Status)
		}
	})
}
