package domain_test

import (
	"testing"

	"github.com/ratanachh/skool-management/internal/asset/domain"
)

func TestIsActiveUpload(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name        string
		contentType string
		filename    string
		want        bool
	}{
		{name: "png image", contentType: "image/png", filename: "logo.png", want: false},
		{name: "pdf document", contentType: "application/pdf", filename: "report.pdf", want: false},
		{name: "html by type", contentType: "text/html; charset=utf-8", filename: "notes.txt", want: true},
		{name: "html by name", contentType: "text/plain", filename: "page.HTML", want: true},
		{name: "name with trailing dots", contentType: "text/plain", filename: "page.html..", want: true},
		{name: "javascript type variant", contentType: "text/javascript1.5", filename: "a.txt", want: true},
		{name: "xml suffix type", contentType: "application/atom+xml", filename: "feed.txt", want: true},
		{name: "svg type", contentType: "image/svg+xml", filename: "logo.svg", want: false},
		{name: "svg with xml prolog sniffed as text/xml", contentType: "text/xml; charset=utf-8", filename: "logo.svg", want: false},
		{name: "text/xml under another name", contentType: "text/xml", filename: "data.txt", want: true},
		{name: "second listed type is active", contentType: "image/png, text/html", filename: "a.png", want: true},
		{name: "shortcut file", contentType: "application/octet-stream", filename: "open.lnk", want: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := domain.IsActiveUpload(tt.contentType, tt.filename); got != tt.want {
				t.Errorf("IsActiveUpload(%q, %q) = %v, want %v", tt.contentType, tt.filename, got, tt.want)
			}
		})
	}
}
