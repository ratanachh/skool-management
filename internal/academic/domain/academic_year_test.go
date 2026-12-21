package domain_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/ratanachh/skool-management/internal/academic/domain"
)

func day(s string) time.Time {
	t, err := time.Parse("2006-01-02", s)
	if err != nil {
		panic(err)
	}
	return t
}

func dayPtr(s string) *time.Time {
	t := day(s)
	return &t
}

func TestAcademicYearValidate(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		year    domain.AcademicYear
		wantErr error
		wantMsg string
	}{
		{name: "a full year is valid", year: domain.AcademicYear{Name: "2026-2027", StartDate: day("2026-09-01"), EndDate: day("2027-08-31")}},
		{name: "a one-day year is valid", year: domain.AcademicYear{Name: "Y", StartDate: day("2026-09-01"), EndDate: day("2026-09-02")}},
		{name: "an empty name is refused", year: domain.AcademicYear{StartDate: day("2026-09-01"), EndDate: day("2027-08-31")}, wantMsg: "academic year name is required"},
		{name: "a blank name is refused", year: domain.AcademicYear{Name: " \t ", StartDate: day("2026-09-01"), EndDate: day("2027-08-31")}, wantMsg: "academic year name is required"},
		{name: "an end equal to the start is refused", year: domain.AcademicYear{Name: "Y", StartDate: day("2026-09-01"), EndDate: day("2026-09-01")}, wantErr: domain.ErrInvalidDateRange},
		{name: "an end before the start is refused", year: domain.AcademicYear{Name: "Y", StartDate: day("2027-09-01"), EndDate: day("2026-09-01")}, wantErr: domain.ErrInvalidDateRange},
		{name: "missing dates are refused", year: domain.AcademicYear{Name: "Y"}, wantErr: domain.ErrInvalidDateRange},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			assertValidation(t, tt.year.Validate(), tt.wantErr, tt.wantMsg)
		})
	}
}

func TestAcademicTermValidate(t *testing.T) {
	t.Parallel()
	valid := func() domain.AcademicTerm {
		return domain.AcademicTerm{Name: "Term 1", AcademicYearID: "y1", StartDate: day("2026-09-01"), EndDate: day("2026-12-20")}
	}
	tests := []struct {
		name    string
		edit    func(term *domain.AcademicTerm)
		wantErr error
		wantMsg string
	}{
		{name: "a term with no exam window is valid", edit: func(*domain.AcademicTerm) {}},
		{name: "an exam window inside the term is valid", edit: func(term *domain.AcademicTerm) {
			term.ExamStartDate, term.ExamEndDate = dayPtr("2026-12-01"), dayPtr("2026-12-10")
		}},
		{name: "an exam start alone is valid", edit: func(term *domain.AcademicTerm) { term.ExamStartDate = dayPtr("2026-12-01") }},
		{name: "an empty name is refused", edit: func(term *domain.AcademicTerm) { term.Name = "  " }, wantMsg: "term name is required"},
		{name: "a missing year is refused", edit: func(term *domain.AcademicTerm) { term.AcademicYearID = " " }, wantMsg: "academic year ID is required"},
		{name: "an end equal to the start is refused", edit: func(term *domain.AcademicTerm) { term.EndDate = term.StartDate }, wantErr: domain.ErrInvalidDateRange},
		{name: "an end before the start is refused", edit: func(term *domain.AcademicTerm) { term.EndDate = day("2026-08-01") }, wantErr: domain.ErrInvalidDateRange},
		{name: "an exam end equal to the exam start is refused", edit: func(term *domain.AcademicTerm) {
			term.ExamStartDate, term.ExamEndDate = dayPtr("2026-12-01"), dayPtr("2026-12-01")
		}, wantErr: domain.ErrInvalidExamDateRange},
		{name: "an exam end before the exam start is refused", edit: func(term *domain.AcademicTerm) {
			term.ExamStartDate, term.ExamEndDate = dayPtr("2026-12-10"), dayPtr("2026-12-01")
		}, wantErr: domain.ErrInvalidExamDateRange},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			term := valid()
			tt.edit(&term)
			assertValidation(t, term.Validate(), tt.wantErr, tt.wantMsg)
		})
	}

	t.Run("an exam window outside the term is refused", func(t *testing.T) {
		term := valid()
		term.ExamStartDate, term.ExamEndDate = dayPtr("2027-03-01"), dayPtr("2027-03-10")
		if err := term.Validate(); err == nil {
			t.Error("Validate() = nil, want an error for exams after the term ends")
		}
	})
}

// assertValidation checks err against wantErr (errors.Is) or wantMsg (its text); with neither it
// wants nil.
func assertValidation(t *testing.T, err error, wantErr error, wantMsg string) {
	t.Helper()
	switch {
	case wantErr != nil:
		if !errors.Is(err, wantErr) {
			t.Errorf("Validate() = %v, want %v", err, wantErr)
		}
	case wantMsg != "":
		if err == nil || !strings.Contains(err.Error(), wantMsg) {
			t.Errorf("Validate() = %v, want %q", err, wantMsg)
		}
	default:
		if err != nil {
			t.Errorf("Validate() = %v, want nil", err)
		}
	}
}

func TestAcademicYearAndTermValidate_NameLengthMatchesTheColumn(t *testing.T) {
	t.Parallel()
	for _, n := range []struct {
		length  int
		wantErr bool
	}{{100, false}, {101, true}} {
		name := strings.Repeat("ក", n.length) // a column limit counts characters, not bytes
		year := domain.AcademicYear{Name: name, StartDate: day("2026-09-01"), EndDate: day("2027-08-31")}
		term := domain.AcademicTerm{Name: name, AcademicYearID: "y1", StartDate: day("2026-09-01"), EndDate: day("2026-12-20")}
		for what, err := range map[string]error{"year": year.Validate(), "term": term.Validate()} {
			if (err != nil) != n.wantErr || (err != nil && !strings.Contains(err.Error(), "name must be at most 100 characters")) {
				t.Errorf("%s name of %d characters: Validate() = %v, want error %v", what, n.length, err, n.wantErr)
			}
		}
	}
}

func TestAcademicTermValidate_ExamWindowInsideTheTerm(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name       string
		start, end *time.Time
		wantErr    error
	}{
		{"exams on the term's first and last days are valid", dayPtr("2026-09-01"), dayPtr("2026-12-20"), nil},
		{"an exam start before the term is refused", dayPtr("2026-08-31"), dayPtr("2026-12-10"), domain.ErrExamOutsideTerm},
		{"an exam end after the term is refused", dayPtr("2026-12-01"), dayPtr("2026-12-21"), domain.ErrExamOutsideTerm},
		{"an exam start alone after the term is refused", dayPtr("2027-01-05"), nil, domain.ErrExamOutsideTerm},
		{"an exam end alone before the term is refused", nil, dayPtr("2026-08-01"), domain.ErrExamOutsideTerm},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			term := domain.AcademicTerm{Name: "T", AcademicYearID: "y1", StartDate: day("2026-09-01"), EndDate: day("2026-12-20"),
				ExamStartDate: tt.start, ExamEndDate: tt.end}
			assertValidation(t, term.Validate(), tt.wantErr, "")
		})
	}
}

// An edit may not move the term's own exam window out: an exam date that lay within the stored term
// must lie within the edited one, both ends inclusive. A date already outside, or no exam date, does
// not block.
func TestAcademicTermKeepsExamWindow(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name               string
		examStart, examEnd *time.Time
		newStart, newEnd   string
		wantErr            error
	}{
		{"no exam window", nil, nil, "2026-10-01", "2026-11-30", nil},
		{"window still inside", dayPtr("2026-12-01"), dayPtr("2026-12-10"), "2026-09-15", "2026-12-15", nil},
		{"window on the new first and last days", dayPtr("2026-10-01"), dayPtr("2026-12-10"), "2026-10-01", "2026-12-10", nil},
		{"end moved before the exam end", dayPtr("2026-12-01"), dayPtr("2026-12-10"), "2026-09-01", "2026-12-09", domain.ErrExamOutsideTerm},
		{"start moved after the exam start", dayPtr("2026-09-05"), dayPtr("2026-09-20"), "2026-09-06", "2026-12-20", domain.ErrExamOutsideTerm},
		{"a lone exam start moved out", dayPtr("2026-12-15"), nil, "2026-09-01", "2026-12-01", domain.ErrExamOutsideTerm},
		{"a window already outside does not block", dayPtr("2027-01-05"), dayPtr("2027-01-10"), "2026-09-01", "2026-11-30", nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			old := domain.AcademicTerm{StartDate: day("2026-09-01"), EndDate: day("2026-12-20"), ExamStartDate: tt.examStart, ExamEndDate: tt.examEnd}
			edited := old
			edited.StartDate, edited.EndDate = day(tt.newStart), day(tt.newEnd)
			if err := edited.KeepsExamWindow(&old); !errors.Is(err, tt.wantErr) {
				t.Errorf("KeepsExamWindow = %v, want %v", err, tt.wantErr)
			}
		})
	}
}

func TestAcademicTermFitsInAndOverlaps(t *testing.T) {
	t.Parallel()
	year := &domain.AcademicYear{StartDate: day("2026-09-01"), EndDate: day("2027-08-31")}
	term := func(start string, end string) *domain.AcademicTerm {
		return &domain.AcademicTerm{StartDate: day(start), EndDate: day(end)}
	}
	fits := map[*domain.AcademicTerm]bool{
		term("2026-09-01", "2027-08-31"): true,
		term("2026-08-31", "2026-12-20"): false,
		term("2027-01-01", "2027-09-01"): false,
	}
	for tm, want := range fits {
		if got := tm.FitsIn(year); got != want {
			t.Errorf("%s..%s FitsIn = %v, want %v", tm.StartDate.Format(time.DateOnly), tm.EndDate.Format(time.DateOnly), got, want)
		}
	}
	first := term("2026-09-01", "2026-12-20")
	overlaps := map[*domain.AcademicTerm]bool{
		term("2026-12-20", "2027-03-01"): true, // shares the last day
		term("2026-10-01", "2026-10-31"): true, // inside
		term("2026-08-01", "2026-09-01"): true, // shares the first day
		term("2026-12-21", "2027-03-01"): false,
		term("2026-08-01", "2026-08-31"): false,
	}
	for tm, want := range overlaps {
		if got := tm.Overlaps(first); got != want || first.Overlaps(tm) != want {
			t.Errorf("%s..%s Overlaps = %v, want %v both ways", tm.StartDate.Format(time.DateOnly), tm.EndDate.Format(time.DateOnly), got, want)
		}
	}
}

func TestAcademicYearOverlapsAndSameName(t *testing.T) {
	t.Parallel()
	year := &domain.AcademicYear{Name: "2026-2027", StartDate: day("2026-09-01"), EndDate: day("2027-08-31")}
	tests := []struct {
		name          string
		other         *domain.AcademicYear
		overlap, same bool
	}{
		{"shares the last day", &domain.AcademicYear{Name: "Next", StartDate: day("2027-08-31"), EndDate: day("2028-08-31")}, true, false},
		{"shares the first day", &domain.AcademicYear{Name: "Prev", StartDate: day("2025-09-01"), EndDate: day("2026-09-01")}, true, false},
		{"inside", &domain.AcademicYear{Name: "x", StartDate: day("2026-10-01"), EndDate: day("2026-10-31")}, true, false},
		{"next day after", &domain.AcademicYear{Name: "2027-2028", StartDate: day("2027-09-01"), EndDate: day("2028-08-31")}, false, false},
		{"ends the day before", &domain.AcademicYear{Name: "2025-2026", StartDate: day("2025-09-01"), EndDate: day("2026-08-31")}, false, false},
		{"same name, other case and spacing", &domain.AcademicYear{Name: "  2026-2027 ", StartDate: day("2030-01-01"), EndDate: day("2030-12-31")}, false, true},
		{"other name", &domain.AcademicYear{Name: "2030", StartDate: day("2030-01-01"), EndDate: day("2030-12-31")}, false, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := year.Overlaps(tt.other); got != tt.overlap || tt.other.Overlaps(year) != tt.overlap {
				t.Errorf("Overlaps = %v, want %v both ways", got, tt.overlap)
			}
			if got := year.SameName(tt.other); got != tt.same {
				t.Errorf("SameName = %v, want %v", got, tt.same)
			}
		})
	}
	upper := &domain.AcademicYear{Name: "2026-2027"}
	if !(&domain.AcademicYear{Name: "Year A"}).SameName(&domain.AcademicYear{Name: "year a"}) || !upper.SameName(year) {
		t.Error("names differing only in case are the same name")
	}
}

// An edit judges a term's name and dates only: exam dates stored outside the new dates do not refuse it.
func TestAcademicTerm_ValidateEditJudgesNameAndDatesOnly(t *testing.T) {
	t.Parallel()
	exam := day("2026-01-10")
	tests := []struct {
		name string
		term domain.AcademicTerm
		want error
	}{
		{"valid, exam dates outside ignored", domain.AcademicTerm{Name: "T", StartDate: day("2026-02-01"), EndDate: day("2026-06-30"), ExamStartDate: &exam}, nil},
		{"end before start", domain.AcademicTerm{Name: "T", StartDate: day("2026-06-30"), EndDate: day("2026-02-01")}, domain.ErrInvalidDateRange},
		{"same day", domain.AcademicTerm{Name: "T", StartDate: day("2026-02-01"), EndDate: day("2026-02-01")}, domain.ErrInvalidDateRange},
	}
	for _, tt := range tests {
		if err := tt.term.ValidateEdit(); !errors.Is(err, tt.want) {
			t.Errorf("%s: %v, want %v", tt.name, err, tt.want)
		}
	}
	blank := domain.AcademicTerm{Name: "  ", StartDate: day("2026-02-01"), EndDate: day("2026-06-30")}
	if err := blank.ValidateEdit(); err == nil || err.Error() != "term name is required" {
		t.Errorf("blank name: %v, want the name-required refusal", err)
	}
	long := domain.AcademicTerm{Name: strings.Repeat("x", 300), StartDate: day("2026-02-01"), EndDate: day("2026-06-30")}
	if err := long.ValidateEdit(); err == nil {
		t.Error("an over-long name was accepted")
	}
}

// CalendarDate keeps the date as written in its own offset and drops the time, so an edited date
// compares equal to the stored DATE read back at midnight UTC.
func TestCalendarDate_KeepsTheWrittenDate(t *testing.T) {
	t.Parallel()
	phnomPenh := time.FixedZone("ICT", 7*60*60)
	for _, in := range []time.Time{
		time.Date(2026, 9, 1, 0, 0, 0, 0, phnomPenh),
		time.Date(2026, 9, 1, 23, 59, 0, 0, time.UTC),
		time.Date(2026, 9, 1, 6, 30, 0, 0, time.FixedZone("west", -10*60*60)),
	} {
		if got := domain.CalendarDate(in); !got.Equal(day("2026-09-01")) {
			t.Errorf("CalendarDate(%s) = %s, want 2026-09-01", in, got)
		}
	}
}

func TestSameDates_ComparesBothEnds(t *testing.T) {
	t.Parallel()
	a := &domain.AcademicYear{StartDate: day("2026-09-01"), EndDate: day("2027-06-30")}
	if !a.SameDates(&domain.AcademicYear{StartDate: day("2026-09-01"), EndDate: day("2027-06-30")}) {
		t.Error("equal years differ")
	}
	if a.SameDates(&domain.AcademicYear{StartDate: day("2026-09-01"), EndDate: day("2027-06-29")}) {
		t.Error("a moved end is the same")
	}
	term := &domain.AcademicTerm{StartDate: day("2026-09-01"), EndDate: day("2026-12-31")}
	if term.SameDates(&domain.AcademicTerm{StartDate: day("2026-09-02"), EndDate: day("2026-12-31")}) {
		t.Error("a moved start is the same")
	}
}
