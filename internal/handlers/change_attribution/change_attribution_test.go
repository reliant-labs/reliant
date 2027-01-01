package change_attribution_test

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/config"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/handlers/change_attribution"
	"github.com/reliant-labs/reliant/internal/integrations/ghaccess"
	"github.com/reliant-labs/reliant/internal/store"
)

// These tests run the service over a real database: which links exist and what
// they cost is the store's, who may see them is the handler's.

const (
	org      = "acme"
	otherOrg = "globex"

	owner    = "olga" // made the chats
	teammate = "tom"  // a member of acme
	billing  = "bea"  // a member of acme holding billing:read
	outsider = "nick" // a member of globex only, holding billing:read there

	repoName = "Acme/Widgets"
	repoID   = "4242"
	install  = "777"

	ownerGitHubID = "9001"
	otherGitHubID = "9002"

	usd = int64(1_000_000_000)
)

// members is control-plane's answer: who is in which org, holding what.
type members struct{}

func (members) IsMember(_ context.Context, userID, orgID string) (bool, bool, error) {
	if orgID == otherOrg {
		return userID == outsider, true, nil
	}
	return orgID == org && userID != outsider, true, nil
}

func (m members) ScopesFresh(ctx context.Context, userID, orgID string) ([]string, bool, error) {
	member, _, _ := m.IsMember(ctx, userID, orgID)
	if userID == billing || userID == outsider {
		return []string{"billing:read"}, member, nil
	}
	return []string{"deploy:read"}, member, nil
}

// gitHub is what each person's own GitHub account can access now.
type gitHub struct {
	mu     sync.Mutex
	access map[string][]core.IntegrationAccessGrant
	err    error
	calls  int
	// hold, when set, keeps a check from answering until it is closed.
	hold chan struct{}
}

func (g *gitHub) ReadAccess(_ context.Context, userID string) ([]core.IntegrationAccessGrant, error) {
	g.mu.Lock()
	g.calls++
	hold, grants, err := g.hold, g.access[userID], g.err
	g.mu.Unlock()
	if hold != nil {
		<-hold
	}
	return grants, err
}

func (g *gitHub) set(access map[string][]core.IntegrationAccessGrant, err error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.access, g.err = access, err
}

func (g *gitHub) asked() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.calls
}

var widgets = []core.IntegrationAccessGrant{{AccountKey: install, ResourceKey: repoID, ResourceLabel: repoName}}

type env struct {
	t      *testing.T
	repo   *db.TestDB
	github *gitHub
	svc    *change_attribution.Service
	seq    int

	mu  sync.Mutex
	now time.Time
}

// newEnv is acme's project, and a GitHub where everyone can access Widgets.
func newEnv(t *testing.T) *env {
	t.Helper()
	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)
	e := &env{t: t, repo: repo, now: time.Now().UTC().Truncate(time.Second), github: &gitHub{access: map[string][]core.IntegrationAccessGrant{
		owner: widgets, teammate: widgets, billing: widgets, outsider: widgets,
	}}}
	e.svc = e.service(e.github)
	e.exec(`INSERT INTO projects (id, name, path, user_id, created_at, updated_at, last_active, org_id)
		VALUES ('p', 'p', '/srv/p', ?, now(), now(), now(), ?)`, owner, org)
	return e
}

func (e *env) service(gh change_attribution.GitHub) *change_attribution.Service {
	e.t.Helper()
	svc, err := change_attribution.New(change_attribution.Deps{
		Logger:  testkit.DiscardLogger(),
		Config:  &config.Config{},
		Changes: store.NewChangeAttributionExtStore(e.repo.ORM()),
		Grants:  store.NewPipelineStatusExtStore(e.repo.ORM()),
		GitHub:  gh,
		Now:     e.clock,
	})
	require.NoError(e.t, err)
	return svc
}

func (e *env) clock() time.Time {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.now
}

func (e *env) pass(d time.Duration) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.now = e.now.Add(d)
}

func (e *env) exec(query string, args ...any) {
	e.t.Helper()
	_, err := e.repo.ORM().Bun().NewRaw(query, args...).Exec(context.Background())
	require.NoError(e.t, err, query)
}

// chat is owner's chat of orgID ("" for a personal one), running workflow.
func (e *env) chat(id, orgID, workflow string) {
	e.t.Helper()
	e.exec(`INSERT INTO chats (id, title, project_id, user_id, workflow_name, created_at, updated_at, last_active, org_id)
		VALUES (?0, ?0, 'p', ?1, ?2, ?3, ?3, ?3, NULLIF(?4, ''))`, id, owner, workflow, e.clock().Add(-time.Hour), orgID)
}

func (e *env) run(id, parent, chat, workflow string) {
	e.t.Helper()
	e.exec(`INSERT INTO workflows (id, parent_id, chat_id, workflow_name, thread, created_at)
		VALUES (?0, NULLIF(?1, ''), ?2, ?3, ?0, now())`, id, parent, chat, workflow)
}

func (e *env) link(chat, run string, number int, source string) {
	e.t.Helper()
	e.seq++
	e.exec(`INSERT INTO chat_pr_links (id, chat_id, user_id, project_id, run_id, provider, repository, pr_number, source, created_at, updated_at)
		VALUES (?0, ?1, ?2, 'p', NULLIF(?3, ''), 'github', 'acme/widgets', ?4, ?5, ?6, ?6)`,
		fmt.Sprintf("link-%d", e.seq), chat, owner, run, number, source, e.clock().Add(time.Duration(e.seq)*time.Millisecond))
}

// record is GitHub's own account of who opened #number.
func (e *env) record(number int, authorID, authorLogin string) {
	e.t.Helper()
	e.exec(`INSERT INTO pr_records (id, provider, account_key, repository_id, repository, number, state, author_id, author_login, snapshot_at, observed_at)
		VALUES (?0, 'github', ?1, ?2, ?3, ?4, 'merged', ?5, ?6, now(), now())`,
		fmt.Sprintf("rec-%d", number), install, repoID, repoName, number, authorID, authorLogin)
}

// grant stores user's GitHub access as a trigger's refresh at at leaves it.
func (e *env) grant(user, githubID string, at time.Time) {
	e.t.Helper()
	require.NoError(e.t, store.ReplaceIntegrationAccess(context.Background(), e.repo.ORM(), user, "github", githubID, at, widgets))
}

// call is one model call.
type call struct {
	chat, run, model, by, funding, payer, purpose, basis string
	nanos                                                int64
}

func (e *env) call(c call) {
	e.t.Helper()
	e.seq++
	or := func(v, def string) string {
		if v == "" {
			return def
		}
		return v
	}
	basis := or(c.basis, "reported")
	var nanos *int64
	if basis != "unpriced" {
		nanos = &c.nanos
	}
	e.exec(`INSERT INTO llm_call_usage (id, user_id, chat_id, workflow_id, provider, model, auth_mode, purpose, outcome, attempt,
			funding, funding_org_id, cost_usd_nanos, cost_basis)
		VALUES (?, ?, ?, NULLIF(?, ''), 'anthropic', ?, 'managed', ?, 'success', 1, ?, NULLIF(?, ''), ?, ?)`,
		fmt.Sprintf("call-%d", e.seq), or(c.by, owner), c.chat, c.run, or(c.model, "claude"), or(c.purpose, "chat"),
		or(c.funding, "personal"), c.payer, nanos, basis)
}

// as is user's request through credential c, as the API server's chain leaves
// it.
func as(user string, c auth.Credential) context.Context {
	return auth.WithCredential(personIn(user, members{}), c)
}

func person(user string) context.Context { return personIn(user, members{}) }

// personIn is person asking membership m.
func personIn(user string, m authz.Membership) context.Context {
	ctx := context.WithValue(context.Background(), auth.UserIDContextKey, user)
	return auth.WithCredential(authz.WithMembership(ctx, m), auth.CredentialSession)
}

func ask(ctx context.Context, svc *change_attribution.Service, orgID string, numbers ...int32) (*pb.ListChangeContributionsResponse, error) {
	req := &pb.ListChangeContributionsRequest{Repository: repoName, PullRequestNumbers: numbers}
	if orgID != "" {
		req.OrgId = &orgID
	}
	resp, err := svc.ListChangeContributions(ctx, connect.NewRequest(req))
	if err != nil {
		return nil, err
	}
	return resp.Msg, nil
}

func (e *env) ask(ctx context.Context, orgID string, numbers ...int32) *pb.ListChangeContributionsResponse {
	e.t.Helper()
	resp, err := ask(ctx, e.svc, orgID, numbers...)
	require.NoError(e.t, err)
	return resp
}

// one is the only contribution of an answer.
func one(t *testing.T, resp *pb.ListChangeContributionsResponse) *pb.ChangeContribution {
	t.Helper()
	require.Len(t, resp.GetContributions(), 1)
	return resp.GetContributions()[0]
}

// The access table of change_attribution.proto, each row as its reader.
func TestWhoSeesWhat(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.chat("c1", org, "builtin://fix-bug")
	e.run("r1", "", "c1", ".reliant/workflows/fix-bug.yaml")
	e.link("c1", "r1", 7, core.ChatPRLinkIntegration)
	// Four dollars from the org's wallet, one from olga's own account.
	e.call(call{chat: "c1", run: "r1", funding: "org_wallet", payer: org, nanos: 4 * usd})
	e.call(call{chat: "c1", run: "r1", nanos: usd})

	t.Run("the owner sees everything", func(t *testing.T) {
		c := one(t, e.ask(person(owner), org, 7))
		assert.Equal(t, "c1", c.GetChatId())
		assert.Equal(t, "fix-bug", c.GetWorkflow())
		assert.Equal(t, []string{"claude"}, c.GetModels())
		assert.Equal(t, 5*usd, c.GetCost().GetUsdNanos())
		assert.False(t, c.GetCost().GetOrgPaidOnly())
		assert.False(t, c.GetUnconfirmed())
	})
	t.Run("the owner needs no organization, GitHub or app session for their own", func(t *testing.T) {
		resp := e.ask(as(owner, auth.CredentialAccessToken), "", 7)
		assert.Equal(t, "c1", one(t, resp).GetChatId())
		assert.Equal(t, pb.TeamContributions_TEAM_CONTRIBUTIONS_NOT_REQUESTED, resp.GetTeam())
	})
	t.Run("a member who can access the repository sees workflow and models only", func(t *testing.T) {
		resp := e.ask(person(teammate), org, 7)
		assert.Equal(t, pb.TeamContributions_TEAM_CONTRIBUTIONS_INCLUDED, resp.GetTeam())
		c := one(t, resp)
		assert.Equal(t, "fix-bug", c.GetWorkflow())
		assert.Equal(t, []string{"claude"}, c.GetModels())
		assert.Nil(t, c.ChatId, "the chat is its owner's")
		assert.Nil(t, c.GetCost())
	})
	t.Run("with billing:read, what the organization paid too", func(t *testing.T) {
		c := one(t, e.ask(person(billing), org, 7))
		assert.Nil(t, c.ChatId)
		assert.Equal(t, 4*usd, c.GetCost().GetUsdNanos(), "never the dollar from olga's own account")
		assert.Zero(t, c.GetCost().GetCallsWithoutPrice(), "nor that there was such a call")
		assert.True(t, c.GetCost().GetOrgPaidOnly())
	})
	t.Run("a member who does not ask for the organization's", func(t *testing.T) {
		resp := e.ask(person(teammate), "", 7)
		assert.Empty(t, resp.GetContributions())
		assert.Equal(t, pb.TeamContributions_TEAM_CONTRIBUTIONS_NOT_REQUESTED, resp.GetTeam())
	})
	t.Run("a credential an agent can hold sees no teammate's chat", func(t *testing.T) {
		for _, c := range []auth.Credential{auth.CredentialAccessToken, auth.CredentialOAuthClient, auth.CredentialUnknown} {
			resp := e.ask(as(teammate, c), org, 7)
			assert.Empty(t, resp.GetContributions(), "%s", c)
			assert.Equal(t, pb.TeamContributions_TEAM_CONTRIBUTIONS_NOT_REQUESTED, resp.GetTeam())
		}
	})
	t.Run("another organization's member", func(t *testing.T) {
		_, err := ask(person(outsider), e.svc, org, 7)
		assert.Equal(t, connect.CodePermissionDenied, svcerr.Code(err), "%v", err)
		assert.Empty(t, e.ask(person(outsider), otherOrg, 7).GetContributions(), "their own organization has none, billing:read there or not")
		assert.Empty(t, e.ask(person(outsider), "", 7).GetContributions())
	})
	t.Run("a credential bound to another organization", func(t *testing.T) {
		_, err := ask(authz.WithCredentialOrg(person(teammate), otherOrg), e.svc, org, 7)
		assert.Equal(t, connect.CodePermissionDenied, svcerr.Code(err), "%v", err)
	})
	t.Run("nobody", func(t *testing.T) {
		_, err := ask(context.Background(), e.svc, org, 7)
		assert.Equal(t, connect.CodeUnauthenticated, svcerr.Code(err))
	})
}

// Chats that are the organization's on paper only, or gone, are not a
// teammate's to see.
func TestChatsNeverShownToTeammates(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.chat("personal", "", "agent")
	e.link("personal", "", 1, core.ChatPRLinkIntegration)
	e.chat("elsewhere", otherOrg, "agent")
	e.link("elsewhere", "", 2, core.ChatPRLinkIntegration)
	e.chat("end-user", org, "agent")
	e.link("end-user", "", 3, core.ChatPRLinkIntegration)
	e.exec(`INSERT INTO engine_end_users (id, org_id, external_id) VALUES ('eu', ?, 'eu')`, org)
	e.exec(`UPDATE chats SET end_user_id = 'eu' WHERE id = 'end-user'`)

	assert.Empty(t, e.ask(person(teammate), org, 1, 2, 3).GetContributions())

	e.chat("kept", org, "agent")
	e.link("kept", "", 4, core.ChatPRLinkIntegration)
	require.Len(t, e.ask(person(teammate), org, 4).GetContributions(), 1)
	e.exec(`UPDATE projects SET delete_after = now() + interval '7 days' WHERE id = 'p'`)
	assert.Empty(t, e.ask(person(teammate), org, 4).GetContributions(), "the project is scheduled for deletion")
	assert.Empty(t, e.ask(person(owner), org, 4).GetContributions(), "and hidden from its owner too")
}

// A pull request is never attributed to a chat in front of anyone but its
// owner on the word of the owner's machine or a branch name alone.
func TestUnconfirmedLinks(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		source                string
		noRecord, noGitHubID  bool
		authorID, authorLogin string
		shownToTeam           bool
	}{
		"the server opened it":                         {source: core.ChatPRLinkIntegration, authorID: otherGitHubID, shownToTeam: true},
		"the server opened it, no record":              {source: core.ChatPRLinkIntegration, noRecord: true, shownToTeam: true},
		"a shell report GitHub confirms":               {source: core.ChatPRLinkShim, authorID: ownerGitHubID, shownToTeam: true},
		"a false shell report":                         {source: core.ChatPRLinkShim, authorID: otherGitHubID},
		"a false report under the owner's old login":   {source: core.ChatPRLinkShim, authorID: otherGitHubID, authorLogin: owner},
		"a shell report without a record":              {source: core.ChatPRLinkShim, noRecord: true},
		"a shell report, owner's GitHub id unknown":    {source: core.ChatPRLinkShim, noGitHubID: true, authorID: ownerGitHubID},
		"a shell report on an App's pull request":      {source: core.ChatPRLinkShim, authorID: "1", authorLogin: "reliant-labs[bot]"},
		"the owner's own branch":                       {source: core.ChatPRLinkHeadRef, authorID: ownerGitHubID, shownToTeam: true},
		"a colleague's branch, checked out for review": {source: core.ChatPRLinkHeadRef, authorID: otherGitHubID},
		"a branch, owner's GitHub id unknown":          {source: core.ChatPRLinkHeadRef, noGitHubID: true, authorID: otherGitHubID},
		"Create PR":                                    {source: core.ChatPRLinkWorktreePR, authorID: ownerGitHubID, shownToTeam: true},
		"Create PR without a record":                   {source: core.ChatPRLinkWorktreePR, noRecord: true, shownToTeam: true},
		"Create PR as an App":                          {source: core.ChatPRLinkWorktreePR, authorID: "1", authorLogin: "reliant-labs[bot]", shownToTeam: true},
		"Create PR a record gives someone else":        {source: core.ChatPRLinkWorktreePR, authorID: otherGitHubID, authorLogin: "mallory"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			e.chat("c", org, "agent")
			e.link("c", "", 7, tc.source)
			if !tc.noRecord {
				e.record(7, tc.authorID, tc.authorLogin)
			}
			if !tc.noGitHubID {
				e.grant(owner, ownerGitHubID, e.clock())
			}
			for _, who := range []string{teammate, billing} {
				got := e.ask(person(who), org, 7)
				assert.Equal(t, pb.TeamContributions_TEAM_CONTRIBUTIONS_INCLUDED, got.GetTeam())
				assert.Equal(t, tc.shownToTeam, len(got.GetContributions()) == 1, "%s sees %v", who, got.GetContributions())
			}
			mine := one(t, e.ask(person(owner), org, 7))
			assert.Equal(t, "c", mine.GetChatId())
			assert.Equal(t, !tc.shownToTeam, mine.GetUnconfirmed(), "the owner is told when only they see it")
		})
	}
}

func TestCost(t *testing.T) {
	t.Parallel()
	e := newEnv(t)

	t.Run("a run's cost is its own and its sub-agents', not the rest of the chat's", func(t *testing.T) {
		e.chat("tree", org, "agent")
		e.run("root", "", "tree", "agent")
		e.run("child", "root", "tree", "agent")
		e.run("grandchild", "child", "tree", "agent")
		e.run("later", "", "tree", "agent")
		e.link("tree", "root", 10, core.ChatPRLinkIntegration)
		e.call(call{chat: "tree", run: "root", model: "opus", nanos: usd})
		e.call(call{chat: "tree", run: "child", model: "sonnet", nanos: 2 * usd})
		e.call(call{chat: "tree", run: "grandchild", model: "sonnet", nanos: 3 * usd})
		e.call(call{chat: "tree", run: "grandchild", model: "haiku", purpose: "title", nanos: 4 * usd})
		e.call(call{chat: "tree", run: "later", model: "other", nanos: 50 * usd})
		c := one(t, e.ask(person(owner), org, 10))
		assert.Equal(t, 10*usd, c.GetCost().GetUsdNanos())
		assert.Equal(t, []string{"sonnet", "opus"}, c.GetModels(), "the agents' own, most used first; not a title's")
	})
	t.Run("without a run, the whole chat's", func(t *testing.T) {
		e.link("tree", "", 11, core.ChatPRLinkWorktreePR)
		c := one(t, e.ask(person(owner), org, 11))
		assert.Equal(t, 55*usd, c.GetCost().GetUsdNanos(), "half the root's 10 dollars plus the later run's 50")
		root := one(t, e.ask(person(owner), org, 10))
		assert.Equal(t, 5*usd, root.GetCost().GetUsdNanos())
		assert.Equal(t, 60*usd, c.GetCost().GetUsdNanos()+root.GetCost().GetUsdNanos())
		assert.True(t, c.GetCost().GetShared())
	})
	t.Run("a run that opened several shares its cost evenly", func(t *testing.T) {
		e.chat("shared", org, "agent")
		e.run("sr", "", "shared", "agent")
		e.link("shared", "sr", 20, core.ChatPRLinkIntegration)
		e.link("shared", "sr", 21, core.ChatPRLinkIntegration)
		e.call(call{chat: "shared", run: "sr", nanos: 6 * usd})
		got := e.ask(person(owner), org, 21, 20, 20).GetContributions()
		require.Len(t, got, 2, "each number once")
		for i, c := range got {
			assert.Equal(t, int32(20+i), c.GetPullRequestNumber(), "by number")
			assert.Equal(t, 3*usd, c.GetCost().GetUsdNanos())
			assert.True(t, c.GetCost().GetShared())
		}
	})
	t.Run("an unknown price is absent, never zero", func(t *testing.T) {
		e.chat("sub", org, "agent")
		e.link("sub", "", 30, core.ChatPRLinkIntegration)
		e.call(call{chat: "sub", basis: "unpriced"})
		e.call(call{chat: "sub", basis: "estimated", nanos: 9 * usd})
		cost := one(t, e.ask(person(owner), org, 30)).GetCost()
		require.NotNil(t, cost)
		assert.Nil(t, cost.UsdNanos)
		assert.Equal(t, int64(2), cost.GetCallsWithoutPrice())
		e.call(call{chat: "sub", nanos: usd})
		cost = one(t, e.ask(person(owner), org, 30)).GetCost()
		assert.Equal(t, usd, cost.GetUsdNanos())
		assert.Equal(t, int64(2), cost.GetCallsWithoutPrice(), "a sum says what it leaves out")
	})
	t.Run("no recorded call is no price", func(t *testing.T) {
		e.chat("silent", org, "agent")
		e.link("silent", "", 31, core.ChatPRLinkIntegration)
		cost := one(t, e.ask(person(owner), org, 31)).GetCost()
		assert.Nil(t, cost.UsdNanos)
		assert.Nil(t, one(t, e.ask(person(billing), org, 31)).GetCost())
	})
	t.Run("a personal account's cost is hidden from a billing reader", func(t *testing.T) {
		e.chat("own", org, "agent")
		e.link("own", "", 40, core.ChatPRLinkIntegration)
		e.call(call{chat: "own", nanos: 8 * usd})
		// The org is named, but the account is a person's.
		e.call(call{chat: "own", funding: "personal", payer: org, nanos: 8 * usd})
		// Another organization paid.
		e.call(call{chat: "own", funding: "org_key", payer: otherOrg, nanos: 8 * usd})
		assert.Nil(t, one(t, e.ask(person(billing), org, 40)).GetCost(), "nor that there was one")
	})
	t.Run("a collaborator's own account is hidden from the owner", func(t *testing.T) {
		e.chat("joint", org, "agent")
		e.link("joint", "", 41, core.ChatPRLinkIntegration)
		e.call(call{chat: "joint", nanos: usd})
		e.call(call{chat: "joint", by: teammate, nanos: 7 * usd})
		cost := one(t, e.ask(person(owner), org, 41)).GetCost()
		assert.Equal(t, usd, cost.GetUsdNanos())
		assert.Equal(t, int64(1), cost.GetCallsWithoutPrice())
	})
	t.Run("a chat older than the call records says so", func(t *testing.T) {
		assert.False(t, one(t, e.ask(person(owner), org, 41)).GetCost().GetPartial())
		e.exec(`UPDATE chats SET created_at = ? WHERE id = 'joint'`, e.clock().Add(-db.LLMCallUsageRetention-time.Hour))
		assert.True(t, one(t, e.ask(person(owner), org, 41)).GetCost().GetPartial())
	})
}

func TestOverlappingCostScopes(t *testing.T) {
	t.Parallel()
	for _, wholeChat := range []bool{true, false} {
		t.Run(fmt.Sprintf("whole-chat=%t", wholeChat), func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			e.chat("overlap", org, "agent")
			e.run("parent", "", "overlap", "agent")
			e.run("child", "parent", "overlap", "agent")
			e.run("grandchild", "child", "overlap", "agent")
			e.run("unrelated", "", "overlap", "agent")
			outer := "parent"
			if wholeChat {
				outer = ""
			}
			e.link("overlap", outer, 60, core.ChatPRLinkIntegration)
			e.link("overlap", "child", 61, core.ChatPRLinkIntegration)
			e.link("overlap", "child", 62, core.ChatPRLinkIntegration)
			e.call(call{chat: "overlap", run: "parent", nanos: 2 * usd, funding: "org_wallet", payer: org})
			e.call(call{chat: "overlap", run: "child", nanos: 6 * usd, funding: "org_key", payer: org})
			// An indivisible nanos remainder must not round the total up.
			e.call(call{chat: "overlap", run: "grandchild", nanos: 3*usd + 1, funding: "org_seat", payer: org})
			e.call(call{chat: "overlap", run: "unrelated", nanos: 7 * usd, funding: "org_key", payer: org})
			outerCost := 5 * usd
			if wholeChat {
				outerCost += 7 * usd
			}
			for _, user := range []string{owner, billing} {
				got := e.ask(person(user), org, 60, 61, 62).GetContributions()
				require.Len(t, got, 3)
				var total int64
				for i, c := range got {
					want := 3 * usd
					if i == 0 {
						want = outerCost
					}
					require.NotNil(t, c.GetCost())
					assert.Equal(t, want, c.GetCost().GetUsdNanos())
					assert.True(t, c.GetCost().GetShared())
					assert.Equal(t, user == billing, c.GetCost().GetOrgPaidOnly())
					total += c.GetCost().GetUsdNanos()
					// Allocation includes links outside the requested page too.
					single := one(t, e.ask(person(user), org, c.GetPullRequestNumber()))
					assert.Equal(t, want, single.GetCost().GetUsdNanos())
				}
				assert.Equal(t, outerCost+6*usd, total)
				assert.LessOrEqual(t, total, 18*usd+1)
			}
		})
	}
}

func TestRequestLimits(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	many := make([]int32, 101)
	for i := range many {
		many[i] = int32(i + 1)
	}
	for name, req := range map[string]*pb.ListChangeContributionsRequest{
		"no pull request":        {Repository: repoName},
		"101 pull requests":      {Repository: repoName, PullRequestNumbers: many},
		"number zero":            {Repository: repoName, PullRequestNumbers: []int32{1, 0}},
		"no repository":          {PullRequestNumbers: []int32{1}},
		"a repository's name":    {Repository: "widgets", PullRequestNumbers: []int32{1}},
		"a repository's address": {Repository: "github.com/acme/widgets", PullRequestNumbers: []int32{1}},
	} {
		_, err := e.svc.ListChangeContributions(person(owner), connect.NewRequest(req))
		assert.Equal(t, connect.CodeInvalidArgument, svcerr.Code(err), "%s: %v", name, err)
	}
	assert.Empty(t, e.ask(person(owner), org, many[:100]...).GetContributions())
}

// What a caller is told about their access never depends on there being
// anything to see.
func TestRepositoryAccess(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		access []core.IntegrationAccessGrant
		err    error
		want   pb.TeamContributions
	}{
		"access":                 {access: widgets, want: pb.TeamContributions_TEAM_CONTRIBUTIONS_INCLUDED},
		"access to another repo": {access: []core.IntegrationAccessGrant{{AccountKey: install, ResourceKey: "1", ResourceLabel: "acme/other"}}, want: pb.TeamContributions_TEAM_CONTRIBUTIONS_NO_REPOSITORY_ACCESS},
		"access to nothing":      {want: pb.TeamContributions_TEAM_CONTRIBUTIONS_NO_REPOSITORY_ACCESS},
		"not connected":          {err: ghaccess.ErrNotConnected, want: pb.TeamContributions_TEAM_CONTRIBUTIONS_GITHUB_NOT_CONNECTED},
		"needs reconnecting":     {err: ghaccess.ErrNeedsReconnect, want: pb.TeamContributions_TEAM_CONTRIBUTIONS_GITHUB_NOT_CONNECTED},
		"GitHub is down":         {err: errors.New("502"), want: pb.TeamContributions_TEAM_CONTRIBUTIONS_CHECK_FAILED},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			e.chat("c", org, "agent")
			e.link("c", "", 7, core.ChatPRLinkIntegration)
			e.github.set(map[string][]core.IntegrationAccessGrant{teammate: tc.access}, tc.err)
			got := e.ask(person(teammate), org, 7, 8)
			assert.Equal(t, tc.want, got.GetTeam())
			assert.Equal(t, tc.want == pb.TeamContributions_TEAM_CONTRIBUTIONS_INCLUDED, len(got.GetContributions()) == 1)
			assert.Equal(t, tc.want, e.ask(person(teammate), org, 8).GetTeam(), "the same with nothing there")
			assert.Equal(t, "c", one(t, e.ask(person(owner), org, 7)).GetChatId(), "the owner's own never waits on GitHub")
		})
	}
	t.Run("a deployment that cannot ask", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t)
		e.chat("c", org, "agent")
		e.link("c", "", 7, core.ChatPRLinkIntegration)
		svc := e.service(nil)
		got, err := ask(person(teammate), svc, org, 7)
		require.NoError(t, err)
		assert.Empty(t, got.GetContributions())
		assert.Equal(t, pb.TeamContributions_TEAM_CONTRIBUTIONS_CHECK_FAILED, got.GetTeam())
		e.grant(teammate, otherGitHubID, e.clock())
		got, err = ask(person(teammate), svc, org, 7)
		require.NoError(t, err)
		assert.Len(t, got.GetContributions(), 1, "a recent stored grant is enough")
	})
}

// A repository's name can have been another repository's before: a link that
// knows its repository is shown only to someone who can access that one.
func TestARepositoryReusingAName(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.chat("c", org, "agent")
	e.link("c", "", 7, core.ChatPRLinkIntegration)
	e.exec(`UPDATE chat_pr_links SET repository_id = '1111'`)
	assert.Empty(t, e.ask(person(teammate), org, 7).GetContributions())
	e.exec(`UPDATE chat_pr_links SET repository_id = ?`, repoID)
	assert.Len(t, e.ask(person(teammate), org, 7).GetContributions(), 1)
}

// Someone who loses access to the repository stops seeing its attribution
// within the hour, the ten minutes an open page keeps an answer included, on
// both ways access is known.
func TestLostAccessStopsWithinTheHour(t *testing.T) {
	t.Parallel()
	const limit = time.Hour - 10*time.Minute
	for name, stored := range map[string]bool{"known from GitHub": false, "known from a stored grant": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			e.chat("c", org, "agent")
			e.link("c", "", 7, core.ChatPRLinkIntegration)
			if stored {
				e.grant(teammate, otherGitHubID, e.clock())
			}
			require.Len(t, e.ask(person(teammate), org, 7).GetContributions(), 1)
			if stored {
				assert.Zero(t, e.github.asked(), "a recent stored grant answers")
			}

			e.github.set(nil, nil) // access is taken away now
			for range int(limit / time.Minute) {
				e.pass(time.Minute)
				if len(e.ask(person(teammate), org, 7).GetContributions()) == 0 {
					return
				}
			}
			t.Fatalf("still shown %s after access was lost", limit)
		})
	}
}

// Page loads cost GitHub one check per person at a time, and per ten minutes.
func TestGitHubIsAskedOnce(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.github.hold = make(chan struct{})
	const loads = 20
	var wg sync.WaitGroup
	teams := make([]pb.TeamContributions, loads)
	for i := range loads {
		wg.Go(func() {
			if resp, err := ask(person(teammate), e.svc, org, 7); assert.NoError(t, err) {
				teams[i] = resp.GetTeam()
			}
		})
	}
	testkit.Eventually(t, "the check to start", func() bool { return e.github.asked() == 1 })
	close(e.github.hold)
	wg.Wait()
	for _, team := range teams {
		assert.Equal(t, pb.TeamContributions_TEAM_CONTRIBUTIONS_INCLUDED, team)
	}
	assert.Equal(t, 1, e.github.asked(), "%d loads at once", loads)

	e.pass(9 * time.Minute)
	e.ask(person(teammate), org, 8)
	assert.Equal(t, 1, e.github.asked(), "a second release within ten minutes")
	e.ask(person(billing), org, 7)
	assert.Equal(t, 2, e.github.asked(), "another person is asked about apart")
	e.pass(2 * time.Minute)
	e.ask(person(teammate), org, 7)
	assert.Equal(t, 3, e.github.asked())

	// A failure is not held against the person for long.
	e.pass(11 * time.Minute)
	e.github.set(nil, errors.New("502"))
	e.ask(person(teammate), org, 7)
	e.github.set(map[string][]core.IntegrationAccessGrant{teammate: widgets}, nil)
	assert.Equal(t, pb.TeamContributions_TEAM_CONTRIBUTIONS_CHECK_FAILED, e.ask(person(teammate), org, 7).GetTeam(), "not asked again at once")
	e.pass(time.Minute)
	assert.Equal(t, pb.TeamContributions_TEAM_CONTRIBUTIONS_INCLUDED, e.ask(person(teammate), org, 7).GetTeam())
}

// A caller who gives up does not fail the check the others wait on.
func TestACallerWhoLeavesDoesNotEndTheCheck(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.github.hold = make(chan struct{})
	ctx, leave := context.WithCancel(person(teammate))
	left := make(chan struct{})
	go func() {
		defer close(left)
		_, _ = ask(ctx, e.svc, org, 7)
	}()
	testkit.Eventually(t, "the check to start", func() bool { return e.github.asked() == 1 })
	stays := make(chan pb.TeamContributions, 1)
	go func() {
		resp, err := ask(person(teammate), e.svc, org, 7)
		assert.NoError(t, err)
		stays <- resp.GetTeam()
	}()
	leave()
	testkit.Receive(t, "the first caller to leave", left)
	close(e.github.hold)
	assert.Equal(t, pb.TeamContributions_TEAM_CONTRIBUTIONS_INCLUDED, testkit.Receive(t, "the second caller's answer", stays))
	assert.Equal(t, 1, e.github.asked())
}
