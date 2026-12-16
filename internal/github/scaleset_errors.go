package github

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/actions/scaleset"

	"github.com/markmals/hangar/internal/failure"
)

// lastAnswer is the last answer one scaleset operation received. The
// scaleset module reports a 5xx answer only as text, and any answer without
// saying which of an operation's requests got it.
type lastAnswer struct {
	path   string
	status int
	header http.Header
}

type lastAnswerKey struct{}

// answerRecorder notes each answer in the lastAnswer its request's context
// carries.
type answerRecorder struct{ inner scaleset.HTTPClient }

func (c answerRecorder) Do(req *http.Request) (*http.Response, error) {
	resp, err := c.inner.Do(req)
	if last, ok := req.Context().Value(lastAnswerKey{}).(*lastAnswer); ok && resp != nil {
		*last = lastAnswer{path: req.URL.Path, status: resp.StatusCode, header: resp.Header}
	}
	return resp, err
}

// classified runs one scaleset operation about repository and classifies
// its failure.
func classified(ctx context.Context, repository string, operation func(context.Context) error) error {
	last := &lastAnswer{}
	err := operation(context.WithValue(ctx, lastAnswerKey{}, last))
	if err == nil {
		return nil
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	var limited *scaleset.RateLimitError
	var transport *url.Error
	switch {
	case errors.As(err, &limited):
		return unavailable(limited.StatusCode, limited.RetryAfter, "GitHub's rate limit was reached")
	case errors.As(err, &transport):
		return unavailable(0, 0, "GitHub's runner scale set service could not be reached: "+err.Error())
	case last.status == http.StatusNotFound && strings.Contains(last.path, "/app/installations/"):
		// GitHub answers 404 for an installation the App does not have.
		return credentialRefused(last.status)
	case last.status >= 300:
		return answerFailure(last.status, last.header, false, err.Error(), repository, time.Now())
	default:
		return failure.New(failure.Internal, "runner scale set request for %s failed: %v", repository, err)
	}
}
