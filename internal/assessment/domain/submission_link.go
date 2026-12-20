package domain

import (
	"net/url"
	"strings"
	"unicode"
	"unicode/utf8"
)

// ValidateSubmissionLink checks a link a student hands in. Only an absolute https URL with a host is
// accepted. Everything a browser might read differently from this parser is refused rather than
// cleaned up: another scheme or a mixed-case one, a protocol-relative or opaque URL, user info
// before the host, backslashes, whitespace, control and invisible formatting characters.
func ValidateSubmissionLink(link string) error {
	if !strings.HasPrefix(link, "https://") || !utf8.ValidString(link) || strings.ContainsFunc(link, unsafeLinkRune) {
		return ErrInvalidSubmissionLink
	}
	u, err := url.Parse(link)
	if err != nil || u.Scheme != "https" || u.Opaque != "" || u.User != nil || u.Hostname() == "" {
		return ErrInvalidSubmissionLink
	}
	return nil
}

func unsafeLinkRune(r rune) bool {
	return r == '\\' || unicode.IsSpace(r) || unicode.IsControl(r) || unicode.Is(unicode.Cf, r)
}
