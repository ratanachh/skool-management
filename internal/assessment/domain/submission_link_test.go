package domain_test

import (
	"errors"
	"testing"

	"github.com/ratanachh/skool-management/internal/assessment/domain"
)

func TestValidateSubmissionLinkAcceptsOnlyPlainHTTPS(t *testing.T) {
	t.Parallel()
	tests := []struct {
		link string
		ok   bool
	}{
		{"https://example.com", true},
		{"https://example.com:8443/a/b?c=d#e", true},
		{"https://docs.example.com/d/សួស្តី", true},
		{"https://[2001:db8::1]/a", true},
		{"https://example.com/a@b", true},
		{"", false},
		{"https://", false},
		{"https:///path", false},
		{"https://:443/", false},
		{"https://example.com:port/", false},
		{"https:example.com", false},
		{"https:/example.com", false},
		{"http://example.com", false},
		{"HTTPS://example.com", false},
		{"hTTps://example.com", false},
		{"//example.com", false},
		{"/path", false},
		{"example.com", false},
		{"javascript:alert(1)", false},
		{"JaVaScRiPt:alert(1)", false},
		{"java\tscript:alert(1)", false},
		{"javascript://https://example.com", false},
		{"data:text/html,x", false},
		{"vbscript:x", false},
		{"file:///etc/passwd", false},
		{"https://good.example@evil.example/", false},
		{"https://user:pw@evil.example/", false},
		{"https://@evil.example/", false},
		{"https://evil.example\\@good.example/", false},
		{"https:\\\\evil.example", false},
		{"https://%65xample.com/%zz", false},
		{"https://example.com/a b", false},
		{" https://example.com", false},
		{"https://example.com ", false},
		{"https://example.com\n", false},
		{"https://exam\tple.com", false},
		{"https://example.com/\x00", false},
		{"https://example.com/\x7f", false},
		{"https://example.com/\u0085", false},
		{"https://example.com/\u00a0", false},
		{"https://example.com/\u202efdp.exe", false},
		{"https://exam\u200bple.com", false},
		{"\ufeffhttps://example.com", false},
		{"https://example.com/\xff", false},
	}
	for _, tt := range tests {
		err := domain.ValidateSubmissionLink(tt.link)
		if tt.ok != (err == nil) || (err != nil && !errors.Is(err, domain.ErrInvalidSubmissionLink)) {
			t.Errorf("ValidateSubmissionLink(%q) = %v, want ok %v", tt.link, err, tt.ok)
		}
	}
}
