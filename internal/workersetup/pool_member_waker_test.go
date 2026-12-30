// Copyright (c) 2026 Reliant Labs
package workersetup

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/automationcred"
	"github.com/reliant-labs/reliant/internal/toolexec"
)

type storedWakeToken string

func (s storedWakeToken) GetAutomationToken(context.Context, string, string) (string, error) {
	return string(s), nil
}

type bearerWaker struct {
	creds automationcred.Service
	used  []string
}

func (w *bearerWaker) WakeForRun(ctx context.Context, userID string, sel *toolexec.DaemonSelector) (toolexec.WakeResult, error) {
	bearer, err := w.creds.BearerFor(ctx, userID, sel.ID)
	w.used = append(w.used, bearer)
	return toolexec.WakeResult{}, err
}

// A placement wakes the member with the token made for it, whatever session of
// its owner another run left in this process.
func TestPoolMemberIsWokenWithItsStoredToken(t *testing.T) {
	user := uuid.NewString()
	auth.SetUserJWT(user, "left-by-another-run")
	t.Cleanup(func() { auth.SetUserJWT(user, "") })
	for _, stored := range []string{"stored", ""} {
		w := &bearerWaker{creds: automationcred.New(automationcred.Deps{Keys: storedWakeToken(stored)})}
		require.NoError(t, poolMemberWaker{w: w}.WakeMember(context.Background(), user, "d1"))
		require.Equal(t, []string{stored}, w.used)
	}
}
