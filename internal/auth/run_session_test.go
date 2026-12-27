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
