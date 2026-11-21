package i18n_test

import (
	"testing"

	"github.com/ratanachh/skool-management/client/web/internal/i18n"
)

func TestLocalizeNoticeMessage(t *testing.T) {
	tests := []struct {
		name     string
		lang     string
		input    string
		wantText string
	}{
		{
			name:     "empty message falls back to English default notice",
			lang:     "en",
			input:    "",
			wantText: "Skool Management is undergoing scheduled maintenance. Services will resume shortly.",
		},
		{
			name:     "empty message falls back to Khmer default notice",
			lang:     "km",
			input:    "",
			wantText: "ប្រព័ន្ធ Skool Management កំពុងស្ថិតក្រោមការថែទាំតាមកាលវិភាគ។ សេវាកម្មនឹងដំណើរការឡើងវិញក្នុងពេលឆាប់ៗ។",
		},
		{
			name:     "exact platform default string localizes to Khmer",
			lang:     "km",
			input:    "Skool Management is undergoing scheduled maintenance. Services will resume shortly.",
			wantText: "ប្រព័ន្ធ Skool Management កំពុងស្ថិតក្រោមការថែទាំតាមកាលវិភាគ។ សេវាកម្មនឹងដំណើរការឡើងវិញក្នុងពេលឆាប់ៗ។",
		},
		{
			name:     "exact platform default string keeps English when lang is en",
			lang:     "en",
			input:    "Skool Management is undergoing scheduled maintenance. Services will resume shortly.",
			wantText: "Skool Management is undergoing scheduled maintenance. Services will resume shortly.",
		},
		{
			name:     "legacy string with SaaS localizes to Khmer",
			lang:     "km",
			input:    "Skool Management SaaS is undergoing scheduled maintenance. Services will resume shortly.",
			wantText: "ប្រព័ន្ធ Skool Management កំពុងស្ថិតក្រោមការថែទាំតាមកាលវិភាគ។ សេវាកម្មនឹងដំណើរការឡើងវិញក្នុងពេលឆាប់ៗ។",
		},
		{
			name:     "legacy short default string localizes to Khmer",
			lang:     "km",
			input:    "The service will be back shortly.",
			wantText: "ប្រព័ន្ធ Skool Management កំពុងស្ថិតក្រោមការថែទាំតាមកាលវិភាគ។ សេវាកម្មនឹងដំណើរការឡើងវិញក្នុងពេលឆាប់ៗ។",
		},
		{
			name:     "custom administrator notice message is preserved as-is",
			lang:     "km",
			input:    "Emergency database migration in progress until 04:00 UTC",
			wantText: "Emergency database migration in progress until 04:00 UTC",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := i18n.LocalizeNoticeMessage(tt.lang, tt.input)
			if got != tt.wantText {
				t.Errorf("LocalizeNoticeMessage(%q, %q) = %q, want %q", tt.lang, tt.input, got, tt.wantText)
			}
		})
	}
}

