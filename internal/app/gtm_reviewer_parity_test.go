// Copyright (c) 2026 Reliant Labs
package app

import (
	"context"
	"go/ast"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/accesstokenclient"
	"github.com/reliant-labs/reliant/internal/credentials/connectionvault"
	"github.com/reliant-labs/reliant/internal/db/core"
	gtmsvc "github.com/reliant-labs/reliant/internal/gtm"
	"github.com/reliant-labs/reliant/internal/gtm/email"
	"github.com/reliant-labs/reliant/internal/orgs"
	"github.com/reliant-labs/reliant/internal/store/storetest"
)

// gtmTeam is gtmTestOrg with two members, by name.
type gtmTeam struct{}

func (gtmTeam) ResolveOrgMembership(_ context.Context, userID, orgID string) (accesstokenclient.OrgMembership, error) {
	name := map[string]string{gtmTestUser: "Alice", gtmOtherUser: "Bob"}[userID]
	return accesstokenclient.OrgMembership{OrgID: orgID, Member: name != "" && orgID == gtmTestOrg, DisplayName: name}, nil
}

// Only an email's reviewer approves and sends it, in the api (the GTM pages)
// and the worker (send_gtm_email, workflow sends) alike: each root's domain
// refuses anyone else in the same words and names the same mailbox.
func TestGtmReviewerRuleIsTheSameInEveryRoot(t *testing.T) {
	ctx := context.Background()
	env := storetest.New(t)
	team := orgs.New(gtmTeam{})
	gate, err := NewFeatureGate(FeatureGateDeps{Gtm: gtmConfig(gtmTestOrg), Membership: team})
	require.NoError(t, err)
	vault := &connectionvault.MockService{DefaultConnectionFunc: func(_ context.Context, user, integration string) (*core.Connection, error) {
		address := user + "@example.com"
		return &core.Connection{ID: "conn-" + user, UserID: user, IntegrationID: integration, Status: core.ConnectionStatusActive, SenderID: &address}, nil
	}}
	api, err := NewGtmDomain(GtmDomainDeps{DB: env.Repo, Gate: gate, ConnectionVault: vault, Orgs: team})
	require.NoError(t, err)
	worker, err := NewWorkerGtmDomain(WorkerGtmDomainDeps{DB: env.Repo, Gate: gate, ConnectionVault: vault, Gtm: gtmConfig(gtmTestOrg), Orgs: team})
	require.NoError(t, err)

	alice := gtmsvc.Actor{Kind: gtmsvc.ActorPerson, UserID: gtmTestUser, OrgID: gtmTestOrg}
	bob := gtmsvc.Actor{Kind: gtmsvc.ActorPerson, UserID: gtmOtherUser, OrgID: gtmTestOrg}
	it, err := api.CreateItem(ctx, alice, gtmsvc.CreateItemInput{ReviewerEnforced: true, Format: gtmsvc.FormatEmail, Title: "mail", BodyMD: "Hello", EmailTo: []string{"a@example.com"}, EmailSubject: "News"})
	require.NoError(t, err)
	approved := gtmsvc.ItemApproved
	it, err = api.UpdateItem(ctx, alice, gtmsvc.UpdateItemInput{ID: it.ID, ExpectedRevision: it.Revision, Status: &approved})
	require.NoError(t, err)

	for name, svc := range map[string]gtmsvc.Service{"api": api.Service, "worker": worker.Service} {
		require.NoError(t, svc.CheckReviewer(ctx, alice, it.ID), name)
		err := svc.CheckReviewer(ctx, bob, it.ID)
		require.ErrorIs(t, err, gtmsvc.ErrNotReviewer, name)
		assert.Contains(t, err.Error(), `"Alice"'s`, name)
		from, err := svc.ItemSender(ctx, bob, it.ID)
		require.NoError(t, err, name)
		assert.Equal(t, gtmsvc.ItemSender{Address: gtmOtherUser + "@example.com"}, from, name)
	}

	req := email.SendRequest{ItemID: it.ID, ExpectedRevision: it.Revision}
	agentOf := func(a gtmsvc.Actor) gtmsvc.Actor { a.Kind = gtmsvc.ActorAgent; return a }
	_, err = worker.Email.Prepare(ctx, agentOf(bob), req, false)
	require.ErrorIs(t, err, gtmsvc.ErrNotReviewer, "no card for a send that is not his")
	card, err := worker.Email.Prepare(ctx, agentOf(alice), req, false)
	require.NoError(t, err)
	assert.Contains(t, card.Title, gtmTestUser+"@example.com")
}

// Both roots hand their domain the process's org resolver, without which
// every reviewer but the caller reads as one who could not be checked, and
// what tells a reviewer's open apps that their queue changed.
func TestGtmDomainsGetTheOrgResolver(t *testing.T) {
	f := parseGo(t, "compose.go")
	for fn, typ := range map[string]string{"newGtmDomain": "GtmDomainDeps", "newWorkerGtmDomain": "WorkerGtmDomainDeps"} {
		found, tells := false, false
		eachFunc(f, fn, func(body *ast.BlockStmt) {
			ast.Inspect(body, func(n ast.Node) bool {
				if lit, ok := n.(*ast.CompositeLit); ok && isIdent(lit.Type, typ) {
					found = found || hasField(lit, "Orgs", func(v ast.Expr) bool { return isCallOf(v, "g", "OrgResolver") })
					tells = tells || hasField(lit, "Inbox", func(ast.Expr) bool { return true })
				}
				return true
			})
		})
		assert.True(t, found, "%s does not set %s.Orgs to g.OrgResolver()", fn, typ)
		assert.True(t, tells, "%s does not set %s.Inbox", fn, typ)
	}
}
