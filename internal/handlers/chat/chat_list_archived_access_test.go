// Copyright (c) 2026 Reliant Labs
package chat

import (
	"context"
	"fmt"
	"testing"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
)

// countedArchive counts the reads of the archived list.
type countedArchive struct {
	countedLists
	archived int
}

func (c *countedArchive) ListArchivedChats(ctx context.Context, userID string, org *core.OrgScope, page db.ArchivedChatPage) ([]*db.ArchivedChatInfo, bool, error) {
	c.archived++
	return c.ChatLists.ListArchivedChats(ctx, userID, org, page)
}

func (e *phoneListEnv) archivedPage(ctx context.Context, size int32, token string) (ids []string, next string, err error) {
	resp, err := e.svc.ListArchivedChats(ctx, connect.NewRequest(&pb.ListArchivedChatsRequest{PageSize: &size, PageToken: &token}))
	if err != nil {
		return nil, "", err
	}
	for _, c := range resp.Msg.GetChats() {
		ids = append(ids, c.GetChat().GetId())
	}
	return ids, resp.Msg.GetNextPageToken(), nil
}

// Someone who loses an org between two pages gets every archived chat still
// theirs, once, and no page or token tells of the org's.
func TestListArchivedChats_AccessLostBetweenPages(t *testing.T) {
	e := newPhoneListEnv(t)
	var mine []string
	theirs := map[string]bool{}
	for i := range 12 {
		id := fmt.Sprintf("a-%02d", i)
		e.add(t, id, false, 10*i, db.ChatStateArchived)
		if i%3 == 0 {
			mine = append(mine, id)
		} else {
			theirs[id] = true
		}
	}
	e.setOrg(t, "acme", `id NOT IN ('a-00','a-03','a-06','a-09')`)
	for size := int32(1); size <= 4; size++ {
		for leaveAfter := range 4 { // 0: left before the first page
			t.Run(fmt.Sprintf("pages of %d, left after %d", size, leaveAfter), func(t *testing.T) {
				members := &orgMembers{left: map[string]bool{"acme": leaveAfter == 0}}
				ctx := authz.WithMembership(e.ctx, members)
				seen := map[string]int{}
				token := ""
				for page := 1; ; page++ {
					require.Less(t, page, 40, "paging did not end")
					ids, next, err := e.archivedPage(ctx, size, token)
					require.NoError(t, err)
					for _, id := range ids {
						seen[id]++
						assert.False(t, members.left["acme"] && theirs[id], "%s was listed", id)
					}
					if next == "" {
						break
					}
					require.NotEmpty(t, ids, "a token came with an empty page")
					cursor, err := decodeArchivedChatCursor(next)
					require.NoError(t, err)
					assert.Equal(t, ids[len(ids)-1], cursor.ChatID, "a token names the last chat of its page")
					token = next
					if page == leaveAfter {
						members.left["acme"] = true
					}
				}
				for _, id := range mine {
					assert.Equal(t, 1, seen[id], id)
				}
				for id, n := range seen {
					assert.Equal(t, 1, n, "%s came twice", id)
				}
			})
		}
	}
}

// However many archived chats are denied, a page costs two reads of the list and
// one membership question for each org, and a membership nobody can check fails
// the page instead of leaving chats out.
func TestListArchivedChats_ManyDeniedChatsCostNoMore(t *testing.T) {
	e := newPhoneListEnv(t)
	for i := range 300 {
		e.add(t, fmt.Sprintf("theirs-%03d", i), false, 10+i, db.ChatStateArchived)
	}
	e.setOrg(t, "acme", `id < 'theirs-150'`)
	e.setOrg(t, "globex", `id >= 'theirs-150'`)
	for i := range 3 {
		e.add(t, fmt.Sprintf("mine-%d", i), false, i, db.ChatStateArchived)
	}
	lists := e.svc.chatLists()
	for _, size := range []int32{0, 1, 2, 100} { // 0: every chat, for apps that do not page
		counted := &countedArchive{countedLists: countedLists{ChatLists: lists}}
		e.svc.deps.ChatLists = counted
		members := &orgMembers{left: map[string]bool{"acme": true, "globex": true}}
		ids, next, err := e.archivedPage(authz.WithMembership(e.ctx, members), size, "")
		require.NoError(t, err)
		want := []string{"mine-2", "mine-1", "mine-0"}
		if size == 1 || size == 2 {
			want = want[:size]
		}
		assert.Equal(t, want, ids)
		assert.Equal(t, len(want) < 3, next != "", "a list that goes on says so")
		assert.Equal(t, 2, counted.archived, "reads of the list, pages of %d", size)
		assert.Equal(t, 1, counted.orgs)
		assert.Equal(t, 2, members.asks, "one question for each org")
	}

	members := &orgMembers{down: true}
	_, _, err := e.archivedPage(authz.WithMembership(e.ctx, members), 100, "")
	assert.True(t, svcerr.IsUnavailable(err), "%v", err)
	assert.LessOrEqual(t, members.asks, 2, "a failure is not asked again")
}
