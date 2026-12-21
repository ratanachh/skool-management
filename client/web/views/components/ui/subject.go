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

// SubjectNameIn picks the name a page shows for a subject in lang: the Khmer name when lang is km
// and one is entered, else the other name (ADR-001), else the missing-subject placeholder. Every
// page that shows a subject uses it. The result is plain text; templates render it escaped.
func SubjectNameIn(lang string, name string, nameKm string) string {
	if lang == "km" {
		if km := strings.TrimSpace(nameKm); km != "" {
			return km
		}
	}
	return SubjectName(lang, name)
}
