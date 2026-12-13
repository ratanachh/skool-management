package teacher_test

import (
	"bytes"
	"context"
	stdhtml "html"
	"strings"
	"testing"
	"unicode"

	"github.com/ratanachh/skool-management/client/web/views/pages/teacher"
)

func TestTeacherPages_RenderNotAvailable(t *testing.T) {
	t.Parallel()

	var buf bytes.Buffer
	if err := teacher.Attendance("en", "Teacher User", "Greenwood High").Render(context.Background(), &buf); err != nil {
		t.Fatalf("failed to render Attendance: %v", err)
	}
	html := buf.String()

	if !strings.Contains(html, "Coming in a later update") {
		t.Error("Attendance missing 'Coming in a later update'")
	}
	if !strings.Contains(html, "Marking attendance will be available here in a later update.") {
		t.Error("Attendance missing feature text")
	}
	if !strings.Contains(html, `data-testid="not-available"`) {
		t.Error("Attendance missing data-testid='not-available'")
	}
	if strings.Contains(strings.ToLower(html), `action="/teacher/attendance"`) || strings.Contains(strings.ToLower(html), `hx-post="/teacher/attendance"`) {
		t.Error("Attendance page must post nothing (no attendance form or hx-post)")
	}
}

func TestTeacherPages_NoInventedDigits(t *testing.T) {
	t.Parallel()

	pages := []struct {
		name     string
		renderFn func() (string, error)
	}{
		{"DashboardContent_Empty", func() (string, error) {
			var buf bytes.Buffer
			err := teacher.DashboardContent(teacher.DashboardProps{
				Lang:                 "en",
				UserName:             "Teacher User",
				SchoolName:           "Greenwood High",
				TotalTodayClasses:    "",
				PendingUngradedCount: "",
			}).Render(context.Background(), &buf)
			return buf.String(), err
		}},
		{"ClassesContent_Empty", func() (string, error) {
			var buf bytes.Buffer
			err := teacher.ClassesContent(teacher.ClassesProps{
				Lang:       "en",
				UserName:   "Teacher User",
				SchoolName: "Greenwood High",
			}).Render(context.Background(), &buf)
			return buf.String(), err
		}},
		{"ScheduleContent_Empty", func() (string, error) {
			var buf bytes.Buffer
			err := teacher.ScheduleContent(teacher.ScheduleProps{
				Lang:       "en",
				UserName:   "Teacher User",
				SchoolName: "Greenwood High",
			}).Render(context.Background(), &buf)
			return buf.String(), err
		}},
		{"Attendance", func() (string, error) {
			var buf bytes.Buffer
			err := teacher.Attendance("en", "Teacher User", "Greenwood High").Render(context.Background(), &buf)
			return buf.String(), err
		}},
	}

	for _, p := range pages {
		t.Run(p.name, func(t *testing.T) {
			t.Parallel()
			html, err := p.renderFn()
			if err != nil {
				t.Fatalf("failed to render %s: %v", p.name, err)
			}

			content := html
			if p.name == "Attendance" {
				startIdx := strings.Index(html, `data-testid="not-available"`)
				if startIdx == -1 {
					t.Fatalf("%s missing data-testid='not-available'", p.name)
				}
				content = html[startIdx:]
			}

			inTag := false
			var textOnly strings.Builder
			for _, r := range content {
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

			for _, r := range stdhtml.UnescapeString(textOnly.String()) {
				if unicode.IsDigit(r) {
					t.Errorf("%s text contains digit %q in content: %s", p.name, string(r), textOnly.String())
				}
			}
		})
	}
}
