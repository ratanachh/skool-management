package domain

import (
	"unicode/utf8"

	"github.com/ratanachh/skool-management/pkg/apperr"
)

// Column sizes of the academic tables (migrations/academic). Validate refuses a longer value with a
// 400 before it reaches the database, where it would fail with a generic error. VARCHAR(n) counts
// characters, so the limits count runes, not bytes. TEXT columns get a generous cap of maxTextLen.
const (
	maxNameLen      = 100 // academic_years.name, academic_terms.name, classes.name, subjects.name, timetable_periods.name
	maxCodeLen      = 50  // classes.code, subjects.code, subjects.type
	maxShortNameLen = 50  // sections.name, room_number
	maxTitleLen     = 200 // lesson_plans.title, study_materials.title
	maxUnitTopicLen = 100 // unit_chapter, topic
	maxMimeTypeLen  = 100 // study_materials.mime_type
	maxURLLen       = 2048
	maxTextLen      = 10000 // description, learning objectives, activities, resources
)

// field is one value checked against its limit, named as the client sends it.
type field struct {
	name  string
	value string
	max   int
}

// checkLengths returns a 400 error naming the first field that is longer than its limit.
func checkLengths(fields ...field) error {
	for _, f := range fields {
		if utf8.RuneCountInString(f.value) > f.max {
			return apperr.Newf("%s must be at most %d characters", f.name, f.max)
		}
	}
	return nil
}
