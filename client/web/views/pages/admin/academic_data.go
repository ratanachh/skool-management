package admin

import (
	"strconv"
	"strings"
	"time"

	"github.com/ratanachh/skool-management/client/web/internal/domain"
	"github.com/ratanachh/skool-management/client/web/internal/i18n"
)

// AcademicData is everything the academic setup page shows. Only the open tab's data is loaded.
// Subjects are the active subjects; ArchivedSubjects are listed below them with Restore.
type AcademicData struct {
	SubjectsTab      bool
	Years            []AcademicYearRow
	Subjects         []AcademicSubjectRow
	ArchivedSubjects []AcademicSubjectRow
	LoadError        bool
	NewToken         string
	Toast            string
}

// AcademicYearRow is one year card, its terms by start date. CurrentToken is empty for the current
// year; TermEditTokens has one token per term, in the order of Terms.
type AcademicYearRow struct {
	Year           domain.AcademicYear
	Terms          []domain.AcademicTerm
	TermToken      string
	CurrentToken   string
	EditToken      string
	TermEditTokens []string
}

// AcademicSubjectRow is one subject with the tokens of its dialogs: edit and archive for an active
// subject, restore for an archived one.
type AcademicSubjectRow struct {
	Subject      domain.Subject
	EditToken    string
	ArchiveToken string
	RestoreToken string
}

// termEditToken is the edit token of the row's term at index, or "" if there is none.
func (r AcademicYearRow) termEditToken(index int) string {
	if index < len(r.TermEditTokens) {
		return r.TermEditTokens[index]
	}
	return ""
}

// AcademicPeriod shows the start and end date of a year or term.
func AcademicPeriod(lang string, start time.Time, end time.Time) string {
	return ExamDateRange(lang, academicDay(start), academicDay(end))
}

// academicDay is a date as a date input's value (YYYY-MM-DD), or "" for none.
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

// academicTermModalID names the edit dialog of term j of year card i.
func academicTermModalID(yearIndex int, termIndex int) string {
	return academicModalID("edit-term", yearIndex) + "-" + strconv.Itoa(termIndex)
}

// academicSubjectText fills a subject's name into a message.
func academicSubjectText(lang string, key string, name string) string {
	return strings.ReplaceAll(i18n.T(lang, key), "{name}", name)
}

func academicYearText(lang string, key string, yearName string) string {
	return strings.ReplaceAll(i18n.T(lang, key), "{year}", yearName)
}

// academicPeriod is the saved name and dates a year or term dialog starts with; all empty for a new one.
type academicPeriod struct {
	Name, Start, End string
}

func periodOfYear(year domain.AcademicYear) academicPeriod {
	return academicPeriod{Name: year.Name, Start: academicDay(year.StartDate), End: academicDay(year.EndDate)}
}

func periodOfTerm(term domain.AcademicTerm) academicPeriod {
	return academicPeriod{Name: term.Name, Start: academicDay(term.StartDate), End: academicDay(term.EndDate)}
}
