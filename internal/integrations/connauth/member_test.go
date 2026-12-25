// Copyright (c) 2026 Reliant Labs

package connauth_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/connections"
	"github.com/reliant-labs/reliant/internal/integrations/connauth"
	"github.com/reliant-labs/reliant/internal/integrations/httpaction"
)

// NewMemberSource is a person's own act outside any run: their own
// connection or their org's, writes included, never a daemon-placed action.
func TestMemberSourceUsesTheMembersOrgConnectionAndAllowsWrites(t *testing.T) {
	e := newEnv(t)
	orgConn := e.orgGitHubConnection(orgA, orgAKey)
	ctx := authz.WithMembership(context.Background(), members{"alice@" + orgA: true})
	write := githubSpec(t)
	write.ConnectionID, write.Mutates = orgConn, true

	cred, err := connauth.NewMemberSource(e.resolver, "alice", orgA).Credential(ctx, write)
	require.NoError(t, err)
	assert.Equal(t, orgConn, cred.ConnectionID())

	for name, src := range map[string]httpaction.CredentialSource{
		"a non-member":            connauth.NewMemberSource(e.resolver, "mallory", orgA),
		"a member in another org": connauth.NewMemberSource(e.resolver, "alice", orgB),
		"no org":                  connauth.NewMemberSource(e.resolver, "alice", ""),
	} {
		_, err := src.Credential(ctx, write)
		require.Error(t, err, name)
		assert.Equal(t, httpaction.CodeFailedPrecondition, credErr(t, err).Code, name)
	}

	daemon := write
	daemon.ServerPlaced = false
	_, err = connauth.NewMemberSource(e.resolver, "alice", orgA).Credential(ctx, daemon)
	assert.ErrorIs(t, err, connections.ErrDaemonPlacement)
}

// NewMemberReads resolves what NewMemberSource does, for reads only.
func TestMemberReadsUseTheMembersOrgConnectionAndRefuseWrites(t *testing.T) {
	e := newEnv(t)
	ctx := authz.WithMembership(context.Background(), members{"alice@" + orgA: true})
	read := githubSpec(t)
	read.ConnectionID = e.orgGitHubConnection(orgA, orgAKey)

	cred, err := connauth.NewMemberReads(e.resolver, "alice", orgA).Credential(ctx, read)
	require.NoError(t, err)
	assert.Equal(t, read.ConnectionID, cred.ConnectionID())

	_, err = connauth.NewMemberReads(e.resolver, "mallory", orgA).Credential(ctx, read)
	require.Error(t, err)
	assert.Equal(t, httpaction.CodeFailedPrecondition, credErr(t, err).Code, "a non-member")

	unnamed := read
	unnamed.ConnectionID = ""
	_, err = connauth.NewMemberReads(e.resolver, "alice", orgA).Credential(ctx, unnamed)
	require.Error(t, err, "an org's connection is used only by naming it")

	write := read
	write.Mutates = true
	_, err = connauth.NewMemberReads(e.resolver, "alice", orgA).Credential(ctx, write)
	require.Error(t, err)
	assert.Equal(t, httpaction.CodeInvalidArgument, credErr(t, err).Code)
}
