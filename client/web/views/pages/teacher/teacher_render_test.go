package teacher_test

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"unicode"

	"github.com/ratanachh/skool-management/client/web/internal/domain"
	"github.com/ratanachh/skool-management/client/web/views/components/marksheet"
	"github.com/ratanachh/skool-management/client/web/views/pages/teacher"
)

func TestTeacherPages_RenderNotAvailable(t *testing.T) {
	tests := []struct {
		name       string
		renderFn   func() (string, error)
		featureKey string
		expectText string
	}{
		{
			name: "Dashboard",
			renderFn: func() (string, error) {
				var buf bytes.Buffer
				err := teacher.Dashboard("en", "Teacher User", "Greenwood High").Render(context.Background(), &buf)
				return buf.String(), err
			},
			featureKey: "teacher.notAvailable.dashboard",
			expectText: "Your teaching overview will be available here in a later update.",
		},
		{
			name: "Classes",
			renderFn: func() (string, error) {
				var buf bytes.Buffer
				err := teacher.Classes("en", "Teacher User", "Greenwood High").Render(context.Background(), &buf)
				return buf.String(), err
			},
			featureKey: "teacher.notAvailable.classes",
			expectText: "Your class lists will be available here in a later update.",
		},
		{
			name: "Attendance",
			renderFn: func() (string, error) {
				var buf bytes.Buffer
				err := teacher.Attendance("en", "Teacher User", "Greenwood High").Render(context.Background(), &buf)
				return buf.String(), err
			},
			featureKey: "teacher.notAvailable.attendance",
			expectText: "Marking attendance will be available here in a later update.",
		},
		{
			name: "Grading",
			renderFn: func() (string, error) {
				var buf bytes.Buffer
				err := teacher.Grading("en", "Teacher User", "Greenwood High").Render(context.Background(), &buf)
				return buf.String(), err
			},
			featureKey: "teacher.notAvailable.grading",
			expectText: "Grading will be available here in a later update.",
		},
		{
			name: "Schedule",
			renderFn: func() (string, error) {
				var buf bytes.Buffer
				err := teacher.Schedule("en", "Teacher User", "Greenwood High").Render(context.Background(), &buf)
				return buf.String(), err
			},
			featureKey: "teacher.notAvailable.schedule",
			expectText: "Your teaching schedule will be available here in a later update.",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			html, err := tt.renderFn()
			if err != nil {
				t.Fatalf("failed to render %s: %v", tt.name, err)
			}

			// Must contain NotAvailable component title and localized feature message
			if !strings.Contains(html, "Coming in a later update") {
				t.Errorf("%s missing 'Coming in a later update'", tt.name)
			}
			if !strings.Contains(html, tt.expectText) {
				t.Errorf("%s missing feature text %q", tt.name, tt.expectText)
			}
			if !strings.Contains(html, `data-testid="not-available"`) {
				t.Errorf("%s missing data-testid='not-available'", tt.name)
			}

			// Attendance must not contain any form or post action to submit attendance (AC9)
			if tt.name == "Attendance" {
				if strings.Contains(strings.ToLower(html), `action="/teacher/attendance"`) || strings.Contains(strings.ToLower(html), `hx-post="/teacher/attendance"`) {
					t.Errorf("Attendance page must post nothing (no attendance form or hx-post)")
				}
			}
		})
	}
}

func TestTeacherPages_NoInventedDigits(t *testing.T) {
	// Teacher pages show no invented figures, names, or dates (C3, AC9).
	// Within the main content area (inside the not-available container), there must be no digits.
	pages := []struct {
		name     string
		renderFn func() (string, error)
	}{
		{"Dashboard", func() (string, error) {
			var buf bytes.Buffer
			err := teacher.Dashboard("en", "Teacher User", "Greenwood High").Render(context.Background(), &buf)
			return buf.String(), err
		}},
		{"Classes", func() (string, error) {
			var buf bytes.Buffer
			err := teacher.Classes("en", "Teacher User", "Greenwood High").Render(context.Background(), &buf)
			return buf.String(), err
		}},
		{"Attendance", func() (string, error) {
			var buf bytes.Buffer
			err := teacher.Attendance("en", "Teacher User", "Greenwood High").Render(context.Background(), &buf)
			return buf.String(), err
		}},
		{"Grading", func() (string, error) {
			var buf bytes.Buffer
			err := teacher.Grading("en", "Teacher User", "Greenwood High").Render(context.Background(), &buf)
			return buf.String(), err
		}},
		{"Schedule", func() (string, error) {
			var buf bytes.Buffer
			err := teacher.Schedule("en", "Teacher User", "Greenwood High").Render(context.Background(), &buf)
			return buf.String(), err
		}},
	}

	for _, p := range pages {
		t.Run(p.name, func(t *testing.T) {
			html, err := p.renderFn()
			if err != nil {
				t.Fatalf("failed to render %s: %v", p.name, err)
			}

			// Extract the not-available container text
			startIdx := strings.Index(html, `data-testid="not-available"`)
			if startIdx == -1 {
				t.Fatalf("%s missing data-testid='not-available'", p.name)
			}
			cardContent := html[startIdx:]
			endIdx := strings.Index(cardContent, `</div>`+"\n"+`</div>`)
			if endIdx != -1 {
				cardContent = cardContent[:endIdx]
			}

			// Strip HTML tags and verify no digits in the text
			inTag := false
			var textOnly strings.Builder
			for _, r := range cardContent {
				if r == '<' {
					inTag = true
					continue
				}
				if r == '>' {
					inTag = false
					continue
				}
				if !inTag {
					textOnly.WriteRune(r)
				}
			}

			for _, r := range textOnly.String() {
				if unicode.IsDigit(r) {
					t.Errorf("%s text contains digit %q in card content: %s", p.name, string(r), textOnly.String())
				}
			}
		})
	}
}

func TestTeacherExamPages_RenderInEnglishAndKhmer(t *testing.T) {
	m := 90.0
	exams := []domain.TeacherExamSummary{
		{
			ID:        "exm-1",
			Name:      "Midterm",
			StartDate: "2026-10-12",
			EndDate:   "2026-10-16",
			Status:    "DRAFT",
			Schedules: []domain.TeacherExamSchedule{{ID: "s-1", SubjectName: "Math"}},
		},
	}
	props := marksheet.MarksheetProps{
		Lang:          "km",
		BasePath:      "/teacher/exams/exm-1",
		BackURL:       "/teacher/exams",
		BackLabel:     "ត្រឡប់",
		SaveAction:    "/teacher/exams/exm-1/save",
		PublishAction: "/teacher/exams/exm-1/publish",
		SaveToken:     "tok-save",
		PublishToken:  "tok-pub",
		View: domain.ExamMarksheetView{
			Exam:               domain.Exam{ID: "exm-1", Name: "Midterm", Status: "DRAFT"},
			Schedules:          []domain.TeacherExamSchedule{{ID: "s-1", SubjectName: "Math", MaxMarks: 100, PassMarks: 50}},
			SelectedScheduleID: "s-1",
			Pupils:             []domain.MarksheetPupilRow{{StudentID: "stu-1", StudentName: "Alex", MarksObtained: &m}},
			CanPublish:         true,
		},
	}

	var listBuf bytes.Buffer
	if err := teacher.Exams("en", exams, "", "Sarah", "Skool").Render(context.Background(), &listBuf); err != nil {
		t.Fatalf("render Exams: %v", err)
	}
	if !strings.Contains(listBuf.String(), "Midterm") {
		t.Fatalf("expected Midterm in Exams output")
	}

	var markBuf bytes.Buffer
	if err := teacher.ExamMarks("km", props, "Sarah", "Skool").Render(context.Background(), &markBuf); err != nil {
		t.Fatalf("render ExamMarks: %v", err)
	}
	if !strings.Contains(markBuf.String(), "ប្រកាសលទ្ធផល") {
		t.Fatalf("expected Khmer publish label in ExamMarks output")
	}
}
