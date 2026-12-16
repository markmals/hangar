package github

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"github.com/markmals/hangar/internal/failure"
)

func serveRepository(gh *fakeGitHub) {
	gh.handle("GET /repos/{owner}/{repo}", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, fakeRepository(r.PathValue("owner"), r.PathValue("repo"), 1, "private"))
	})
}

func TestOneInstallationTokenServesSeveralCalls(t *testing.T) {
	gh := newFakeGitHub(t, newTestClock())
	serveRepository(gh)
	rest := gh.client(t)

	for range 3 {
		if _, err := rest.GetRepository(t.Context(), "markmals", "hangar"); err != nil {
			t.Fatal(err)
		}
	}

	if got := gh.mints(); got != 1 {
		t.Errorf("token requests = %d, want 1", got)
	}
}

func TestInstallationTokenIsRenewedFiveMinutesBeforeItExpires(t *testing.T) {
	clock := newTestClock()
	gh := newFakeGitHub(t, clock)
	serveRepository(gh)
	rest := gh.client(t)
	get := func() {
		t.Helper()
		if _, err := rest.GetRepository(t.Context(), "markmals", "hangar"); err != nil {
			t.Fatal(err)
		}
	}

	get()
	clock.advance(54*time.Minute + 59*time.Second)
	get()
	if got := gh.mints(); got != 1 {
		t.Fatalf("token requests before the renewal window = %d, want 1", got)
	}
	clock.advance(time.Second)
	get()
	if got := gh.mints(); got != 2 {
		t.Errorf("token requests inside the renewal window = %d, want 2", got)
	}
}

func TestAppJWTIsSignedWithTheAppKeyAndNamesTheApp(t *testing.T) {
	clock := newTestClock()
	gh := newFakeGitHub(t, clock)
	serveRepository(gh)

	if _, err := gh.client(t).GetRepository(t.Context(), "markmals", "hangar"); err != nil {
		t.Fatal(err)
	}

	raw := gh.credentials()[0]
	token, err := jwt.Parse(raw, func(*jwt.Token) (any, error) { return &testKey().PublicKey, nil },
		jwt.WithValidMethods([]string{"RS256"}), jwt.WithTimeFunc(clock.Now), jwt.WithIssuedAt())
	if err != nil {
		t.Fatalf("JWT does not verify with the App key's public half: %v", err)
	}
	claims := token.Claims.(jwt.MapClaims)
	if iss, _ := claims.GetIssuer(); iss != testClientID {
		t.Errorf("iss = %q, want the client ID %q", iss, testClientID)
	}
	if iat, _ := claims.GetIssuedAt(); !iat.Time.Equal(clock.Now().Add(-time.Minute)) {
		t.Errorf("iat = %v, want a minute before now (%v)", iat.Time, clock.Now())
	}
	if exp, _ := claims.GetExpirationTime(); !exp.Time.Equal(clock.Now().Add(9 * time.Minute)) {
		t.Errorf("exp = %v, want nine minutes after now (%v)", exp.Time, clock.Now())
	}
	gh.mu.Lock()
	installation := gh.installationID
	gh.mu.Unlock()
	if installation != "4242" {
		t.Errorf("token requested for installation %q, want 4242", installation)
	}
}

func TestCheckCredentialMintsAFreshToken(t *testing.T) {
	gh := newFakeGitHub(t, newTestClock())
	serveRepository(gh)
	rest := gh.client(t)
	if _, err := rest.GetRepository(t.Context(), "markmals", "hangar"); err != nil {
		t.Fatal(err)
	}

	if err := rest.CheckCredential(t.Context()); err != nil {
		t.Fatalf("CheckCredential: %v", err)
	}

	if got := gh.mints(); got != 2 {
		t.Errorf("token requests = %d, want 2: the check proves the key now, not an hour ago", got)
	}
}

func TestRefusedTokenRequestIsAPreconditionFailure(t *testing.T) {
	for _, status := range []int{http.StatusUnauthorized, http.StatusNotFound} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			gh := newFakeGitHub(t, newTestClock())
			gh.mintStatus = status
			gh.mintBody = `{"message":"A JSON web token could not be decoded"}`

			err := gh.client(t).CheckCredential(t.Context())

			failed := wantFailure(t, err, failure.PreconditionFailed)
			if !strings.Contains(failed.Message, "credential was refused") {
				t.Errorf("message = %q, want it to say the App's credential was refused", failed.Message)
			}
			if len(failed.Suggestions) == 0 {
				t.Error("no suggestion for repairing the credential")
			}
			wantNoCredential(t, err, gh.credentials()...)
		})
	}
}

func TestNewRESTRefusesAKeyThatIsNotAnRSAPrivateKey(t *testing.T) {
	secret := "c2VjcmV0LWtleS1tYXRlcmlhbA"
	_, err := NewREST(RESTConfig{
		AppClientID:    testClientID,
		InstallationID: testInstallationID,
		PrivateKeyPEM:  []byte("-----BEGIN RSA PRIVATE KEY-----\n" + secret + "\n-----END RSA PRIVATE KEY-----\n"),
	})

	wantFailure(t, err, failure.PreconditionFailed)
	wantNoCredential(t, err, secret)
}

func TestRequestsCarryTheInstallationToken(t *testing.T) {
	gh := newFakeGitHub(t, newTestClock())
	var authorization, version string
	gh.handle("GET /repos/{owner}/{repo}", func(w http.ResponseWriter, r *http.Request) {
		authorization, version = r.Header.Get("Authorization"), r.Header.Get("X-GitHub-Api-Version")
		writeJSON(w, http.StatusOK, fakeRepository("markmals", "hangar", 1, "private"))
	})

	if _, err := gh.client(t).GetRepository(t.Context(), "markmals", "hangar"); err != nil {
		t.Fatal(err)
	}

	if want := "token " + gh.credentials()[1]; authorization != want {
		t.Errorf("Authorization = %q, want %q", authorization, want)
	}
	if version != "2022-11-28" {
		t.Errorf("X-GitHub-Api-Version = %q, want 2022-11-28", version)
	}
}
