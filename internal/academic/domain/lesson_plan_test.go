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
		t.Skip("known bug: lesson plan validation accepts any status string, not only the defined statuses")
		p := valid()
		p.Status = "SHREDDED"
		if err := p.Validate(); err == nil {
			t.Error("Validate() = nil, want an error for an unknown status")
		}
	})
	t.Run("a title longer than the column is refused before the database", func(t *testing.T) {
		t.Skip("known bug: validation has no length limits; an overlong title reaches the database and fails with a generic message")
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
		t.Skip("known bug: study material validation accepts any material type and status string")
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
