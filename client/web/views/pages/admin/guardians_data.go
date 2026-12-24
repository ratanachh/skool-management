package admin

import (
	"strconv"
	"strings"

	"github.com/ratanachh/skool-management/client/web/internal/domain"
	"github.com/ratanachh/skool-management/client/web/internal/i18n"
)

// GuardiansData is a student's guardians page (INC5-10): the student's guardians, the pupils who
// share a guardian with them, and the school's other guardians, which can be linked. A list whose
// read failed is marked unavailable rather than shown empty.
type GuardiansData struct {
	Student              domain.Student
	Guardians            []domain.Guardian
	GuardiansUnavailable bool
	Siblings             []domain.Student
	SiblingsUnavailable  bool
	Linkable             []domain.Guardian
	LinkableUnavailable  bool
	// Notice names the change just saved (added, linked, saved, primary, unlinked), or is empty.
	Notice string
}

// GuardiansPath is the guardians page of a student.
func GuardiansPath(studentID string) string {
	return "/admin/students/" + studentID + "/guardians"
}

// guardianRelations are the relationships offered; a saved free-text one stays selectable.
var guardianRelations = []string{"MOTHER", "FATHER", "LEGAL_GUARDIAN", "GRANDPARENT", "OTHER"}

func guardianRelationOptions(lang string) []selectOption {
	options := make([]selectOption, 0, len(guardianRelations))
	for _, value := range guardianRelations {
		options = append(options, selectOption{Value: value, Label: guardianRelationLabel(lang, value)})
	}
	return options
}

// guardianRelationLabel names a relationship in lang; one the list does not know is shown as saved.
func guardianRelationLabel(lang string, value string) string {
	key := "admin.guardians.relation." + value
	if label := i18n.T(lang, key); label != key {
		return label
	}
	return orDash(value)
}

// guardianModalID names a dialog of the guardian at index; IDs stay out of the dialog names.
func guardianModalID(kind string, index int) string {
	return "guardian-" + kind + "-" + strconv.Itoa(index)
}

// guardianText fills a page text's {name} and {student} placeholders.
func guardianText(lang string, key string, name string, student string) string {
	return strings.NewReplacer("{name}", name, "{student}", student).Replace(i18n.T(lang, key))
}

// unlinkQuestion asks before unlinking; for a guardian with a parent login it says the parent loses
// access to the student at once.
func unlinkQuestion(lang string, guardian domain.Guardian, student string) []string {
	lines := []string{guardianText(lang, "admin.guardians.unlinkConfirm", guardian.FullName(), student)}
	if guardian.HasLogin() {
		lines = append(lines, guardianText(lang, "admin.guardians.unlinkLoginWarning", guardian.FullName(), student))
	}
	return lines
}

// guardianOptionLabel tells guardians of the same name apart by their contact.
func guardianOptionLabel(guardian domain.Guardian) string {
	contact := guardian.Email
	if contact == "" {
		contact = guardian.Phone
	}
	if contact == "" {
		return guardian.FullName()
	}
	return guardian.FullName() + " (" + contact + ")"
}
