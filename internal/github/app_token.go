package github

import (
	"context"
	"crypto/rsa"
	"encoding/json"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"github.com/markmals/hangar/internal/failure"
)

// tokenRenewal is how long before an installation token expires that hangar
// stops using it, so no request starts with a token about to lapse.
const tokenRenewal = 5 * time.Minute

// parseAppKey reads the App's private key. Its error never quotes the key.
func parseAppKey(pemKey []byte) (*rsa.PrivateKey, error) {
	key, err := jwt.ParseRSAPrivateKeyFromPEM(pemKey)
	if err != nil {
		return nil, failure.New(failure.PreconditionFailed, "the GitHub App's private key is not a PEM-encoded RSA private key").
			Suggest("download a new private key from the App's settings page and install it as the service's credential")
	}
	return key, nil
}

// signAppJWT signs the JWT that authenticates as the App itself. It is issued
// a minute in the past to allow for clock drift, as GitHub recommends, and
// lives under GitHub's ten-minute limit.
func signAppJWT(clientID string, key *rsa.PrivateKey, now time.Time) (string, error) {
	signed, err := jwt.NewWithClaims(jwt.SigningMethodRS256, jwt.RegisteredClaims{
		Issuer:    clientID,
		IssuedAt:  jwt.NewNumericDate(now.Add(-time.Minute)),
		ExpiresAt: jwt.NewNumericDate(now.Add(9 * time.Minute)),
	}).SignedString(key)
	if err != nil {
		return "", failure.New(failure.Internal, "sign the App's JWT: %v", err)
	}
	return signed, nil
}

// installationTokens holds the installation token the REST adapter acts with.
type installationTokens struct {
	mu        sync.Mutex
	token     string
	expiresAt time.Time
}

// installationToken returns a token valid for at least tokenRenewal, minting
// one when the cached token is older; fresh mints one regardless.
func (r *rest) installationToken(ctx context.Context, fresh bool) (string, error) {
	r.tokens.mu.Lock()
	defer r.tokens.mu.Unlock()
	if !fresh && r.now().Before(r.tokens.expiresAt.Add(-tokenRenewal)) {
		return r.tokens.token, nil
	}
	token, expiresAt, err := r.mintToken(ctx)
	if err != nil {
		return "", err
	}
	r.tokens.token, r.tokens.expiresAt = token, expiresAt
	return token, nil
}

func (r *rest) mintToken(ctx context.Context) (string, time.Time, error) {
	appJWT, err := signAppJWT(r.clientID, r.key, r.now())
	if err != nil {
		return "", time.Time{}, err
	}
	target := r.url("app", "installations", strconv.FormatInt(r.installationID, 10), "access_tokens")
	reply, err := r.exchange(ctx, http.MethodPost, target, jsonMedia, "Bearer "+appJWT, nil)
	if err != nil {
		return "", time.Time{}, err
	}
	if reply.status == http.StatusNotFound {
		// GitHub answers 404 for an installation the App does not have.
		return "", time.Time{}, credentialRefused(reply.status)
	}
	if !reply.ok() {
		return "", time.Time{}, r.fail(reply, "")
	}
	var minted struct {
		Token     string    `json:"token"`
		ExpiresAt time.Time `json:"expires_at"`
	}
	if err := json.Unmarshal(reply.body, &minted); err != nil || minted.Token == "" {
		return "", time.Time{}, failure.New(failure.Internal, "GitHub's installation token answer could not be read")
	}
	return minted.Token, minted.ExpiresAt, nil
}
