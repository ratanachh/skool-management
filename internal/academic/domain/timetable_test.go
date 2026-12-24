package domain_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/ratanachh/skool-management/internal/academic/domain"
)

func TestIsValidDayOfWeek(t *testing.T) {
	t.Parallel()
	for day, want := range map[domain.DayOfWeek]bool{
		"MONDAY": true, "sunday": true, "Friday": true, "ALL": true,
		"": false, "MON": false, "HOLIDAY": false, " MONDAY": false,
	} {
		if got := domain.IsValidDayOfWeek(day); got != want {
			t.Errorf("IsValidDayOfWeek(%q) = %v, want %v", day, got, want)
		}
	}
}

func TestTimetablePeriodValidate(t *testing.T) {
	t.Parallel()
	valid := func() domain.TimetablePeriod {
		return domain.TimetablePeriod{Name: "Period 1", StartTime: "08:00", EndTime: "08:50"}
	}
	tests := []struct {
		name    string
		edit    func(p *domain.TimetablePeriod)
		wantErr error
	}{
		{name: "a morning period is valid", edit: func(*domain.TimetablePeriod) {}},
		{name: "a one-minute period is valid", edit: func(p *domain.TimetablePeriod) { p.StartTime, p.EndTime = "08:00", "08:01" }},
		{name: "a named weekday is valid", edit: func(p *domain.TimetablePeriod) { p.DayOfWeek = domain.DayFriday }},
		{name: "a blank name is refused", edit: func(p *domain.TimetablePeriod) { p.Name = " " }, wantErr: domain.ErrInvalidPeriodName},
		{name: "a missing start is refused", edit: func(p *domain.TimetablePeriod) { p.StartTime = "" }, wantErr: domain.ErrInvalidTimeRange},
		{name: "a missing end is refused", edit: func(p *domain.TimetablePeriod) { p.EndTime = "" }, wantErr: domain.ErrInvalidTimeRange},
		{name: "an end equal to the start is refused", edit: func(p *domain.TimetablePeriod) { p.EndTime = p.StartTime }, wantErr: domain.ErrInvalidTimeRange},
		{name: "an end before the start is refused", edit: func(p *domain.TimetablePeriod) { p.StartTime, p.EndTime = "09:00", "08:00" }, wantErr: domain.ErrInvalidTimeRange},
		{name: "an unknown day is refused", edit: func(p *domain.TimetablePeriod) { p.DayOfWeek = "FUNDAY" }, wantErr: domain.ErrInvalidDayOfWeek},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			p := valid()
			tt.edit(&p)
			assertValidation(t, p.Validate(), tt.wantErr, "")
		})
	}

	t.Run("defaults fill an empty type and day", func(t *testing.T) {
		t.Parallel()
		p := valid()
		if err := p.Validate(); err != nil {
			t.Fatal(err)
		}
		if p.Type != domain.PeriodTypeLesson || p.DayOfWeek != domain.DayAll {
			t.Errorf("type %q, day %q; want LESSON, ALL", p.Type, p.DayOfWeek)
		}
	})
	t.Run("times without a leading zero compare as clock times", func(t *testing.T) {
		p := valid()
		p.StartTime, p.EndTime = "9:00", "10:00"
		if err := p.Validate(); err != nil {
			t.Errorf("9:00-10:00: Validate() = %v, want nil", err)
		}
		p.StartTime, p.EndTime = "aa", "zz"
		if err := p.Validate(); err == nil {
			t.Error("aa-zz: Validate() = nil, want an error")
		}
	})
	t.Run("an unknown period type is refused", func(t *testing.T) {
		p := valid()
		p.Type = "NAP"
		if err := p.Validate(); err == nil {
			t.Error("Validate() = nil, want ErrInvalidPeriodType")
		}
	})
}

func TestTimetableSlotValidate(t *testing.T) {
	t.Parallel()
	valid := func() domain.TimetableSlot {
		return domain.TimetableSlot{SchoolID: "s1", AcademicYearID: "y1", ClassID: "c1", SubjectID: "sub-1", PeriodID: "p1", DayOfWeek: domain.DayMonday}
	}
	tests := []struct {
		name    string
		edit    func(s *domain.TimetableSlot)
		wantErr error
		wantMsg string
	}{
		{name: "a complete slot is valid", edit: func(*domain.TimetableSlot) {}},
		{name: "a slot with no teacher or room is valid", edit: func(s *domain.TimetableSlot) { s.TeacherID, s.RoomNumber = "", "" }},
		{name: "a missing school is refused", edit: func(s *domain.TimetableSlot) { s.SchoolID = "" }, wantMsg: "are required"},
		{name: "a missing year is refused", edit: func(s *domain.TimetableSlot) { s.AcademicYearID = "" }, wantMsg: "are required"},
		{name: "a missing class is refused", edit: func(s *domain.TimetableSlot) { s.ClassID = "" }, wantMsg: "are required"},
		{name: "a missing subject is refused", edit: func(s *domain.TimetableSlot) { s.SubjectID = "" }, wantMsg: "are required"},
		{name: "a missing period is refused", edit: func(s *domain.TimetableSlot) { s.PeriodID = "" }, wantMsg: "are required"},
		{name: "an unknown day is refused", edit: func(s *domain.TimetableSlot) { s.DayOfWeek = "MON" }, wantErr: domain.ErrInvalidDayOfWeek},
		{name: "an empty day is refused", edit: func(s *domain.TimetableSlot) { s.DayOfWeek = "" }, wantErr: domain.ErrInvalidDayOfWeek},
		{name: "ALL is refused: a slot is on one day", edit: func(s *domain.TimetableSlot) { s.DayOfWeek = domain.DayAll }, wantErr: domain.ErrInvalidDayOfWeek},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s := valid()
			tt.edit(&s)
			assertValidation(t, s.Validate(), tt.wantErr, tt.wantMsg)
		})
	}

	t.Run("lower-case all is refused like ALL", func(t *testing.T) {
		s := valid()
		s.DayOfWeek = "all"
		if err := s.Validate(); err == nil {
			t.Error("Validate() = nil, want ErrInvalidDayOfWeek")
		}
	})
}

func TestTimetablePeriodValidate_Normalises(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name               string
		start, end         string
		periodType         domain.PeriodType
		day                domain.DayOfWeek
		wantStart, wantEnd string
		wantType           domain.PeriodType
		wantDay            domain.DayOfWeek
	}{
		{"a one-digit hour is stored with two", "9:00", "9:45", "", "", "09:00", "09:45", domain.PeriodTypeLesson, domain.DayAll},
		{"a lower-case type and day are stored upper-case", "08:00", "08:20", "break", "monday", "08:00", "08:20", domain.PeriodTypeBreak, domain.DayMonday},
		{"lower-case all is ALL", "13:00", "14:00", "Assembly", "all", "13:00", "14:00", domain.PeriodTypeAssembly, domain.DayAll},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			p := domain.TimetablePeriod{Name: "P", StartTime: tt.start, EndTime: tt.end, Type: tt.periodType, DayOfWeek: tt.day}
			if err := p.Validate(); err != nil {
				t.Fatal(err)
			}
			if p.StartTime != tt.wantStart || p.EndTime != tt.wantEnd || p.Type != tt.wantType || p.DayOfWeek != tt.wantDay {
				t.Errorf("got %s-%s %s %s, want %s-%s %s %s", p.StartTime, p.EndTime, p.Type, p.DayOfWeek,
					tt.wantStart, tt.wantEnd, tt.wantType, tt.wantDay)
			}
		})
	}
	for _, times := range [][2]string{{"25:00", "26:00"}, {"08:60", "09:00"}, {"8", "9"}, {"08:00", "07:59"}, {"10:00", "9:00"}} {
		p := domain.TimetablePeriod{Name: "P", StartTime: times[0], EndTime: times[1]}
		if err := p.Validate(); !errors.Is(err, domain.ErrInvalidTimeRange) {
			t.Errorf("%s-%s: Validate() = %v, want ErrInvalidTimeRange", times[0], times[1], err)
		}
	}
	long := domain.TimetablePeriod{Name: strings.Repeat("p", 101), StartTime: "08:00", EndTime: "09:00"}
	if err := long.Validate(); err == nil || !strings.Contains(err.Error(), "name must be at most 100") {
		t.Errorf("a 101-character name: Validate() = %v, want the length error", err)
	}
}

func TestTimetableSlotValidate_StoresTheDayUpperCase(t *testing.T) {
	t.Parallel()
	s := domain.TimetableSlot{SchoolID: "s1", AcademicYearID: "y1", ClassID: "c1", SubjectID: "sub-1", PeriodID: "p1", DayOfWeek: "wednesday"}
	if err := s.Validate(); err != nil {
		t.Fatal(err)
	}
	if s.DayOfWeek != domain.DayWednesday {
		t.Errorf("day = %q, want WEDNESDAY", s.DayOfWeek)
	}
	s.RoomNumber = strings.Repeat("r", 51)
	if err := s.Validate(); err == nil || !strings.Contains(err.Error(), "room_number must be at most 50") {
		t.Errorf("a 51-character room: Validate() = %v, want the length error", err)
	}
	if got := domain.TimetableDayKey("friday"); got != domain.TimetableDayKey(domain.DayFriday) {
		t.Errorf("TimetableDayKey(friday) = %q, want the FRIDAY key", got)
	}
}

func TestTimetablePeriodOverlaps(t *testing.T) {
	t.Parallel()
	period := func(day domain.DayOfWeek, start string, end string) *domain.TimetablePeriod {
		return &domain.TimetablePeriod{DayOfWeek: day, StartTime: start, EndTime: end}
	}
	tests := []struct {
		name string
		a, b *domain.TimetablePeriod
		want bool
	}{
		{"same day, times cross", period(domain.DayMonday, "08:00", "08:50"), period(domain.DayMonday, "08:30", "09:20"), true},
		{"same day, one inside the other", period(domain.DayMonday, "08:00", "10:00"), period(domain.DayMonday, "08:30", "09:00"), true},
		{"same day, identical times", period(domain.DayMonday, "08:00", "08:50"), period(domain.DayMonday, "08:00", "08:50"), true},
		{"back to back does not overlap", period(domain.DayMonday, "08:00", "08:50"), period(domain.DayMonday, "08:50", "09:40"), false},
		{"same day, apart", period(domain.DayMonday, "08:00", "08:50"), period(domain.DayMonday, "10:00", "10:50"), false},
		{"different days", period(domain.DayMonday, "08:00", "08:50"), period(domain.DayTuesday, "08:00", "08:50"), false},
		{"ALL shares every day", period(domain.DayAll, "08:00", "08:50"), period(domain.DayFriday, "08:40", "09:00"), true},
		{"a day shares ALL", period(domain.DayFriday, "08:40", "09:00"), period(domain.DayAll, "08:00", "08:50"), true},
		{"one-digit hour compares as a clock time", period(domain.DayMonday, "9:00", "9:50"), period(domain.DayMonday, "09:30", "10:00"), true},
		{"unreadable time never overlaps", period(domain.DayMonday, "x", "08:50"), period(domain.DayMonday, "08:00", "08:50"), false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := tt.a.Overlaps(tt.b); got != tt.want {
				t.Errorf("Overlaps() = %v, want %v", got, tt.want)
			}
		})
	}
}
