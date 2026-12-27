// Copyright (c) 2026 Reliant Labs
package runs

import (
	"context"
	"encoding/base64"
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/auth"
)

// The chat owner pressing Resume hands the run their current sign-in on the
// resume signal; another person's resume, or one with no caller (a machine
// reconnecting), hands it nothing.
func TestResume_HandsTheRunOnlyTheOwnersSession(t *testing.T) {
	owner, member := "owner-"+uuid.NewString(), "member-"+uuid.NewString()
	enc := base64.RawURLEncoding.EncodeToString
	ownerJWT := enc([]byte(`{"alg":"none"}`)) + "." + enc([]byte(fmt.Sprintf(`{"sub":%q,"exp":%d}`, owner, time.Now().Add(time.Hour).Unix()))) + ".sig"
	auth.SetUserJWT(owner, ownerJWT)
	auth.SetUserJWT(member, "member-session")

	repo, _, pause, svc := fixture(t)
	repo.chat.UserID = owner
	as := func(user string) context.Context { return auth.WithUser(context.Background(), user, "user", "") }

	for _, ctx := range []context.Context{as(owner), as(member), context.Background()} {
		_, err := svc.Resume(ctx, "chat-1", nil)
		require.NoError(t, err)
	}
	for _, ctx := range []context.Context{as(owner), context.Background()} {
		_, err := svc.ResumeInterrupted(ctx, "chat-1", nil)
		require.NoError(t, err)
	}

	assert.Equal(t, []string{ownerJWT, "", "", ownerJWT, ""}, pause.resumeSessions)
}
