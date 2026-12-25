// Copyright (c) 2026 Reliant Labs

package app

import (
	"context"
	"errors"
	"testing"

	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/errreason"
	"github.com/reliant-labs/reliant/internal/featuregate"
)

// RequireEngine is the Engine switch the engine handlers other than
// engine_run ask: on only for a granted org, and closed on everything else.
func TestEngineGateRequireEngine(t *testing.T) {
	gate := &EngineGate{&featuregate.MockGate{AllowedFunc: func(_ context.Context, f featuregate.Feature, user, org string) (bool, error) {
		if org == "broken" {
			return false, errors.New("control plane down")
		}
		return f == featuregate.Engine && user == "svc-acme" && org == "acme", nil
	}}}
	ctx := auth.WithUser(context.Background(), "svc-acme", "authenticated", "")

	require.NoError(t, gate.RequireEngine(ctx, "acme"))
	for name, tc := range map[string]struct {
		ctx context.Context
		org string
	}{
		"another org":  {ctx, "globex"},
		"no org":       {ctx, ""},
		"no caller":    {context.Background(), "acme"},
		"another user": {auth.WithUser(context.Background(), "someone", "authenticated", ""), "acme"},
	} {
		err := gate.RequireEngine(tc.ctx, tc.org)
		reason, _ := svcerr.ReasonOf(err)
		require.Equal(t, errreason.EngineNotEnabled, reason, "%s: %v", name, err)
	}
	require.Equal(t, svcerr.Code(svcerr.Unavailable("")), svcerr.Code(gate.RequireEngine(ctx, "broken")))

	var unset *EngineGate
	reason, _ := svcerr.ReasonOf(unset.RequireEngine(ctx, "acme"))
	require.Equal(t, errreason.EngineNotEnabled, reason)
}

// An end-user session token acts as its app's service account: the gate asks
// about the app's membership with the end-user binding left out (authz
// refuses every org decision under it), so a session reaches Engine in the
// app's org. The binding is back for every row decision after the gate.
func TestEngineGateAnswersForTheAppUnderAnEndUserSession(t *testing.T) {
	var sawBinding bool
	gate := &EngineGate{&featuregate.MockGate{AllowedFunc: func(ctx context.Context, _ featuregate.Feature, user, org string) (bool, error) {
		sawBinding = authz.OrgMemberDenial(ctx, user, org) != nil
		return user == "svc-acme" && org == "acme", nil
	}}}
	// Everyone is a member, so the only refusal left is the binding's.
	ctx := authz.WithMembership(auth.WithUser(context.Background(), "svc-acme", "authenticated", ""), allMembers{})
	require.NoError(t, authz.OrgMemberDenial(ctx, "svc-acme", "acme"))
	ctx = authz.WithEndUser(ctx, "eu-a")

	require.NoError(t, gate.RequireEngine(ctx, "acme"))
	require.False(t, sawBinding, "the gate's membership question is the app's, without the binding")
	require.Error(t, authz.OrgMemberDenial(ctx, "svc-acme", "acme"), "the caller's context keeps it")
	reason, _ := svcerr.ReasonOf(gate.RequireEngine(ctx, "globex"))
	require.Equal(t, errreason.EngineNotEnabled, reason)
}

type allMembers struct{}

func (allMembers) IsMember(context.Context, string, string) (bool, bool, error) {
	return true, true, nil
}
