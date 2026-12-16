package transport

import (
	"context"
	"encoding/json"
	"errors"
	"slices"

	"github.com/markmals/hangar/internal/failure"
)

// ResponseFailure is the failure a service answered a call with: the
// ErrorEnvelope of a non-2xx response, its code passed through unchanged. A
// body that is not an envelope is INTERNAL, because a hangar service always
// sends one.
func ResponseFailure(status int, body []byte) *failure.Error {
	var envelope failure.Envelope
	if err := json.Unmarshal(body, &envelope); err == nil && envelope.Error != nil &&
		slices.Contains(failure.Codes, envelope.Error.Code) {
		failed := envelope.Error
		if failed.Details == nil {
			failed.Details = map[string]any{}
		}
		if failed.Suggestions == nil {
			failed.Suggestions = []string{}
		}
		return failed
	}
	const limit = 512
	if len(body) > limit {
		body = body[:limit]
	}
	return failure.New(failure.Internal, "the service answered HTTP %d without an error envelope", status).
		With("status", status).
		With("body", string(body))
}

// CallFailure is the failure behind an error an API call through a Client
// returned: the transport's own (the host did not answer, refused the key,
// presented another host key), TIMEOUT when the call's context ran out, or
// UNAVAILABLE for a connection that broke another way.
func CallFailure(host string, err error) *failure.Error {
	var failed *failure.Error
	if errors.As(err, &failed) {
		return failed
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return failure.New(failure.Timeout, "%s did not answer in time", host).With("host", host)
	}
	return failure.New(failure.Unavailable, "%s did not answer: %v", host, err).
		With("host", host).
		With("error", err.Error())
}
