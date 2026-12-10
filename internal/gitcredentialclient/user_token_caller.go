package gitcredentialclient

import (
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync/atomic"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

// An optional caller assertion on a git user-token fetch: an HS256 JWT signed
// with GIT_USER_TOKEN_CALLER_SECRET, naming which reliant process is asking.
// A control plane that requires it verifies it; one that does not ignores it.
// The names below are a cross-repo contract with the control plane.
const (
	// UserTokenCallerHeader carries the assertion.
	//
	//nolint:gosec // a header name, not a credential
	UserTokenCallerHeader = "X-Reliant-Git-Token-Caller"
	// UserTokenCallerAudience is the only aud the assertion admits.
	UserTokenCallerAudience = "control-plane/git-user-token"
	// UserTokenCallerAPI and UserTokenCallerWorker are the subjects the api
	// server and the worker sign as. No other process asserts.
	UserTokenCallerAPI    = "reliant-api"
	UserTokenCallerWorker = "reliant-worker"
	// UserTokenCallerSecretMinLen is the shortest secret that signs.
	UserTokenCallerSecretMinLen = 32
	// userTokenCallerLifetime is exp - iat; the verifier refuses over ten
	// minutes, and a fresh assertion is signed per call.
	userTokenCallerLifetime = 5 * time.Minute
)

// ErrUserTokenCallerSecret: the secret is too short to sign with.
var ErrUserTokenCallerSecret = errors.New("gitcredentialclient: GIT_USER_TOKEN_CALLER_SECRET is shorter than 32 bytes")

// processCallerSubject is who this process asserts to be, set once at boot by
// the entrypoint of each root that fetches user tokens. Empty: no assertion.
var processCallerSubject atomic.Value

// SetProcessCallerSubject records which reliant process this is
// (UserTokenCallerAPI or UserTokenCallerWorker). A process that never sets it
// signs no assertion.
func SetProcessCallerSubject(subject string) { processCallerSubject.Store(subject) }

func configuredCallerSubject() string {
	s, _ := processCallerSubject.Load().(string)
	return s
}

// SignUserTokenCallerAssertion signs a fresh caller assertion with secret.
func SignUserTokenCallerAssertion(secret, subject string, now time.Time) (string, error) {
	if len(secret) < UserTokenCallerSecretMinLen {
		return "", ErrUserTokenCallerSecret
	}
	signed, err := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{
		"sub": subject,
		"aud": UserTokenCallerAudience,
		"iat": now.Unix(),
		"exp": now.Add(userTokenCallerLifetime).Unix(),
	}).SignedString([]byte(secret))
	if err != nil {
		return "", fmt.Errorf("gitcredentialclient: signing the user token caller assertion: %w", err)
	}
	return signed, nil
}

// userTokenCallerHeaders is the header set for one user-token fetch: the
// assertion when this client has a usable secret and a subject, none otherwise.
func (c *Client) userTokenCallerHeaders() (map[string]string, error) {
	if len(c.callerSecret) < UserTokenCallerSecretMinLen || c.callerSubject == "" {
		return nil, nil
	}
	assertion, err := SignUserTokenCallerAssertion(c.callerSecret, c.callerSubject, time.Now())
	if err != nil {
		return nil, err
	}
	return map[string]string{UserTokenCallerHeader: assertion}, nil
}

// WarnIfCallerSecretUnusable logs, once at boot and without the value, that
// GIT_USER_TOKEN_CALLER_SECRET is set but too short to sign with, so no
// assertion will be sent. Unset is the normal state and says nothing. It
// reports whether it warned.
func WarnIfCallerSecretUnusable(logger *slog.Logger, secret string) bool {
	secret = strings.TrimSpace(secret)
	if secret == "" || len(secret) >= UserTokenCallerSecretMinLen {
		return false
	}
	logger.Warn("GIT_USER_TOKEN_CALLER_SECRET is set but shorter than 32 bytes: no caller assertion will be sent on git user-token fetches",
		"min_bytes", UserTokenCallerSecretMinLen, "got_bytes", len(secret))
	return true
}
