package admin_test

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/ratanachh/skool-management/client/web/internal/domain"
	"github.com/ratanachh/skool-management/client/web/views/layouts"
	"github.com/ratanachh/skool-management/client/web/views/pages/admin"
)

// Exam setup render tests (INC2-07).

func TestExamTypeLabelsCopyFormalStudentLabels(t *testing.T) {
	tests := []struct {
		lang, examType, want string
	}{
		{"en", "MID_TERM", "Mid-term"},
		{"en", "UNIT_TEST", "Unit test"},
		{"km", "MID_TERM", "ការប្រឡងពាក់កណ្តាលឆមាស"},
		{"km", "FINAL", "ការប្រឡងបញ្ចប់ឆមាស"},
		{"en", "ORAL", "ORAL"},
	}
	for _, tt := range tests {
		if got := admin.ExamTypeLabel(tt.lang, tt.examType); got != tt.want {
			t.Errorf("ExamTypeLabel(%s, %s) = %q, want %q", tt.lang, tt.examType, got, tt.want)
		}
	}
}

func TestExamStatusBadgeMapping(t *testing.T) {
	tests := []struct {
		status, label, variant string
	}{
		{"SCHEDULED", "Scheduled", "info"},
		{"PUBLISHED", "Published", "success"},
		{"COMPLETED", "Completed", "neutral"},
		{"ARCHIVED", "ARCHIVED", "neutral"},
	}
	for _, tt := range tests {
		if got := admin.ExamStatusLabel("en", tt.status); got != tt.label {
			t.Errorf("label(%s) = %q, want %q", tt.status, got, tt.label)
		}
		if got := admin.ExamStatusVariant(tt.status); got != tt.variant {
			t.Errorf("variant(%s) = %q, want %q", tt.status, got, tt.variant)
		}
	}
}

func TestExamDateFormats(t *testing.T) {
	tests := []struct {
		lang, in, want string
	}{
		{"en", "2026-11-28", "28 Nov 2026"},
		{"km", "2026-11-28", "28 វិច្ឆិកា 2026"},
		{"en", "2026-12-01T00:00:00Z", "1 Dec 2026"},
		{"en", "soon", "soon"},
	}
	for _, tt := range tests {
		if got := admin.ExamDate(tt.lang, tt.in); got != tt.want {
			t.Errorf("ExamDate(%s, %s) = %q, want %q", tt.lang, tt.in, got, tt.want)
		}
	}
	if got := admin.ExamDateRange("en", "2026-12-01", "2026-12-01"); got != "1 Dec 2026" {
		t.Errorf("one-day range = %q", got)
	}
}

func TestExamScaleSummary(t *testing.T) {
	scale := domain.GradingScale{Name: "Standard", Rules: []domain.GradeRule{
		{MinScore: 0, MaxScore: 49.99, Grade: "F"}, {MinScore: 90, MaxScore: 100, Grade: "A"}, {MinScore: 50, MaxScore: 89.99, Grade: "C"}}}
	if got := admin.ScaleSummary("en", scale); got != "Standard · A–F · 3 grades" {
		t.Errorf("ScaleSummary = %q", got)
	}
}

func renderExamDetail(t *testing.T, data admin.ExamDetailData) string {
	t.Helper()
	var buf bytes.Buffer
	if err := admin.ExamDetail(layouts.AdminContext{Lang: "en", SchoolName: "Riverside"}, data).Render(context.Background(), &buf); err != nil {
		t.Fatal(err)
	}
	return buf.String()
}

func TestExamDetailRenderIsCSPSafeAndTouchSized(t *testing.T) {
	html := renderExamDetail(t, admin.ExamDetailData{
		Exam:          domain.Exam{ID: "ex-1", Name: "Mid", ExamType: "MID_TERM", Status: "SCHEDULED"},
		Classes:       []domain.GradeClass{{ID: "c1", Name: "Grade 7"}},
		Subjects:      []domain.Subject{{ID: "s1", Name: "Maths"}},
		Years:         []admin.ExamYearOption{{ID: "y1", Name: "2026-2027"}},
		EditToken:     "edit-tok",
		ScheduleToken: "sched-tok",
		ScaleToken:    "scale-tok",
	})
	start := strings.Index(html, `x-data="examSetup"`)
	if start < 0 {
		t.Fatal("page does not use the examSetup component")
	}
	page := html[start:]
	for _, banned := range []string{"<script", " onclick=", " onchange=", " onsubmit="} {
		if strings.Contains(page, banned) {
			t.Errorf("exam page has CSP-unsafe markup %q", banned)
		}
	}
	if !strings.Contains(page, "min-h-[44px]") {
		t.Error("controls are not 44px touch targets")
	}
	if strings.Contains(page, `name="section_id"`) || strings.Contains(page, `name="status"`) {
		t.Error("exam setup must have no section picker and no status field")
	}
	if !strings.Contains(page, `role="dialog"`) || !strings.Contains(page, `aria-modal="true"`) {
		t.Error("the edit modal is not an accessible dialog")
	}
}

func TestExamDetailRenderStates(t *testing.T) {
	base := domain.Exam{ID: "ex-1", Name: "Mid", ExamType: "MID_TERM", Status: "SCHEDULED"}

	html := renderExamDetail(t, admin.ExamDetailData{Exam: base, ScaleToken: "t", ScheduleToken: "t"})
	for _, want := range []string{"No grading scales yet", "Create the standard A–F scale", "No subjects yet",
		"Add classes and subjects to the school"} {
		if !strings.Contains(html, want) {
			t.Errorf("empty state missing %q", want)
		}
	}

	html = renderExamDetail(t, admin.ExamDetailData{Exam: base, ScalesError: true, SchedulesError: true})
	if strings.Count(html, `data-testid="list-error"`) != 2 {
		t.Error("each failed card shows its own error")
	}
	if strings.Contains(html, "Add subject</button>") {
		t.Error("the add form must not show when the schedules are unknown")
	}
}
