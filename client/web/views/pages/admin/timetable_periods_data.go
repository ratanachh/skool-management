package admin

import (
	"strconv"
	"strings"

	"github.com/ratanachh/skool-management/client/web/internal/domain"
	"github.com/ratanachh/skool-management/client/web/internal/i18n"
)

// TimetablePeriodsData is everything the bell schedule page shows: the school's periods in the
// backend's order (number, then start time), each with the tokens of its edit and delete dialogs.
type TimetablePeriodsData struct {
	Rows      []TimetablePeriodRow
	LoadError bool
	NewToken  string
	Toast     string
}

// TimetablePeriodRow is one period with the one-time tokens of its dialogs.
type TimetablePeriodRow struct {
	Period      domain.TimetablePeriod
	EditToken   string
	DeleteToken string
}

// PeriodTypeLabel is the localized name of a period type; an unknown type shows as stored.
func PeriodTypeLabel(lang string, periodType string) string {
	return periodLabel(lang, "admin.timetable.periods.type.", periodType)
}

// PeriodDayLabel is the localized name of a period's day ("Every day" for ALL); an unknown day shows
// as stored.
func PeriodDayLabel(lang string, day string) string {
	return periodLabel(lang, "admin.timetable.periods.day.", day)
}

func periodLabel(lang string, prefix string, value string) string {
	key := prefix + strings.ToUpper(value)
	if label := i18n.T(lang, key); label != key {
		return label
	}
	return value
}

// PeriodTimeRange shows a period's start and end time.
func PeriodTimeRange(period domain.TimetablePeriod) string {
	return period.StartTime + " – " + period.EndTime
}

// periodModalID is the dialog ID of a row's edit or delete dialog.
func periodModalID(kind string, index int) string {
	return kind + "-period-" + strconv.Itoa(index)
}

// periodText puts the period's name into the message of key.
func periodText(lang string, key string, name string) string {
	return strings.ReplaceAll(i18n.T(lang, key), "{name}", name)
}

// newPeriodDefaults are the values of the new period dialog: a lesson on every day.
var newPeriodDefaults = domain.TimetablePeriod{Type: domain.PeriodTypeLesson, DayOfWeek: domain.DayAll}

// periodNumberValue is the number field's value: empty for a new period.
func periodNumberValue(period domain.TimetablePeriod) string {
	if period.PeriodNumber <= 0 {
		return ""
	}
	return strconv.Itoa(period.PeriodNumber)
}
