package auth

import (
	"context"
	"encoding/base64"
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func runSessionJWT(sub string, exp time.Time) string {
	return "h." + base64.RawURLEncoding.EncodeToString([]byte(fmt.Sprintf(`{"sub":%q,"exp":%d}`, sub, exp.Unix()))) + ".s"
}

// A context held to a run's own session answers with that session alone, for
// its owner alone, while it lasts; OwnerSession, which another run's message
// and a resume carry, follows it.
func TestRunSessionIsTheOnlyOneItsContextReads(t *testing.T) {
	owner, other := uuid.NewString(), uuid.NewString()
	hour := time.Now().Add(time.Hour)
	for _, user := range []string{owner, other} {
		SetUserJWT(user, runSessionJWT(user, hour))
		t.Cleanup(func() { SetUserJWT(user, "") })
	}
	own := runSessionJWT(owner, hour.Add(time.Minute))
	for name, tc := range map[string]struct{ token, want string }{
		"none":            {"", ""},
		"its own":         {own, own},
		"expired":         {runSessionJWT(owner, time.Now().Add(-time.Minute)), ""},
		"somebody else's": {runSessionJWT(other, hour), ""},
	} {
		t.Run(name, func(t *testing.T) {
			ctx := WithRunSession(context.WithValue(context.Background(), UserIDContextKey, owner), owner, tc.token)
			require.True(t, HasRunSession(ctx))
			got, ok := SessionFor(ctx, owner)
			require.Equal(t, tc.want, got)
			require.Equal(t, tc.want != "", ok)
			require.Equal(t, tc.want, OwnerSession(ctx, owner))
			_, ok = SessionFor(ctx, other)
			require.False(t, ok, "never another user's")
		})
	}
	require.False(t, HasRunSession(context.Background()))
	got, _ := SessionFor(context.Background(), owner)
	require.Equal(t, runSessionJWT(owner, hour), got)
}

// In a chat nobody attends only its owner, signed in as a person, hands a run
// the session this process holds; in one a person attends every caller goes on
// with what its context reads.
func TestWithHandedSession(t *testing.T) {
	owner, member := uuid.NewString(), uuid.NewString()
	SetUserJWT(owner, "held")
	t.Cleanup(func() { SetUserJWT(owner, "") })
	as := func(user string, c Credential) context.Context {
		return WithCredential(context.WithValue(context.Background(), UserIDContextKey, user), c)
	}
	for name, tc := range map[string]struct {
		ctx   context.Context
		hands bool
	}{
		"the owner in the app":         {as(owner, CredentialSession), true},
		"the owner in the browser":     {as(owner, CredentialBrowserSession), true},
		"the owner of a self-host":     {as(owner, CredentialSharedKey), true},
		"the CLI login or a token":     {as(owner, CredentialAccessToken), false},
		"an OAuth client":              {as(owner, CredentialOAuthClient), false},
		"a service account's token":    {as(owner, CredentialIdentityToken), false},
		"another run, with no request": {as(owner, CredentialUnknown), false},
		"a member of the chat":         {as(member, CredentialSession), false},
		"no caller":                    {context.Background(), false},
	} {
		t.Run(name, func(t *testing.T) {
			ctx, none := WithHandedSession(tc.ctx, owner, true)
			require.Equal(t, !tc.hands, none)
			session, ok := SessionFor(ctx, owner)
			require.Equal(t, tc.hands, ok)
			require.Equal(t, map[bool]string{true: "held"}[tc.hands], session)

			ctx, none = WithHandedSession(tc.ctx, owner, false)
			require.False(t, none)
			session, _ = SessionFor(ctx, owner)
			require.Equal(t, "held", session, "a person's chat")
		})
	}
	_, none := WithHandedSession(as("", CredentialSession), "", true)
	require.True(t, none, "a chat without an owner has nobody to hand it one")
}
