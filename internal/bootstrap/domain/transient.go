package domain

import "errors"

// transientError marks a failure that may pass if the same step is tried again: the server was
// unreachable, still starting, or answered with a server error.
type transientError struct {
	err error
}

func (e *transientError) Error() string   { return e.err.Error() }
func (e *transientError) Unwrap() error   { return e.err }
func (e *transientError) Transient() bool { return true }

// Transient marks err as worth retrying. A nil err stays nil.
func Transient(err error) error {
	if err == nil {
		return nil
	}
	return &transientError{err: err}
}

// IsTransient reports whether the first error in err's chain with a Transient() bool method says
// it is worth retrying. An error without one, such as a rejected request or a broken setting, is
// final.
func IsTransient(err error) bool {
	var marked interface{ Transient() bool }
	return errors.As(err, &marked) && marked.Transient()
}
