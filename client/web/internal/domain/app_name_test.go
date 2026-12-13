package domain_test

import (
	"testing"
	"unicode/utf8"

	"github.com/ratanachh/skool-management/client/web/internal/domain"
)

func TestFormatAppName(t *testing.T) {
	tests := []struct {
		name      string
		input     string
		wantName  string
		wantShort string
	}{
		{
			name:      "short English name",
			input:     "Oakridge",
			wantName:  "Oakridge",
			wantShort: "Oakridge",
		},
		{
			name:      "multi-word English name",
			input:     "Westline International School",
			wantName:  "Westline International School",
			wantShort: "Westline",
		},
		{
			name:      "single English word over 12 chars",
			input:     "Internationalization",
			wantName:  "Internationalization",
			wantShort: "Internationa",
		},
		{
			name:      "leading and trailing spaces collapsed",
			input:     "   Greenwood   High   School   ",
			wantName:  "Greenwood High School",
			wantShort: "Greenwood",
		},
		{
			name:      "short Khmer name",
			input:     "សាលារៀនភ្នំពេញ",
			wantName:  "សាលារៀនភ្នំពេញ",
			wantShort: "សាលារៀនភ្នំពេញ",
		},
		{
			name:      "long Khmer name with coeng at 12th unit",
			input:     "សាលារៀនអន្តរជាតិក្រុងភ្នំពេញ",
			wantName:  "សាលារៀនអន្តរជាតិក្រុងភ្នំពេញ",
			wantShort: "សាលារៀនអន្តរជាតិក្រុងភ្នំ",
		},
		{
			name:      "empty and whitespace only",
			input:     "   \t\n  ",
			wantName:  "",
			wantShort: "",
		},
		{
			name:      "over 45 chars cut cleanly",
			input:     "Very Long International Academy Of Science Technology And Engineering",
			wantName:  "Very Long International Academy Of Science Te",
			wantShort: "Very Long",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			gotName, gotShort := domain.FormatAppName(tc.input)
			if !utf8.ValidString(gotName) || !utf8.ValidString(gotShort) {
				t.Fatalf("invalid UTF-8 output: name=%q short=%q", gotName, gotShort)
			}
			if gotName != tc.wantName {
				t.Errorf("name = %q, want %q", gotName, tc.wantName)
			}
			if gotShort != tc.wantShort {
				t.Errorf("short_name = %q, want %q", gotShort, tc.wantShort)
			}
		})
	}
}
