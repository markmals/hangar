package github

import (
	"net/http"
	"regexp"
	"strconv"
	"time"

	"github.com/markmals/hangar/internal/failure"
)

// answer is GitHub's reply to one request: its status, headers and body.
type answer struct {
	status int
	header http.Header
	body   []byte
}

func (a answer) ok() bool { return a.status >= 200 && a.status < 300 }

// rateLimitMessage marks a 403 as a rate limit: GitHub's primary limit says
// "API rate limit exceeded", the secondary one "secondary rate limit".
var rateLimitMessage = regexp.MustCompile(`(?i)rate limit`)

// rateLimited reports whether GitHub refused the request for its rate limit
// rather than for what was asked.
func rateLimited(status int, header http.Header, message string) bool {
	switch status {
	case http.StatusTooManyRequests:
		return true
	case http.StatusForbidden:
		return header.Get("X-RateLimit-Remaining") == "0" || header.Get("Retry-After") != "" ||
			rateLimitMessage.MatchString(message)
	default:
		return false
	}
}

// answerFailure classifies an unsuccessful answer. repository names the
// repository the request was about, "" when it was about none; limited is
// whether the answer is a rate limit.
func answerFailure(status int, header http.Header, limited bool, message, repository string, now time.Time) *failure.Error {
	switch {
	case limited:
		return unavailable(status, retryAfter(header, now), "GitHub's rate limit was reached")
	case status >= 500:
		return unavailable(status, retryAfter(header, now), "GitHub answered "+strconv.Itoa(status))
	case status == http.StatusUnauthorized:
		return credentialRefused(status)
	case status == http.StatusNotFound && repository != "":
		return repositoryNotFound(repository)
	case status == http.StatusConflict:
		return failure.New(failure.Conflict, "GitHub reported a conflict: %s", message).With("status", status)
	case status == http.StatusForbidden:
		return failure.New(failure.PreconditionFailed, "GitHub refused the App's request: %s", message).
			With("status", status).
			Suggest("give the App the repository permissions deploy/github-app.json lists: " +
				"Administration and Variables (read and write), Contents and Metadata (read)")
	default:
		return failure.New(failure.Internal, "GitHub answered %d: %s", status, message).With("status", status)
	}
}

// unavailable is GitHub failing to serve a request it may serve later. status
// is 0 when nothing answered.
func unavailable(status int, wait time.Duration, message string) *failure.Error {
	failed := failure.New(failure.Unavailable, "%s", message)
	if status != 0 {
		failed.With("status", status)
	}
	if wait > 0 {
		failed.With("retryAfter", int((wait+time.Second-1)/time.Second))
	}
	return failed
}

func credentialRefused(status int) *failure.Error {
	return failure.New(failure.PreconditionFailed, "the App's credential was refused").
		With("status", status).
		Suggest("check github.app_client_id, github.installation_id and the App's private key in /etc/hangar/config.toml, " +
			"then restart the service")
}

func repositoryNotFound(repository string) *failure.Error {
	return failure.New(failure.NotFound, "repository %s does not exist or the App cannot see it", repository).
		With("repository", repository).
		Suggest("hangar repos list")
}

// retryAfter is how long GitHub asked the caller to wait: Retry-After, or
// the reset of a spent rate limit. It is 0 when GitHub did not say.
func retryAfter(header http.Header, now time.Time) time.Duration {
	if seconds, err := strconv.Atoi(header.Get("Retry-After")); err == nil && seconds > 0 {
		return time.Duration(seconds) * time.Second
	}
	if header.Get("X-RateLimit-Remaining") != "0" {
		return 0
	}
	reset, err := strconv.ParseInt(header.Get("X-RateLimit-Reset"), 10, 64)
	if err != nil {
		return 0
	}
	return max(time.Unix(reset, 0).Sub(now), 0)
}
