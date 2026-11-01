// Package apperr marks errors whose message was written for API clients. Everything else, such as a
// database error, may hold internal detail, so response.FromError logs it and sends the client a
// generic message instead. It depends only on the standard library, so domain packages can use it.
package apperr

import (
	"errors"
	"fmt"
)

// Error is an error whose message is safe to show to API clients.
type Error struct {
	message string
	base    error
}

func (e *Error) Error() string { return e.message }

// Unwrap lets errors.Is match the sentinel a WithDetail error was built from.
func (e *Error) Unwrap() error { return e.base }

// New returns a client-safe error, usable as a sentinel with errors.Is.
func New(message string) error {
	return &Error{message: message}
}

// Newf returns a client-safe error with a formatted message. Only format in values that are safe
// to show the caller, and never another error.
func Newf(format string, args ...any) error {
	return &Error{message: fmt.Sprintf(format, args...)}
}

// WithDetail adds client-safe detail to base. The result still matches base with errors.Is.
func WithDetail(base error, detail string) error {
	return &Error{message: base.Error() + ": " + detail, base: base}
}

// Message returns the client-safe message in err's chain. It reports false when there is none, and
// then err's own text must not be shown to clients.
func Message(err error) (string, bool) {
	var public *Error
	if errors.As(err, &public) {
		return public.message, true
	}
	return "", false
}
