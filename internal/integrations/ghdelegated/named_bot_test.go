// Copyright (c) 2025 Reliant Labs

package ghdelegated

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/integrations/connauth"
	"github.com/reliant-labs/reliant/internal/integrations/httpaction"
)

var _ connauth.BotConnectionBroker = (*broker)(nil)

// namedBotReq is botReq for a call whose node names the App's bot as its
// GitHub connection ({github: controlplane:github-app}).
func namedBotReq(t *testing.T, runID, action string, mutates bool, params map[string]any) httpaction.CredentialRequest {
	req := botReq(t, runID, action, mutates, params)
	req.ConnectionID = BotConnectionID
	return req
}

// A node that names the bot reads as the bot: the token is minted for the run's
// owner, for exactly the one repository the call names, and every permission
// it asks for is read. The owner's own token is never fetched.
func TestNamedBot_ReadsAsTheBotWithReadOnlyPermissions(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.githubPAT("idp|alice") // the owner's own connection must not win
	inst := &fakeInstallations{}
	src := e.botSource(APIHost, inst)

	cases := map[string]struct {
		action string
		want   map[string]string
	}{
		"a pull request":          {"pr.get", map[string]string{"contents": "read", "pull_requests": "read", "issues": "read"}},
		"a file":                  {"repo.get_content", map[string]string{"contents": "read", "pull_requests": "read", "issues": "read"}},
		"a comparison":            {"compare", map[string]string{"contents": "read", "pull_requests": "read", "issues": "read"}},
		"check runs, checks only": {"check_run.list", map[string]string{"checks": "read"}},
	}
	for name, tc := range cases {
		inst.asked = nil
		cred, err := src.Credential(context.Background(), namedBotReq(t, e.newRun("idp|alice"), tc.action, false, repoParams))
		require.NoError(t, err, name)
		assert.Equal(t, BotConnectionID, cred.ConnectionID(), name)
		require.Len(t, inst.asked, 1, name)
		got := inst.asked[0]
		assert.Equal(t, "idp|alice", got.ExternalUserID, name)
		assert.Equal(t, "acme/widgets", got.Owner+"/"+got.Repo, name)
		assert.Equal(t, tc.want, got.Permissions, name)
		for area, level := range got.Permissions {
			assert.Equal(t, "read", level, "%s: a read never mints %s at %s", name, area, level)
		}
		scoped, ok := cred.(httpaction.RepositoryScoped)
		require.True(t, ok, name)
		owner, repo := scoped.ScopedRepository()
		assert.Equal(t, "acme/widgets", owner+"/"+repo, name)
		assert.Equal(t, "Bearer ghs_bot_token_5d8e", applied(t, cred, "https://api.github.com/repos/acme/widgets/pulls/7"), name)
	}
	assert.Empty(t, e.cp.asked, "the owner's own token is never fetched for a read the bot makes")
}

// Naming the bot never makes a run act as it: in a run whose activation acts
// as its owner the call is refused, and neither the owner's token nor a bot
// token is had for it.
func TestNamedBot_RunActingAsItsOwnerIsRefused(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.githubPAT("idp|alice")
	inst := &fakeInstallations{}
	for _, mutates := range []bool{false, true} {
		req := namedBotReq(t, e.newRun("idp|alice"), "issue.get", mutates, repoParams)
		req.ActingIdentity = ""
		cred, err := e.botSource(APIHost, inst).Credential(context.Background(), req)
		requireBotRefusal(t, cred, err, httpaction.CodeFailedPrecondition)
		assert.Contains(t, err.Error(), "acts as its owner")
	}
	assert.Empty(t, inst.asked, "nothing minted")
	assert.Empty(t, e.cp.asked, "the owner's token is never used instead")
}

// A read that names no repository has nothing to scope the bot's token to: it
// is refused, never widened to every repository the App can reach. So is a read
// the bot's token cannot make.
func TestNamedBot_ReadsTheBotCannotScopeAreRefused(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	inst := &fakeInstallations{}
	src := e.botSource(APIHost, inst)
	for action, tc := range map[string]struct {
		params map[string]any
		code   string
		text   string
	}{
		"issue.search":                       {map[string]any{"q": "repo:acme/widgets is:open"}, httpaction.CodeInvalidArgument, "scoped to one repository"},
		"code.search":                        {map[string]any{"q": "Footer repo:acme/widgets"}, httpaction.CodeInvalidArgument, "scoped to one repository"},
		"user.get":                           {map[string]any{}, httpaction.CodeInvalidArgument, "scoped to one repository"},
		"app.installation_repositories.list": {map[string]any{"owner": "acme"}, httpaction.CodeInvalidArgument, "scoped to one repository"},
		"commit.statuses":                    {repoParams, httpaction.CodeFailedPrecondition, "cannot read commit statuses"},
	} {
		cred, err := src.Credential(context.Background(), namedBotReq(t, e.newRun("idp|alice"), action, false, tc.params))
		requireBotRefusal(t, cred, err, tc.code)
		assert.Contains(t, err.Error(), tc.text, action)
	}
	assert.Empty(t, inst.asked, "nothing minted")
	assert.Empty(t, e.cp.asked, "the owner's token is never used instead")
}

// A write through the named bot is the acting path's write: the action's own
// write permissions, not the "a write cannot name a saved connection" refusal.
func TestNamedBot_WritesAsTheBot(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	inst := &fakeInstallations{}
	cred, err := e.botSource(APIHost, inst).Credential(context.Background(),
		namedBotReq(t, e.newRun("idp|alice"), "pr.review.create", true, repoParams))
	require.NoError(t, err)
	assert.Equal(t, BotConnectionID, cred.ConnectionID())
	require.Len(t, inst.asked, 1)
	assert.Equal(t, map[string]string{"pull_requests": "write"}, inst.asked[0].Permissions)
	assert.Empty(t, e.cp.asked)
}

// The read table: never write, checks alone for check runs, the default three
// otherwise, and a refusal for what the bot cannot read. DB-free, so the -short
// tier pins it.
func TestReadPermissionsAreReadOnly(t *testing.T) {
	for _, action := range []string{"pr.get", "pr.list_files", "repo.get_content", "repo.get_tree", "issue.comment.list", "branch.rules", "labels.list"} {
		perms, err := readPermissionsFor(action)
		require.NoError(t, err, action)
		assert.Equal(t, map[string]string{"contents": "read", "pull_requests": "read", "issues": "read"}, perms, action)
	}
	perms, err := readPermissionsFor("check_run.list")
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"checks": "read"}, perms)
	_, err = readPermissionsFor("commit.statuses")
	require.Error(t, err)

	b := &broker{}
	assert.True(t, b.OwnsBotConnectionID(BotConnectionID))
	for _, id := range []string{"", ConnectionID, OrgAppConnectionID(42), BotConnectionID + ":", "controlplane:github-app2"} {
		assert.False(t, b.OwnsBotConnectionID(id), id)
	}
}
