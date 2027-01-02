// Copyright (c) 2025 Reliant Labs
package auth

import (
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The request hash is a cross-repo contract: control-plane's
// status_notice_run_test.go pins the same two calls to the same two hashes.
func TestStatusNoticeCallSHA256Golden(t *testing.T) {
	str := func(s string) *string { return &s }
	no := false
	for name, tc := range map[string]struct {
		call StatusNoticeCall
		want string
	}{
		"publish, every unset field written": {
			StatusNoticeCall{
				RPC: "/controlplane.v1.StatusService/PublishStatusUpdate", IncidentID: "inc-1",
				ExpectedRevision: 3, UpdateID: "upd-1", GrantID: "grant-1",
			},
			"a9dc0b684cfca51fabfb0a63a61767386f0542c1063bb4703ec782d474afab38",
		},
		"change, with characters Go escapes": {
			StatusNoticeCall{
				RPC: "/controlplane.v1.StatusService/UpdateMaintenance", MaintenanceID: "mnt-1", ExpectedRevision: 2,
				Title: str("DB <move> & café"), StartsAt: str("2027-01-05T10:00:00Z"), EndsAt: str("2027-01-05T11:30:00.5Z"),
				ComponentIDs: []string{"web", "api"}, SilenceAlerts: &no, GrantID: "grant-2",
			},
			"0f1ef230793e9f9ea8134145604c4ef54370e8b91f376eb7020e4f05228dde75",
		},
	} {
		got, err := tc.call.SHA256()
		require.NoError(t, err, name)
		assert.Equal(t, tc.want, got, name)
	}
}

func TestSignStatusNoticeRun(t *testing.T) {
	const secret = "internal-service-secret-for-status-notice-run-tests"
	now := time.Unix(1_800_000_000, 0)
	who := StatusNoticeRunClaims{OrgID: "org-1", UserID: "user-1", ChatID: "chat-1", RunID: "run-1"}
	call := StatusNoticeCall{RPC: "/controlplane.v1.StatusService/CancelMaintenance", MaintenanceID: "mnt-1", ExpectedRevision: 2, GrantID: "grant-1"}

	statement, err := SignStatusNoticeRun(secret, who, call, now)
	require.NoError(t, err)
	claims := jwt.MapClaims{}
	_, err = jwt.ParseWithClaims(statement, claims, func(*jwt.Token) (any, error) { return []byte(secret), nil },
		jwt.WithValidMethods([]string{jwt.SigningMethodHS256.Alg()}), jwt.WithTimeFunc(func() time.Time { return now }))
	require.NoError(t, err)
	hash, err := call.SHA256()
	require.NoError(t, err)
	assert.Equal(t, jwt.MapClaims{
		"sub": "status-notice-run", "org_id": "org-1", "user_id": "user-1", "chat_id": "chat-1", "run_id": "run-1",
		"request_sha256": hash, "iat": float64(now.Unix()), "exp": float64(now.Add(time.Minute).Unix()),
	}, claims)

	_, err = SignStatusNoticeRun("", who, call, now)
	assert.ErrorIs(t, err, ErrInternalServiceSecretUnset)
	for _, drop := range []func(c *StatusNoticeRunClaims){
		func(c *StatusNoticeRunClaims) { c.OrgID = "" },
		func(c *StatusNoticeRunClaims) { c.UserID = "" },
		func(c *StatusNoticeRunClaims) { c.ChatID = "" },
		func(c *StatusNoticeRunClaims) { c.RunID = "" },
	} {
		partial := who
		drop(&partial)
		_, err := SignStatusNoticeRun(secret, partial, call, now)
		assert.ErrorIs(t, err, ErrStatusNoticeRunIncomplete)
	}
}
