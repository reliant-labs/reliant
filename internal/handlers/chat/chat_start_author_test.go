// Copyright (c) 2025 Reliant Labs
package chat

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	fat "github.com/reliant-labs/forge/pkg/accesstoken"
	"github.com/reliant-labs/forge/pkg/testkit"
	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/accesstokenclient"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/orgs"
	"github.com/reliant-labs/reliant/internal/store"
)

// memberOfHome: every user's default org is home.
type memberOfHome struct{}

func (memberOfHome) ResolveOrgMembership(_ context.Context, _, orgID string) (accesstokenclient.OrgMembership, error) {
	if orgID == "" {
		orgID = "home"
	}
	return accesstokenclient.OrgMembership{OrgID: orgID, Member: orgID == "home"}, nil
}

// A chat's first message is its owner's turn when a person started the chat,
// and nobody's when a machine's credential or the command line did: the
// worker lets skip_all approve only an owner's turn.
func TestStartChat_RecordsWhoPromptedTheFirstTurn(t *testing.T) {
	testkit.Slow(t, "starts chats against pgtest's Postgres")
	machine := func(ctx context.Context) context.Context {
		return auth.WithMachineToken(auth.WithCredential(ctx, auth.CredentialAccessToken),
			&fat.Principal{AllScopes: true, Resource: &fat.Resource{Kind: fat.ResourceDaemon, ID: "d"}})
	}
	person := func(ctx context.Context) context.Context { return auth.WithCredential(ctx, auth.CredentialSession) }
	for name, tc := range map[string]struct {
		as      func(context.Context) context.Context
		cli     bool
		stamped bool
	}{
		"a person":               {person, false, true},
		"a machine's credential": {machine, false, false},
		"reliant workflow run":   {person, true, false},
	} {
		t.Run(name, func(t *testing.T) {
			f := newBuilderTestFixture(t)
			f.saveDraft(t, "test-user", "probe", db.WorkflowDraftStatusComplete)
			f.service.deps.Orgs = orgs.New(memberOfHome{})
			f.ctx = tc.as(f.ctx)
			var chatID string
			if tc.cli {
				resp, err := f.startCLI(&reliantv1.StartChatRequest{Workflow: "probe"})
				require.NoError(t, err)
				chatID = resp.Msg.GetChat().GetId()
			} else {
				resp, err := f.start("probe", proto.Bool(false), nil)
				require.NoError(t, err)
				chatID = resp.Msg.GetChat().GetId()
			}
			author, stamped, err := store.LatestHumanTurnAuthor(f.ctx, f.repo.ORM(), chatID)
			require.NoError(t, err)
			require.Equal(t, tc.stamped, stamped)
			require.Empty(t, author, "the owner's own turn names no other user")
		})
	}
}
