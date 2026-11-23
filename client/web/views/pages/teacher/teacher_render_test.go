package teacher_test

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"unicode"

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
			endIdx := strings.Index(cardContent, `</div>` + "\n" + `</div>`)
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
