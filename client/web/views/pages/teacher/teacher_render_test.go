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

// The attendance page is the grid (no "not available yet" panel): one toggle per pupil
// with its status and an accessible label, live counts, a save form that never carries a taker.
func TestTeacherAttendanceGridRenders(t *testing.T) {
	t.Parallel()
	props := teacher.AttendanceProps{
		Lang: "en", UserName: "Teacher User", SchoolName: "Greenwood High",
		Options: []teacher.AttendanceOption{{Value: "c7|s7a", Label: "Grade 7 · Section A", Selected: true}, {Value: "c8|s8b", Label: "Grade 8 · Section B"}},
		Title:   "Grade 7 · Section A",
		ClassID: "c7", SectionID: "s7a", Date: "2026-12-15", MinDate: "2026-12-08", MaxDate: "2026-12-15",
		Mode: "DAILY", ShowModeSwitch: true, ShowGrid: true, AlreadySaved: true, SaveToken: "tok",
		Pupils: []teacher.AttendancePupil{
			{StudentID: "st-1", Name: "Sok <Dara>", Roll: "01", Status: "ABSENT"},
			{StudentID: "st-2", Name: "Chan Bopha", Roll: "02", Status: "PRESENT"},
			{StudentID: "st-3", Name: "Keo Mony", Status: "EXCUSED"},
		},
	}
	var buf bytes.Buffer
	if err := teacher.Attendance(props).Render(context.Background(), &buf); err != nil {
		t.Fatal(err)
	}
	html := buf.String()
	for _, want := range []string{
		`hx-post="/teacher/attendance"`, `name="form_token" value="tok"`, `name="target" value="c7|s7a"`,
		`name="status_st-1" value="ABSENT"`, `name="status_st-3" value="EXCUSED"`,
		`aria-label="Sok &lt;Dara&gt;: Absent. Tap to change."`, "Excused",
		"Present 1 · Absent 1 · Late 0", "Attendance was already saved for this day.",
		`min="2026-12-08"`, `max="2026-12-15"`, `<option value="c7|s7a" selected>`,
		"Whole day", "By period", `/static/js/teacher_attendance.js`, "min-h-14", "min-h-11",
	} {
		if !strings.Contains(html, want) {
			t.Errorf("grid lacks %q", want)
		}
	}
	for _, unwanted := range []string{`data-testid="not-available"`, "taken_by_teacher_id", "Sok <Dara>"} {
		if strings.Contains(html, unwanted) {
			t.Errorf("grid contains %q", unwanted)
		}
	}

	// One section only: shown as text, not a select.
	props.Options = props.Options[:1]
	buf.Reset()
	if err := teacher.AttendanceContent(props).Render(context.Background(), &buf); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(buf.String(), `data-testid="attendance-single-class"`) || strings.Contains(buf.String(), `data-testid="attendance-class-select"`) {
		t.Error("a single section must be text, not a select")
	}

	// Khmer.
	props.Lang = "km"
	buf.Reset()
	if err := teacher.AttendanceContent(props).Render(context.Background(), &buf); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(buf.String(), "រក្សាទុកវត្តមាន") {
		t.Error("Khmer save button missing")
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
		{"AttendanceContent_NoClasses", func() (string, error) {
			var buf bytes.Buffer
			err := teacher.AttendanceContent(teacher.AttendanceProps{Lang: "en", NoClasses: true}).Render(context.Background(), &buf)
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
