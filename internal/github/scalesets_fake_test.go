package github

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/actions/scaleset"
	"github.com/golang-jwt/jwt/v5"
)

const (
	fakeInstallationToken = "ghs_fakeScaleSetInstallationToken"
	fakeRegistrationToken = "AFAKEREGISTRATIONTOKEN"
	fakeQueueToken        = "fake-message-queue-token"
	fakeSessionID         = "6f1c2a52-6a4f-4a9a-9d3c-7d6c8f2b1e01"
)

// fakeActions stands in for GitHub's runner registration endpoints and the
// Actions service behind them, as the scaleset module's own tests do. Each
// repository gets its own tenant URL, so requests show which repository a
// client was made for.
type fakeActions struct {
	server     *httptest.Server
	mux        *http.ServeMux
	adminToken string

	mu            sync.Mutex
	requests      []actionsRequest
	registrations map[string]int
	scaleSets     map[string][]scaleset.RunnerScaleSet
	messages      []string
	failure       *injectedFailure
}

type actionsRequest struct {
	method string
	path   string
	query  url.Values
	header http.Header
	body   []byte
}

// injectedFailure answers every request whose path ends with suffix.
type injectedFailure struct {
	method, suffix string
	status         int
	header         map[string]string
	body           string
}

func newFakeActions(t *testing.T) *fakeActions {
	t.Helper()
	admin, err := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.RegisteredClaims{
		ExpiresAt: jwt.NewNumericDate(time.Now().Add(time.Hour)),
	}).SignedString([]byte("fake admin signing key"))
	if err != nil {
		t.Fatal(err)
	}
	fa := &fakeActions{
		mux:           http.NewServeMux(),
		adminToken:    admin,
		registrations: map[string]int{},
		scaleSets:     map[string][]scaleset.RunnerScaleSet{},
	}
	fa.routes()
	fa.server = httptest.NewServer(http.HandlerFunc(fa.serve))
	t.Cleanup(fa.server.Close)
	return fa
}

func (fa *fakeActions) serve(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	r.Body = io.NopCloser(bytes.NewReader(body))
	fa.mu.Lock()
	fa.requests = append(fa.requests, actionsRequest{r.Method, r.URL.Path, r.URL.Query(), r.Header.Clone(), body})
	injected := fa.failure
	fa.mu.Unlock()
	if injected != nil && r.Method == injected.method && strings.HasSuffix(r.URL.Path, injected.suffix) {
		for key, value := range injected.header {
			w.Header().Set(key, value)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(injected.status)
		fmt.Fprint(w, injected.body)
		return
	}
	fa.mux.ServeHTTP(w, r)
}

func (fa *fakeActions) failWith(f injectedFailure) {
	fa.mu.Lock()
	defer fa.mu.Unlock()
	fa.failure = &f
}

const scaleSetsPath = "/tenant/{owner}/{repo}/_apis/runtime/runnerscalesets"

func (fa *fakeActions) routes() {
	fa.mux.HandleFunc("POST /api/v3/app/installations/{id}/access_tokens", func(w http.ResponseWriter, r *http.Request) {
		appJWT := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		_, err := jwt.Parse(appJWT, func(*jwt.Token) (any, error) { return &testKey().PublicKey, nil },
			jwt.WithValidMethods([]string{"RS256"}), jwt.WithIssuer(testClientID))
		if err != nil || r.PathValue("id") != strconv.Itoa(testInstallationID) {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"message": "A JSON web token could not be decoded"})
			return
		}
		writeJSON(w, http.StatusCreated, map[string]string{"token": fakeInstallationToken, "expires_at": "2099-01-01T00:00:00Z"})
	})
	fa.mux.HandleFunc("POST /api/v3/repos/{owner}/{repo}/actions/runners/registration-token", func(w http.ResponseWriter, r *http.Request) {
		fa.mu.Lock()
		fa.registrations[r.PathValue("owner")+"/"+r.PathValue("repo")]++
		fa.mu.Unlock()
		writeJSON(w, http.StatusCreated, map[string]string{"token": fakeRegistrationToken, "expires_at": "2099-01-01T00:00:00Z"})
	})
	fa.mux.HandleFunc("POST /api/v3/actions/runner-registration", func(w http.ResponseWriter, r *http.Request) {
		var registration struct{ URL string }
		_ = json.NewDecoder(r.Body).Decode(&registration)
		configURL, _ := url.Parse(registration.URL)
		writeJSON(w, http.StatusCreated, map[string]string{"url": fa.server.URL + "/tenant" + configURL.Path + "/", "token": fa.adminToken})
	})
	fa.mux.HandleFunc("GET "+scaleSetsPath, fa.findScaleSet)
	fa.mux.HandleFunc("POST "+scaleSetsPath, fa.createScaleSet)
	fa.mux.HandleFunc("DELETE "+scaleSetsPath+"/{id}", fa.deleteScaleSet)
	fa.mux.HandleFunc("POST "+scaleSetsPath+"/{id}/sessions", fa.createSession)
	fa.mux.HandleFunc("DELETE "+scaleSetsPath+"/{id}/sessions/{session}", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})
	fa.mux.HandleFunc("POST "+scaleSetsPath+"/{id}/acquirejobs", func(w http.ResponseWriter, r *http.Request) {
		var ids []int64
		_ = json.NewDecoder(r.Body).Decode(&ids)
		writeJSON(w, http.StatusOK, map[string]any{"count": 1, "value": ids[:1]})
	})
	fa.mux.HandleFunc("POST "+scaleSetsPath+"/{id}/generatejitconfig", func(w http.ResponseWriter, r *http.Request) {
		var setting scaleset.RunnerScaleSetJitRunnerSetting
		_ = json.NewDecoder(r.Body).Decode(&setting)
		writeJSON(w, http.StatusOK, map[string]any{
			"runner":           map[string]any{"id": 31, "name": setting.Name},
			"encodedJITConfig": "ZmFrZS1qaXQtY29uZmln",
		})
	})
	fa.mux.HandleFunc("GET /queue/{owner}/{repo}", fa.nextMessage)
	fa.mux.HandleFunc("DELETE /queue/{owner}/{repo}/{message}", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})
}

func repository(r *http.Request) string { return r.PathValue("owner") + "/" + r.PathValue("repo") }

func (fa *fakeActions) findScaleSet(w http.ResponseWriter, r *http.Request) {
	fa.mu.Lock()
	defer fa.mu.Unlock()
	var found []scaleset.RunnerScaleSet
	for _, set := range fa.scaleSets[repository(r)] {
		if set.Name == r.URL.Query().Get("name") && strconv.Itoa(set.RunnerGroupID) == r.URL.Query().Get("runnerGroupId") {
			found = append(found, set)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"count": len(found), "value": found})
}

func (fa *fakeActions) createScaleSet(w http.ResponseWriter, r *http.Request) {
	fa.mu.Lock()
	defer fa.mu.Unlock()
	var set scaleset.RunnerScaleSet
	_ = json.NewDecoder(r.Body).Decode(&set)
	set.ID = 40 + len(fa.scaleSets[repository(r)])
	fa.scaleSets[repository(r)] = append(fa.scaleSets[repository(r)], set)
	writeJSON(w, http.StatusOK, set)
}

func (fa *fakeActions) deleteScaleSet(w http.ResponseWriter, r *http.Request) {
	fa.mu.Lock()
	defer fa.mu.Unlock()
	sets := fa.scaleSets[repository(r)]
	for i, set := range sets {
		if strconv.Itoa(set.ID) == r.PathValue("id") {
			fa.scaleSets[repository(r)] = append(sets[:i], sets[i+1:]...)
			w.WriteHeader(http.StatusNoContent)
			return
		}
	}
	writeJSON(w, http.StatusNotFound, map[string]string{"typeName": "RunnerScaleSetNotFoundException", "message": "not found"})
}

var fakeStatistics = scaleset.RunnerScaleSetStatistic{TotalAvailableJobs: 1, TotalAssignedJobs: 3, TotalRunningJobs: 2}

func (fa *fakeActions) createSession(w http.ResponseWriter, r *http.Request) {
	var requested scaleset.RunnerScaleSetSession
	_ = json.NewDecoder(r.Body).Decode(&requested)
	id, _ := strconv.Atoi(r.PathValue("id"))
	writeJSON(w, http.StatusOK, map[string]any{
		"sessionId":               fakeSessionID,
		"ownerName":               requested.OwnerName,
		"runnerScaleSet":          map[string]any{"id": id, "name": "tangerine"},
		"messageQueueUrl":         fa.server.URL + "/queue/" + repository(r),
		"messageQueueAccessToken": fakeQueueToken,
		"statistics":              fakeStatistics,
	})
}

// queueMessage makes the next poll answer with one message of job messages.
func (fa *fakeActions) queueMessage(id int, jobs ...map[string]any) {
	body, _ := json.Marshal(jobs)
	message, _ := json.Marshal(map[string]any{
		"messageId":   id,
		"messageType": "RunnerScaleSetJobMessages",
		"body":        string(body),
		"statistics":  fakeStatistics,
	})
	fa.mu.Lock()
	defer fa.mu.Unlock()
	fa.messages = append(fa.messages, string(message))
}

func (fa *fakeActions) nextMessage(w http.ResponseWriter, r *http.Request) {
	fa.mu.Lock()
	defer fa.mu.Unlock()
	if len(fa.messages) == 0 {
		w.WriteHeader(http.StatusAccepted)
		return
	}
	message := fa.messages[0]
	fa.messages = fa.messages[1:]
	w.Header().Set("Content-Type", "application/json")
	fmt.Fprint(w, message)
}

// last is the latest request with the method whose path ends with suffix.
func (fa *fakeActions) last(t *testing.T, method, suffix string) actionsRequest {
	t.Helper()
	fa.mu.Lock()
	defer fa.mu.Unlock()
	for i := len(fa.requests) - 1; i >= 0; i-- {
		if fa.requests[i].method == method && strings.HasSuffix(fa.requests[i].path, suffix) {
			return fa.requests[i]
		}
	}
	t.Fatalf("no %s request to …%s", method, suffix)
	return actionsRequest{}
}

func (fa *fakeActions) registrationsFor(repository string) int {
	fa.mu.Lock()
	defer fa.mu.Unlock()
	return fa.registrations[repository]
}

func (fa *fakeActions) addScaleSet(repository string, id int, name string) {
	fa.mu.Lock()
	defer fa.mu.Unlock()
	fa.scaleSets[repository] = append(fa.scaleSets[repository], scaleset.RunnerScaleSet{
		ID: id, Name: name, RunnerGroupID: 1, Statistics: &fakeStatistics,
	})
}

func (fa *fakeActions) client(t *testing.T) ScaleSets {
	t.Helper()
	sets, err := NewScaleSets(ScaleSetsConfig{
		AppClientID:    testClientID,
		InstallationID: testInstallationID,
		PrivateKeyPEM:  testKeyPEM(),
		GitHubURL:      fa.server.URL,
		HTTPClient:     fa.server.Client(),
	})
	if err != nil {
		t.Fatalf("NewScaleSets: %v", err)
	}
	return sets
}

func (fa *fakeActions) credentials() []string {
	return []string{fakeInstallationToken, fakeRegistrationToken, fakeQueueToken, fa.adminToken}
}
