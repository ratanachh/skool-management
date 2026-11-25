package ui

import (
	"strings"

	"github.com/ratanachh/skool-management/client/web/internal/i18n"
)

// SubjectName returns name when present, or the localized missing-subject
// placeholder when name is empty or whitespace-only.
func SubjectName(lang string, name string) string {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" {
		return i18n.T(lang, "common.subjectUnknown")
	}
	return trimmed
}
