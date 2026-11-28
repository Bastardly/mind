package store

import (
	"errors"
	"fmt"
)

// Error codes. The API maps these to HTTP status codes.
const (
	CodeNotFound     = "not_found"
	CodeInvalid      = "invalid"
	CodeTooLong      = "too_long"
	CodeDuplicate    = "duplicate_subject"
	CodeVersion      = "version_conflict"
	CodeForbidden    = "forbidden"
	CodeConflict     = "conflict"
	CodeUnauthorized = "unauthorized"
)

// Error is a business-rule error with a machine-readable code and optional details.
type Error struct {
	Code    string `json:"code"`
	Message string `json:"error"`
	Details any    `json:"details,omitempty"`
}

func (e *Error) Error() string { return e.Message }

func errf(code, format string, args ...any) *Error {
	return &Error{Code: code, Message: fmt.Sprintf(format, args...)}
}

func notFound(what, id string) *Error { return errf(CodeNotFound, "%s %s not found", what, id) }

// AsError extracts a *Error if err is (or wraps) one.
func AsError(err error) (*Error, bool) {
	var e *Error
	ok := errors.As(err, &e)
	return e, ok
}
