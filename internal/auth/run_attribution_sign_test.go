// Copyright (c) 2025 Reliant Labs
package auth

import (
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const runAttributionTestSecret = "run-attribution-test-secret-0123456789"

// parseRunAttribution verifies tok as control-plane's verifier does: HS256
// with secret only. Expiry is the caller's to check (now is fixed in tests).
func parseRunAttribution(t *testing.T, tok, secret string) jwt.MapClaims {
	t.Helper()
	claims := jwt.MapClaims{}
	_, err := jwt.NewParser(jwt.WithValidMethods([]string{"HS256"}), jwt.WithoutClaimsValidation()).
		ParseWithClaims(tok, claims, func(*jwt.Token) (any, error) { return []byte(secret), nil })
	require.NoError(t, err)
	return claims
}

func TestSignRunAttributionClaims(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	tok, err := SignRunAttribution(runAttributionTestSecret, RunAttributionClaims{
		OrgID: "org-1", RunID: "run-1", EndUserID: "eu-1", EngineAppID: "app-1",
	}, now)
	require.NoError(t, err)

	claims := parseRunAttribution(t, tok, runAttributionTestSecret)
	assert.Equal(t, jwt.MapClaims{
		"sub":           "run-attribution",
		"org_id":        "org-1",
		"run_id":        "run-1",
		"end_user_id":   "eu-1",
		"engine_app_id": "app-1",
		"iat":           float64(now.Unix()),
		"exp":           float64(now.Add(5 * time.Minute).Unix()),
	}, claims)
}

func TestSignRunAttributionOmitsEmptyOptionalClaims(t *testing.T) {
	tok, err := SignRunAttribution(runAttributionTestSecret, RunAttributionClaims{OrgID: "org-1", RunID: "run-1"}, time.Now())
	require.NoError(t, err)
	claims := parseRunAttribution(t, tok, runAttributionTestSecret)
	assert.NotContains(t, claims, "end_user_id")
	assert.NotContains(t, claims, "engine_app_id")
	assert.Equal(t, "org-1", claims["org_id"])
	assert.Equal(t, "run-1", claims["run_id"])
}

func TestSignRunAttributionRefuses(t *testing.T) {
	_, err := SignRunAttribution("", RunAttributionClaims{OrgID: "o", RunID: "r"}, time.Now())
	assert.ErrorIs(t, err, ErrInternalServiceSecretUnset)
	_, err = SignRunAttribution(runAttributionTestSecret, RunAttributionClaims{RunID: "r"}, time.Now())
	assert.ErrorIs(t, err, ErrRunAttributionIncomplete)
	_, err = SignRunAttribution(runAttributionTestSecret, RunAttributionClaims{OrgID: "o"}, time.Now())
	assert.ErrorIs(t, err, ErrRunAttributionIncomplete)
}

// A token signed with another secret does not verify: the gateway can tell a
// forged header from the worker's.
func TestSignRunAttributionWrongSecretDoesNotVerify(t *testing.T) {
	tok, err := SignRunAttribution(runAttributionTestSecret, RunAttributionClaims{OrgID: "o", RunID: "r"}, time.Now())
	require.NoError(t, err)
	_, err = jwt.Parse(tok, func(*jwt.Token) (any, error) { return []byte("some-other-secret"), nil },
		jwt.WithValidMethods([]string{"HS256"}))
	assert.Error(t, err)
}
