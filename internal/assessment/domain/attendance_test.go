package domain_test

import (
	"testing"

	"github.com/ratanachh/skool-management/internal/assessment/domain"
)

func TestAttendance_StatusAndModeValidation(t *testing.T) {
	t.Parallel()
	for _, st := range []domain.AttendanceStatus{
		domain.StatusPresent, domain.StatusAbsent, domain.StatusLate, domain.StatusExcused, domain.StatusHalfDay, "present",
	} {
		if !domain.IsValidAttendanceStatus(st) {
			t.Errorf("IsValidAttendanceStatus(%q) = false, want true", st)
		}
	}
	if domain.IsValidAttendanceStatus("UNKNOWN") {
		t.Error("IsValidAttendanceStatus(UNKNOWN) = true, want false")
	}

	for _, m := range []domain.AttendanceMode{domain.ModeDaily, domain.ModePeriod, "daily"} {
		if !domain.IsValidAttendanceMode(m) {
			t.Errorf("IsValidAttendanceMode(%q) = false, want true", m)
		}
	}
	if domain.IsValidAttendanceMode("WEEKLY") {
		t.Error("IsValidAttendanceMode(WEEKLY) = true, want false")
	}
}

func TestAttendanceRecord_Validate(t *testing.T) {
	t.Parallel()
	base := func() domain.AttendanceRecord {
		return domain.AttendanceRecord{
			SchoolID:  "s1",
			StudentID: "st1",
			ClassID:   "c1",
			SectionID: "sec1",
			Date:      "2026-06-01",
		}
	}
	r := base()
	if err := r.Validate(); err != nil {
		t.Fatalf("valid record failed: %v", err)
	}
	if r.AttendanceMode != domain.ModeDaily || r.Status != domain.StatusPresent {
		t.Errorf("defaults not applied: mode=%s status=%s", r.AttendanceMode, r.Status)
	}

	for _, rawMode := range []domain.AttendanceMode{"daily", "Daily", "period", "Period"} {
		rec := base()
		rec.AttendanceMode = rawMode
		if err := rec.Validate(); err != nil {
			t.Fatalf("Validate(%q) failed: %v", rawMode, err)
		}
		if got, want := string(rec.AttendanceMode), string(domain.NormalizeAttendanceMode(rawMode)); got != want {
			t.Errorf("Validate(%q) mode = %q, want %q", rawMode, got, want)
		}
	}

	for _, tc := range []struct {
		name  string
		build func(*domain.AttendanceRecord)
	}{
		{"missing school", func(x *domain.AttendanceRecord) { x.SchoolID = "" }},
		{"missing student", func(x *domain.AttendanceRecord) { x.StudentID = "" }},
		{"missing class", func(x *domain.AttendanceRecord) { x.ClassID = "" }},
		{"missing section", func(x *domain.AttendanceRecord) { x.SectionID = "" }},
		{"missing date", func(x *domain.AttendanceRecord) { x.Date = "" }},
		{"invalid mode", func(x *domain.AttendanceRecord) { x.AttendanceMode = "BAD" }},
		{"invalid status", func(x *domain.AttendanceRecord) { x.Status = "BAD" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			x := base()
			tc.build(&x)
			if err := x.Validate(); err == nil {
				t.Errorf("%s: expected validation error", tc.name)
			}
		})
	}
}

func TestAttendanceSummary_CalculatePercentage(t *testing.T) {
	t.Parallel()
	empty := domain.AttendanceSummary{}
	empty.CalculatePercentage()
	if empty.AttendancePercentage != 0 {
		t.Errorf("empty percentage = %v, want 0", empty.AttendancePercentage)
	}

	s := domain.AttendanceSummary{TotalStudents: 10, PresentCount: 6, LateCount: 2, HalfDayCount: 2, AbsentCount: 0}
	s.CalculatePercentage()
	if s.AttendancePercentage != 90.0 {
		t.Errorf("percentage = %v, want 90.0", s.AttendancePercentage)
	}
}
