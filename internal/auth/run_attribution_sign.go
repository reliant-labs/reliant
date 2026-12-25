// Copyright (c) 2025 Reliant Labs
package auth

import (
	"errors"
	"fmt"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

// Run attribution (SENDER side).
//
// The worker tells control-plane's LLM gateway which run a model call belongs
// to, so the gateway stamps the call's charge with it (the wallet ledger's
// run_id, end_user_id and engine_app_id). The call's bearer is the user's
// rlat_ key, which any holder could present with any header, so the
// attribution travels as an assertion only the worker can sign: an HS256 JWT
// over the shared INTERNAL_SERVICE_SECRET. The gateway verifies the
// signature, exp and sub, and trusts it only when org_id is the
// authenticated key's org; anything else it ignores, never failing the call.
//
// The names below are a cross-repo contract: control-plane's verifier
// matches them claim for claim.
const (
	// RunAttributionHeader carries the assertion. Only the Reliant gateway
	// driver sends it; a third-party provider never receives it.
	RunAttributionHeader = "X-Reliant-Run-Attribution"
	// RunAttributionSubject is the assertion's sub claim.
	RunAttributionSubject = "run-attribution"
	// RunAttributionTTL is exp - iat. One is minted per request, and the
	// gateway checks it when the request starts.
	RunAttributionTTL = 5 * time.Minute
)

// The assertion's attribution claims.
const (
	RunAttributionClaimOrgID       = "org_id"
	RunAttributionClaimRunID       = "run_id"
	RunAttributionClaimEndUserID   = "end_user_id"
	RunAttributionClaimEngineAppID = "engine_app_id"
)

// RunAttributionClaims is who a model call's charge belongs to.
type RunAttributionClaims struct {
	// OrgID is the org the run bills to. Required.
	OrgID string
	// RunID is the root run's id (its workflows row id). Required.
	RunID string
	// EndUserID is the Engine end user the run is for; "" for none, and then
	// the claim is omitted.
	EndUserID string
	// EngineAppID is the Engine app that started the run; "" for none, and
	// then the claim is omitted.
	EngineAppID string
}

// Complete reports whether c names both an org and a run, without which
// there is nothing to attribute.
func (c RunAttributionClaims) Complete() bool {
	return c.OrgID != "" && c.RunID != ""
}

// ErrRunAttributionIncomplete is returned when signing claims without an org
// or a run.
var ErrRunAttributionIncomplete = errors.New("run attribution: org_id and run_id are required")

// SignRunAttribution mints the run-attribution assertion for c, issued at
// now, with secret (INTERNAL_SERVICE_SECRET).
func SignRunAttribution(secret string, c RunAttributionClaims, now time.Time) (string, error) {
	if secret == "" {
		return "", ErrInternalServiceSecretUnset
	}
	if !c.Complete() {
		return "", ErrRunAttributionIncomplete
	}
	claims := jwt.MapClaims{
		"sub":                    RunAttributionSubject,
		RunAttributionClaimOrgID: c.OrgID,
		RunAttributionClaimRunID: c.RunID,
		"iat":                    now.Unix(),
		"exp":                    now.Add(RunAttributionTTL).Unix(),
	}
	if c.EndUserID != "" {
		claims[RunAttributionClaimEndUserID] = c.EndUserID
	}
	if c.EngineAppID != "" {
		claims[RunAttributionClaimEngineAppID] = c.EngineAppID
	}
	signed, err := jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString([]byte(secret))
	if err != nil {
		return "", fmt.Errorf("signing run attribution: %w", err)
	}
	return signed, nil
}
