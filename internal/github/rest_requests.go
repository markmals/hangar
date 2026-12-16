package github

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/markmals/hangar/internal/buildinfo"
	"github.com/markmals/hangar/internal/failure"
)

// url is the API URL of the path segments, each escaped.
func (r *rest) url(segments ...string) string {
	var b strings.Builder
	b.WriteString(r.baseURL)
	for _, segment := range segments {
		b.WriteByte('/')
		b.WriteString(url.PathEscape(segment))
	}
	return b.String()
}

// send makes one request as the installation and returns GitHub's answer
// whatever its status; only failing to get an answer is an error.
func (r *rest) send(ctx context.Context, method, target, accept string, payload any) (answer, error) {
	token, err := r.installationToken(ctx, false)
	if err != nil {
		return answer{}, err
	}
	return r.exchange(ctx, method, target, accept, "token "+token, payload)
}

func (r *rest) exchange(ctx context.Context, method, target, accept, authorization string, payload any) (answer, error) {
	var body io.Reader
	if payload != nil {
		encoded, err := json.Marshal(payload)
		if err != nil {
			return answer{}, failure.New(failure.Internal, "encode %s %s: %v", method, target, err)
		}
		body = bytes.NewReader(encoded)
	}
	req, err := http.NewRequestWithContext(ctx, method, target, body)
	if err != nil {
		return answer{}, failure.New(failure.Internal, "build %s %s: %v", method, target, err)
	}
	req.Header.Set("Accept", accept)
	req.Header.Set("Authorization", authorization)
	req.Header.Set("X-GitHub-Api-Version", apiVersion)
	req.Header.Set("User-Agent", "hangar/"+buildinfo.Version)
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := r.http.Do(req)
	if err != nil {
		return answer{}, unreachable(ctx, err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return answer{}, unreachable(ctx, err)
	}
	return answer{status: resp.StatusCode, header: resp.Header, body: data}, nil
}

// unreachable is a request that got no answer. A cancelled or expired
// context is the caller's doing and stays a context error.
func unreachable(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return unavailable(0, 0, "GitHub could not be reached: "+err.Error())
}

// fail classifies an unsuccessful answer about repository ("" for none).
func (r *rest) fail(reply answer, repository string) error {
	message := gitHubMessage(reply.body)
	return answerFailure(reply.status, reply.header, rateLimited(reply.status, reply.header, message), message, repository, r.now())
}

// gitHubMessage is the message of GitHub's error body, or the start of a
// body that is not GitHub's JSON.
func gitHubMessage(body []byte) string {
	var parsed struct {
		Message string `json:"message"`
	}
	if json.Unmarshal(body, &parsed) == nil && parsed.Message != "" {
		return parsed.Message
	}
	return strings.TrimSpace(string(body[:min(len(body), 200)]))
}

// call makes a JSON request about repository and decodes a successful answer
// into out, when out is not nil.
func (r *rest) call(ctx context.Context, method, target, repository string, payload, out any) error {
	reply, err := r.send(ctx, method, target, jsonMedia, payload)
	if err != nil {
		return err
	}
	if !reply.ok() {
		return r.fail(reply, repository)
	}
	return decode(reply, method, target, out)
}

func decode(reply answer, method, target string, out any) error {
	if out == nil {
		return nil
	}
	if err := json.Unmarshal(reply.body, out); err != nil {
		return failure.New(failure.Internal, "GitHub's answer to %s %s could not be read: %v", method, target, err)
	}
	return nil
}
