// Copyright (c) 2025 Reliant Labs
package llm

import (
	"context"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/auth"
)

const runAttributionSecretForTest = "llm-run-attribution-test-secret-0123"

func TestRunAttributionAssertionSignsTheCtxAttribution(t *testing.T) {
	SetRunAttributionSecretForTest(t, runAttributionSecretForTest)
	ctx := WithRunAttribution(context.Background(), auth.RunAttributionClaims{OrgID: "org-1", RunID: "run-1", EndUserID: "eu-1"})

	before := time.Now().Unix()
	tok, ok := RunAttributionAssertion(ctx)
	require.True(t, ok)

	claims := jwt.MapClaims{}
	_, err := jwt.ParseWithClaims(tok, claims, func(*jwt.Token) (any, error) { return []byte(runAttributionSecretForTest), nil },
		jwt.WithValidMethods([]string{"HS256"}), jwt.WithSubject(auth.RunAttributionSubject))
	require.NoError(t, err)
	assert.Equal(t, "org-1", claims["org_id"])
	assert.Equal(t, "run-1", claims["run_id"])
	assert.Equal(t, "eu-1", claims["end_user_id"])
	assert.NotContains(t, claims, "engine_app_id")
	iat, exp := int64(claims["iat"].(float64)), int64(claims["exp"].(float64))
	assert.GreaterOrEqual(t, iat, before)
	assert.Equal(t, int64((5 * time.Minute).Seconds()), exp-iat)
}

func TestRunAttributionAssertionAbsent(t *testing.T) {
	attributed := WithRunAttribution(context.Background(), auth.RunAttributionClaims{OrgID: "org-1", RunID: "run-1"})

	t.Run("no attribution on ctx", func(t *testing.T) {
		SetRunAttributionSecretForTest(t, runAttributionSecretForTest)
		_, ok := RunAttributionAssertion(context.Background())
		assert.False(t, ok)
	})
	t.Run("incomplete attribution attaches nothing", func(t *testing.T) {
		SetRunAttributionSecretForTest(t, runAttributionSecretForTest)
		ctx := WithRunAttribution(context.Background(), auth.RunAttributionClaims{OrgID: "org-1"})
		_, carried := RunAttributionFrom(ctx)
		assert.False(t, carried)
		_, ok := RunAttributionAssertion(ctx)
		assert.False(t, ok)
	})
	t.Run("no secret configured", func(t *testing.T) {
		SetRunAttributionSecretForTest(t, "")
		_, ok := RunAttributionAssertion(attributed)
		assert.False(t, ok)
	})
}
