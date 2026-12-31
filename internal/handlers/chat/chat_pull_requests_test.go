// Copyright (c) 2026 Reliant Labs
package chat

import (
	"context"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	configv1 "github.com/reliant-labs/reliant/gen/reliant/config/v1"
	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/chatprlinks"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/store"
)

// The owner reads which pull requests the chat opened, and nothing a
// pr_records row holds about them; anyone else is answered as for a chat that
// does not exist.
func TestListChatPullRequests(t *testing.T) {
	f := newChatProjectsFixture(t)
	at := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	links, err := chatprlinks.New(chatprlinks.Deps{
		Store:  store.NewChatPrLinkExtStore(f.repo.ORM()),
		Chats:  store.NewChatsWithActivityExtStore(f.repo.ORM()),
		Now:    func() time.Time { return at },
		Config: &configv1.ChatPRLinksConfig{EnableShellPrLinks: true},
	})
	require.NoError(t, err)
	f.service.deps.PRLinks = links
	list := func(ctx context.Context) (*reliantv1.ListChatPullRequestsResponse, error) {
		resp, err := f.service.ListChatPullRequests(ctx, connect.NewRequest(&reliantv1.ListChatPullRequestsRequest{ChatId: f.chatID}))
		if err != nil {
			return nil, err
		}
		return resp.Msg, nil
	}

	none, err := list(f.ctx)
	require.NoError(t, err)
	assert.Empty(t, none.GetPullRequests())

	_, err = links.LinkShellPRs(f.ctx, f.chatID, "", []string{"https://github.com/Acme/Widgets/pull/7"})
	require.NoError(t, err)
	got, err := list(f.ctx)
	require.NoError(t, err)
	require.Len(t, got.GetPullRequests(), 1)
	pr := got.GetPullRequests()[0]
	assert.Equal(t, at, pr.GetLinkedAt().AsTime())
	pr.LinkedAt = nil
	want := &reliantv1.ChatPullRequest{
		Repository: "acme/widgets", Number: 7, Url: "https://github.com/acme/widgets/pull/7", Source: core.ChatPRLinkShim,
	}
	assert.True(t, proto.Equal(want, pr), "%v", pr)

	_, err = list(context.WithValue(f.ctx, auth.UserIDContextKey, "someone-else"))
	assert.True(t, svcerr.IsNotFound(err), "%v", err)
}
