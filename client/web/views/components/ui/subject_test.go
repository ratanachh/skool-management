package ui_test

import (
	"testing"

	"github.com/ratanachh/skool-management/client/web/internal/i18n"
	"github.com/ratanachh/skool-management/client/web/views/components/ui"
)

func TestSubjectNameInPicksTheKhmerNameOnlyInKhmer(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		lang   string
		en     string
		km     string
		expect string
	}{
		{"km with a Khmer name", "km", "Mathematics", "គណិតវិទ្យា", "គណិតវិទ្យា"},
		{"km trims the Khmer name", "km", "Mathematics", "  គណិតវិទ្យា ", "គណិតវិទ្យា"},
		{"km without a Khmer name shows the other name", "km", "Mathematics", "", "Mathematics"},
		{"km with a blank Khmer name shows the other name", "km", "Mathematics", "   ", "Mathematics"},
		{"en ignores the Khmer name", "en", "Mathematics", "គណិតវិទ្យា", "Mathematics"},
		{"en with only a Khmer name shows the placeholder", "en", "", "គណិតវិទ្យា", i18n.T("en", "common.subjectUnknown")},
		{"km with no names shows the placeholder", "km", " ", "", i18n.T("km", "common.subjectUnknown")},
		{"script-like text is returned as is, for the template to escape", "km", "X", "<script>x</script>", "<script>x</script>"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := ui.SubjectNameIn(tt.lang, tt.en, tt.km); got != tt.expect {
				t.Errorf("SubjectNameIn(%q, %q, %q) = %q, want %q", tt.lang, tt.en, tt.km, got, tt.expect)
			}
		})
	}
}
