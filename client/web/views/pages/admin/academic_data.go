package admin

import (
	"strconv"
	"strings"
	"time"

	"github.com/ratanachh/skool-management/client/web/internal/domain"
	"github.com/ratanachh/skool-management/client/web/internal/i18n"
)

// AcademicData is everything the academic setup page shows. Only the open tab's data is loaded.
type AcademicData struct {
	SubjectsTab bool
	Years       []AcademicYearRow
	Subjects    []domain.Subject
	LoadError   bool
	NewToken    string
	Toast       string
}

// AcademicYearRow is one year card. CurrentToken is empty for the current year.
type AcademicYearRow struct {
	Year         domain.AcademicYear
	Terms        []domain.AcademicTerm
	TermToken    string
	CurrentToken string
}

// AcademicPeriod shows the start and end date of a year or term.
func AcademicPeriod(lang string, start time.Time, end time.Time) string {
	return ExamDateRange(lang, academicDay(start), academicDay(end))
}

func academicDay(day time.Time) string {
	if day.IsZero() {
		return ""
	}
	return day.Format(time.DateOnly)
}

// academicModalID names a card's dialog by its position, so no backend value ends up in an attribute
// that Alpine reads.
func academicModalID(kind string, index int) string {
	return kind + "-" + strconv.Itoa(index)
}

func academicYearText(lang string, key string, yearName string) string {
	return strings.ReplaceAll(i18n.T(lang, key), "{year}", yearName)
}
