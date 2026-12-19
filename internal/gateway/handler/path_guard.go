package handler

import (
	"errors"
	"strings"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/pkg/apperr"
	"github.com/ratanachh/skool-management/pkg/response"
)

// errNonCanonicalPath is the client-facing answer to a path NewPathGuard refuses.
var errNonCanonicalPath = apperr.New("Invalid request path")

// NewPathGuard refuses with 400, before any routing, a request whose path is not in its one
// canonical form (see IsCanonicalPath). Routing, the access log and the proxy all read the raw
// path, and a downstream HTTP client or service may resolve "..", "//" or an encoded separator
// differently, so a path that could resolve to more than one place is never routed.
func NewPathGuard() fiber.Handler {
	return func(c *fiber.Ctx) error {
		if !IsCanonicalPath(string(c.Request().URI().PathOriginal())) {
			return response.FromError(c, fiber.StatusBadRequest, errNonCanonicalPath)
		}
		return c.Next()
	}
}

// IsCanonicalPath reports whether a raw request path (as received, still percent-encoded and
// without its query) means exactly what it says, so it can be routed and forwarded unchanged. It
// is false for a path that:
//   - does not start with "/" or holds a backslash;
//   - has a "." or ".." segment, or an empty segment ("//"); one trailing "/" is allowed;
//   - percent-encodes "/", "\", "%" (double encoding) or a control character, or a character that
//     never needs encoding (letters, digits, "-", ".", "_", "~"), as in "%2e%2e" or "%65xams";
//   - has a "%" not followed by two hex digits.
func IsCanonicalPath(path string) bool {
	if !strings.HasPrefix(path, "/") || strings.ContainsRune(path, '\\') {
		return false
	}
	if checkEncoding(path) != nil {
		return false
	}
	segments := strings.Split(path[1:], "/")
	for i, segment := range segments {
		switch segment {
		case ".", "..":
			return false
		case "":
			if i != len(segments)-1 {
				return false
			}
		}
	}
	return true
}

var errBadEncoding = errors.New("non-canonical percent-encoding")

// checkEncoding returns errBadEncoding for a malformed escape or one that encodes a byte the
// canonical path must carry literally or must not carry at all.
func checkEncoding(path string) error {
	for i := 0; i < len(path); i++ {
		if path[i] != '%' {
			continue
		}
		if i+2 >= len(path) {
			return errBadEncoding
		}
		hi, okHi := unhex(path[i+1])
		lo, okLo := unhex(path[i+2])
		if !okHi || !okLo {
			return errBadEncoding
		}
		if b := hi<<4 | lo; mustNotBeEncoded(b) {
			return errBadEncoding
		}
		i += 2
	}
	return nil
}

func mustNotBeEncoded(b byte) bool {
	switch {
	case b < 0x20 || b == 0x7f:
		return true
	case b >= 'a' && b <= 'z', b >= 'A' && b <= 'Z', b >= '0' && b <= '9':
		return true
	}
	return strings.IndexByte("-._~/\\%", b) >= 0
}

func unhex(c byte) (byte, bool) {
	switch {
	case c >= '0' && c <= '9':
		return c - '0', true
	case c >= 'a' && c <= 'f':
		return c - 'a' + 10, true
	case c >= 'A' && c <= 'F':
		return c - 'A' + 10, true
	}
	return 0, false
}
