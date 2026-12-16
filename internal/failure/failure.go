// Package failure is hangar's one error model. The command prints a failure as
// {"error": {...}} on stderr and exits with the code's status; the service
// answers with the same envelope and the code's HTTP status, so a failure on a
// host reaches the caller unchanged.
package failure

import (
	"errors"
	"fmt"
	"net/http"
)

// Code is a stable, machine-readable failure class.
type Code string

const (
	InvalidArgument    Code = "INVALID_ARGUMENT"
	NotFound           Code = "NOT_FOUND"
	PreconditionFailed Code = "PRECONDITION_FAILED"
	Conflict           Code = "CONFLICT"
	Unavailable        Code = "UNAVAILABLE"
	Timeout            Code = "TIMEOUT"
	Internal           Code = "INTERNAL"
)

// Codes lists every code, in the order the reference documents them.
var Codes = []Code{InvalidArgument, NotFound, PreconditionFailed, Conflict, Unavailable, Timeout, Internal}

// ExitStatus is the process exit status a command uses for the code.
func (c Code) ExitStatus() int {
	switch c {
	case InvalidArgument:
		return 2
	case NotFound, PreconditionFailed:
		return 3
	case Conflict:
		return 4
	case Unavailable, Timeout:
		return 5
	default:
		return 70
	}
}

// HTTPStatus is the status the service answers with for the code.
func (c Code) HTTPStatus() int {
	switch c {
	case InvalidArgument:
		return http.StatusBadRequest
	case NotFound:
		return http.StatusNotFound
	case PreconditionFailed:
		return http.StatusPreconditionFailed
	case Conflict:
		return http.StatusConflict
	case Unavailable:
		return http.StatusServiceUnavailable
	case Timeout:
		return http.StatusGatewayTimeout
	default:
		return http.StatusInternalServerError
	}
}

// Retryable reports whether repeating the same call later can succeed
// without the caller changing anything.
func (c Code) Retryable() bool {
	return c == Unavailable || c == Timeout
}

// Error is a failure with everything a caller needs to recover from it.
type Error struct {
	Code        Code           `json:"code"`
	Message     string         `json:"message"`
	Retryable   bool           `json:"retryable"`
	Details     map[string]any `json:"details"`
	Suggestions []string       `json:"suggestions"`
}

// Envelope is the one JSON object a failure is printed or served as.
type Envelope struct {
	Error *Error `json:"error"`
}

// New returns a failure whose retryability follows from its code.
func New(code Code, format string, args ...any) *Error {
	return &Error{
		Code:        code,
		Message:     fmt.Sprintf(format, args...),
		Retryable:   code.Retryable(),
		Details:     map[string]any{},
		Suggestions: []string{},
	}
}

func (e *Error) Error() string {
	return fmt.Sprintf("%s: %s", e.Code, e.Message)
}

// With records one machine-readable fact about the failure.
func (e *Error) With(key string, value any) *Error {
	e.Details[key] = value
	return e
}

// Suggest adds recovery steps, most often an exact command to run.
func (e *Error) Suggest(steps ...string) *Error {
	e.Suggestions = append(e.Suggestions, steps...)
	return e
}

// As returns err as a failure. An error that carries no failure becomes
// INTERNAL with its message, because a cause nobody classified is a bug.
func As(err error) *Error {
	var failed *Error
	if errors.As(err, &failed) {
		return failed
	}
	return New(Internal, "%s", err.Error())
}

// Is reports whether err carries a failure with the code.
func Is(err error, code Code) bool {
	var failed *Error
	return errors.As(err, &failed) && failed.Code == code
}
