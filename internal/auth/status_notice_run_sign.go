// Copyright (c) 2025 Reliant Labs
package auth

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

// The status notice run statement (SENDER side).
//
// An agent's call that publishes, hides, cancels or changes a status notice is
// made with the person's own token, on a grant the person gave. Beside it
// Reliant's server sends this statement of the chat and run the call comes
// from: an HS256 JWT over INTERNAL_SERVICE_SECRET, which only Reliant's
// server-side processes hold. It also names the exact request it is for.
//
// The wire shape is a cross-repo contract: control-plane's
// internal/auth/status_notice_run.go verifies it claim for claim, and builds
// the same request hash.
const (
	// StatusNoticeRunHeader carries the statement.
	StatusNoticeRunHeader = "X-Reliant-Status-Notice-Run"
	// StatusNoticeRunSubject is the statement's sub claim.
	StatusNoticeRunSubject = "status-notice-run"
	// StatusNoticeRunTTL is exp - iat, the most control-plane accepts. One is
	// minted per call.
	StatusNoticeRunTTL = time.Minute
)

const statusNoticeRequestVersion = "status_notice_request:v1\n"

// StatusNoticeCall is one request of a rpc that takes a grant, in the form the
// statement is over: every field, in this order, whatever the rpc takes.
// Nothing is trimmed or sorted. Times are RFC 3339 in UTC
// (time.RFC3339Nano), nil when unset.
type StatusNoticeCall struct {
	RPC              string   `json:"rpc"`
	IncidentID       string   `json:"incident_id"`
	MaintenanceID    string   `json:"maintenance_id"`
	ExpectedRevision int64    `json:"expected_revision"`
	UpdateID         string   `json:"update_id"`
	Body             *string  `json:"body"`
	Reason           string   `json:"reason"`
	Title            *string  `json:"title"`
	StartsAt         *string  `json:"starts_at"`
	EndsAt           *string  `json:"ends_at"`
	EndNow           bool     `json:"end_now"`
	ComponentIDs     []string `json:"component_ids"`
	SilenceAlerts    *bool    `json:"silence_alerts"`
	GrantID          string   `json:"grant_id"`
}

// SHA256 is the request_sha256 claim of c.
func (c StatusNoticeCall) SHA256() (string, error) {
	if c.ComponentIDs == nil {
		c.ComponentIDs = []string{}
	}
	body, err := json.Marshal(c)
	if err != nil {
		return "", fmt.Errorf("encoding a status notice call: %w", err)
	}
	sum := sha256.Sum256(append([]byte(statusNoticeRequestVersion), body...))
	return hex.EncodeToString(sum[:]), nil
}

// StatusNoticeRunClaims is which person, chat and run a call comes from. All
// are required. ChatID and RunID are the server's own record of the run it is
// executing, never a caller's or a model's word.
type StatusNoticeRunClaims struct {
	// OrgID is the environment's org.
	OrgID string
	// UserID is the chat's owner, whose grant the call uses.
	UserID string
	ChatID string
	// RunID is the root run's id.
	RunID string
}

// ErrStatusNoticeRunIncomplete is returned when signing without all of the
// claims.
var ErrStatusNoticeRunIncomplete = errors.New("status notice run: org_id, user_id, chat_id and run_id are required")

// SignStatusNoticeRun mints the statement for call, made by c, issued at now,
// with secret (INTERNAL_SERVICE_SECRET).
func SignStatusNoticeRun(secret string, c StatusNoticeRunClaims, call StatusNoticeCall, now time.Time) (string, error) {
	if secret == "" {
		return "", ErrInternalServiceSecretUnset
	}
	if c.OrgID == "" || c.UserID == "" || c.ChatID == "" || c.RunID == "" {
		return "", ErrStatusNoticeRunIncomplete
	}
	hash, err := call.SHA256()
	if err != nil {
		return "", err
	}
	signed, err := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{
		"sub":            StatusNoticeRunSubject,
		"org_id":         c.OrgID,
		"user_id":        c.UserID,
		"chat_id":        c.ChatID,
		"run_id":         c.RunID,
		"request_sha256": hash,
		"iat":            now.Unix(),
		"exp":            now.Add(StatusNoticeRunTTL).Unix(),
	}).SignedString([]byte(secret))
	if err != nil {
		return "", fmt.Errorf("signing status notice run statement: %w", err)
	}
	return signed, nil
}
