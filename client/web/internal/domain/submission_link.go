package domain

import (
	"net/url"
	"strings"
	"unicode"
	"unicode/utf8"
)

// IsSafeSubmissionLink reports whether a handed-in link may be sent to the backend and rendered as a
// link. It is the same rule as the assessment service's ValidateSubmissionLink, and it is applied
// again when rendering because rows stored before that rule may hold any scheme.
func IsSafeSubmissionLink(link string) bool {
	if !strings.HasPrefix(link, "https://") || !utf8.ValidString(link) || strings.ContainsFunc(link, unsafeLinkRune) {
		return false
	}
	u, err := url.Parse(link)
	return err == nil && u.Scheme == "https" && u.Opaque == "" && u.User == nil && u.Hostname() != ""
}

func unsafeLinkRune(r rune) bool {
	return r == '\\' || unicode.IsSpace(r) || unicode.IsControl(r) || unicode.Is(unicode.Cf, r)
}

// SubmissionLinkLabel is the host and path a safe link is shown as.
func SubmissionLinkLabel(link string) string {
	u, err := url.Parse(link)
	if err != nil {
		return ""
	}
	return u.Host + u.EscapedPath()
}
