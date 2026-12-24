package admin

import (
	"strconv"
	"strings"

	"github.com/ratanachh/skool-management/client/web/internal/domain"
	"github.com/ratanachh/skool-management/client/web/internal/i18n"
	"github.com/ratanachh/skool-management/client/web/views/components/ui"
)

// TimetableMappingsData is everything the teacher mapping page shows: the school's mappings, narrowed
// by Filter, each with the token of its remove dialog, and the pickers of the new mapping dialog.
// Mappings hold across years; YearName ("" when none is current) is shown as a label only.
type TimetableMappingsData struct {
	Rows      []TimetableMappingRow
	Classes   []domain.GradeClass
	Sections  []domain.Section
	Subjects  []domain.Subject
	Teachers  []domain.StaffMember
	Filter    domain.ClassSubjectMappingFilter
	YearName  string
	LoadError bool
	NewToken  string
	Toast     string
}

// TimetableMappingRow is one mapping with its teacher's shown name and its remove token.
type TimetableMappingRow struct {
	Mapping     domain.ClassSubjectMapping
	TeacherName string
	DeleteToken string
}

// MappingSectionGroup is a class with its sections, one <optgroup> of the section picker.
type MappingSectionGroup struct {
	ClassName string
	Sections  []domain.Section
}

// MappingTeacherName is the name the page shows for a mapping's teacher: "No teacher" when none is
// mapped, and "Unknown teacher" when the teacher is not in the active teachers list (left the school,
// or deleted), never the raw ID.
func MappingTeacherName(lang string, teacherID *string, names map[string]string) string {
	if teacherID == nil || strings.TrimSpace(*teacherID) == "" {
		return i18n.T(lang, "admin.timetable.mappings.noTeacher")
	}
	if name := strings.TrimSpace(names[*teacherID]); name != "" {
		return name
	}
	return i18n.T(lang, "admin.timetable.mappings.unknownTeacher")
}

// mappingSectionName is a mapping's section, or "Whole class" for a mapping of the whole class.
func mappingSectionName(lang string, mapping domain.ClassSubjectMapping) string {
	if mapping.SectionID == nil || *mapping.SectionID == "" {
		return i18n.T(lang, "admin.timetable.mappings.wholeClass")
	}
	return mapping.SectionName
}

// mappingSubjectName is the mapping's subject in lang (Khmer name on a Khmer page when it has one).
func mappingSubjectName(lang string, mapping domain.ClassSubjectMapping) string {
	return ui.SubjectNameIn(lang, mapping.SubjectName, mapping.SubjectNameKm)
}

// mappingLabel names a mapping in an accessible label and the remove confirm: subject, class (and
// section), teacher.
func mappingLabel(lang string, row TimetableMappingRow) string {
	class := row.Mapping.ClassName
	if row.Mapping.SectionID != nil && *row.Mapping.SectionID != "" {
		class += " " + row.Mapping.SectionName
	}
	return mappingSubjectName(lang, row.Mapping) + ", " + class + ", " + row.TeacherName
}

// mappingModalID is the dialog ID of a row's remove dialog.
func mappingModalID(index int) string {
	return "remove-mapping-" + strconv.Itoa(index)
}

// mappingText puts the mapping's label into the message of key.
func mappingText(lang string, key string, label string) string {
	return strings.ReplaceAll(i18n.T(lang, key), "{mapping}", label)
}

// mappingYearNote says that mappings hold across years, with the current year when there is one.
func mappingYearNote(lang string, yearName string) string {
	if yearName == "" {
		return i18n.T(lang, "admin.timetable.mappings.yearNoteNone")
	}
	return strings.ReplaceAll(i18n.T(lang, "admin.timetable.mappings.yearNote"), "{year}", yearName)
}

// mappingSectionGroups groups the sections by class, in the classes' order, for the section picker.
// A class without sections has no group.
func mappingSectionGroups(classes []domain.GradeClass, sections []domain.Section) []MappingSectionGroup {
	var groups []MappingSectionGroup
	for _, class := range classes {
		group := MappingSectionGroup{ClassName: class.Name}
		for _, section := range sections {
			if section.ClassID == class.ID {
				group.Sections = append(group.Sections, section)
			}
		}
		if len(group.Sections) > 0 {
			groups = append(groups, group)
		}
	}
	return groups
}

// mappingClassSections are the sections of classID, for the filter's section picker.
func mappingClassSections(classID string, sections []domain.Section) []domain.Section {
	var list []domain.Section
	for _, section := range sections {
		if section.ClassID == classID {
			list = append(list, section)
		}
	}
	return list
}

// mappingsEmptyKey is the empty list's message: a filtered list says it is the class that has none.
func mappingsEmptyKey(filter domain.ClassSubjectMappingFilter) string {
	if filter.ClassID != "" {
		return "admin.timetable.mappings.emptyFiltered"
	}
	return "admin.timetable.mappings.empty"
}
