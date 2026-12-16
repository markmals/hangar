package github

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/markmals/hangar/internal/failure"
)

const (
	testClientID       = "Iv23liTestClient"
	testInstallationID = 4242
)

var testKey = sync.OnceValue(func() *rsa.PrivateKey {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		panic(err)
	}
	return key
})

// testKeyPEM is the test key as GitHub hands out App keys: PKCS #1 PEM.
func testKeyPEM() []byte {
	return pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(testKey())})
}

type testClock struct {
	mu  sync.Mutex
	now time.Time
}

func newTestClock() *testClock {
	return &testClock{now: time.Date(2026, 12, 16, 9, 0, 0, 0, time.UTC)}
}

func (c *testClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *testClock) advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

// fakeGitHub stands in for api.github.com. It mints installation tokens that
// expire an hour after the test clock's now and refuses every other request
// that does not carry the latest one.
type fakeGitHub struct {
	server *httptest.Server
	mux    *http.ServeMux
	clock  *testClock

	mu             sync.Mutex
	jwts           []string
	tokens         []string
	installationID string
	mintStatus     int
	mintBody       string
}

func newFakeGitHub(t *testing.T, clock *testClock) *fakeGitHub {
	t.Helper()
	gh := &fakeGitHub{mux: http.NewServeMux(), clock: clock}
	gh.mux.HandleFunc("POST /app/installations/{id}/access_tokens", gh.mintToken)
	gh.server = httptest.NewServer(http.HandlerFunc(gh.serve))
	t.Cleanup(gh.server.Close)
	return gh
}

func (gh *fakeGitHub) serve(w http.ResponseWriter, r *http.Request) {
	if !strings.HasPrefix(r.URL.Path, "/app/") && !gh.authorized(r) {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"message": "Bad credentials"})
		return
	}
	gh.mux.ServeHTTP(w, r)
}

func (gh *fakeGitHub) authorized(r *http.Request) bool {
	gh.mu.Lock()
	defer gh.mu.Unlock()
	return len(gh.tokens) > 0 && r.Header.Get("Authorization") == "token "+gh.tokens[len(gh.tokens)-1]
}

func (gh *fakeGitHub) mintToken(w http.ResponseWriter, r *http.Request) {
	gh.mu.Lock()
	defer gh.mu.Unlock()
	gh.jwts = append(gh.jwts, strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
	gh.installationID = r.PathValue("id")
	if gh.mintStatus != 0 {
		w.WriteHeader(gh.mintStatus)
		fmt.Fprint(w, gh.mintBody)
		return
	}
	token := fmt.Sprintf("ghs_fakeInstallationToken%04d", len(gh.tokens)+1)
	gh.tokens = append(gh.tokens, token)
	writeJSON(w, http.StatusCreated, map[string]string{
		"token":      token,
		"expires_at": gh.clock.Now().Add(time.Hour).Format(time.RFC3339),
	})
}

func (gh *fakeGitHub) handle(pattern string, handler http.HandlerFunc) {
	gh.mux.HandleFunc(pattern, handler)
}

func (gh *fakeGitHub) mints() int {
	gh.mu.Lock()
	defer gh.mu.Unlock()
	return len(gh.jwts)
}

// credentials are every secret the fake has seen or handed out.
func (gh *fakeGitHub) credentials() []string {
	gh.mu.Lock()
	defer gh.mu.Unlock()
	return append(append([]string{}, gh.jwts...), gh.tokens...)
}

func (gh *fakeGitHub) client(t *testing.T) REST {
	t.Helper()
	rest, err := NewREST(RESTConfig{
		AppClientID:    testClientID,
		InstallationID: testInstallationID,
		PrivateKeyPEM:  testKeyPEM(),
		BaseURL:        gh.server.URL,
		HTTPClient:     gh.server.Client(),
		Now:            gh.clock.Now,
	})
	if err != nil {
		t.Fatalf("NewREST: %v", err)
	}
	return rest
}

func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

func fakeRepository(owner, name string, id int64, visibility string) map[string]any {
	return map[string]any{
		"id":             id,
		"name":           name,
		"full_name":      owner + "/" + name,
		"owner":          map[string]any{"login": owner},
		"private":        visibility == "private",
		"visibility":     visibility,
		"archived":       false,
		"default_branch": "main",
	}
}

// wantFailure fails the test unless err is a failure with code.
func wantFailure(t *testing.T, err error, code failure.Code) *failure.Error {
	t.Helper()
	var failed *failure.Error
	if !errors.As(err, &failed) {
		t.Fatalf("error = %v (%T), want a *failure.Error with code %s", err, err, code)
	}
	if failed.Code != code {
		t.Fatalf("code = %s (%v), want %s", failed.Code, failed, code)
	}
	return failed
}

// fataler is a *testing.T or a *rapid.T.
type fataler interface {
	Helper()
	Fatalf(format string, args ...any)
}

// wantNoCredential fails the test when err, as text or as the JSON a caller
// sees, contains any of the secrets.
func wantNoCredential(t fataler, err error, secrets ...string) {
	t.Helper()
	text := err.Error()
	if failed, ok := errors.AsType[*failure.Error](err); ok {
		envelope, _ := json.Marshal(failure.Envelope{Error: failed})
		text += string(envelope)
	}
	for _, secret := range append(secrets, "PRIVATE KEY") {
		if secret != "" && strings.Contains(text, secret) {
			t.Fatalf("error %q contains a credential", text)
		}
	}
}
