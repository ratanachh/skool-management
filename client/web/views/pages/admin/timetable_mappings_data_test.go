package admin_test

import (
	"testing"

	"github.com/ratanachh/skool-management/client/web/views/pages/admin"
)

// A mapping's teacher shows by name; a teacher missing from the active teachers list shows the neutral
// "unknown teacher" label and a mapping without a teacher says so, never the raw staff ID.
func TestMappingTeacherNameNeverShowsTheRawID(t *testing.T) {
	t.Parallel()
	names := map[string]string{"stf-1": "Sarah Jenkins"}
	id := func(v string) *string { return &v }
	tests := []struct {
		name      string
		lang      string
		teacherID *string
		want      string
	}{
		{"known teacher", "en", id("stf-1"), "Sarah Jenkins"},
		{"teacher who left", "en", id("stf-gone"), "Unknown teacher"},
		{"teacher who left, Khmer", "km", id("stf-gone"), "គ្រូមិនស្គាល់"},
		{"no teacher", "en", nil, "No teacher"},
		{"empty teacher", "km", id(" "), "គ្មានគ្រូ"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := admin.MappingTeacherName(tt.lang, tt.teacherID, names); got != tt.want {
				t.Errorf("MappingTeacherName = %q, want %q", got, tt.want)
			}
		})
	}
}
