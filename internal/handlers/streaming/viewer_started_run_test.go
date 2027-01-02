package streaming

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/chatupdates"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/store"
)

// A run an agent started from a shared chat is not shared with it: its stream
// refuses whoever reads the shared chat, as a viewer, by being named on its
// project or as a member at any level.
func TestStreamChatUpdates_SharingAChatSharesNoRunItStarted(t *testing.T) {
	f, svc := newSharedChatService(t)
	run := f.SeedStartedRun(t)
	client := memberStreams(t, svc, f.Membership, store.NewGrants(f.Repo))
	openChatStream(t, client, f.OwnerID, &reliantv1.StreamChatUpdatesRequest{ChatId: run})

	refused := func(t *testing.T, who string) {
		t.Helper()
		openChatStream(t, client, f.ViewerID, &reliantv1.StreamChatUpdatesRequest{ChatId: f.ChatID})
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		stream, err := client.StreamChatUpdates(ctx, as(f.ViewerID, &reliantv1.StreamChatUpdatesRequest{ChatId: run}))
		require.NoError(t, err)
		for ev := range receiveAll(t, stream) {
			t.Fatalf("%s was sent a frame of the run: %v", who, ev)
		}
		require.Equal(t, connect.CodeNotFound, connect.CodeOf(stream.Err()), who)
	}
	refused(t, "viewer")
	t.Run("named on the private project", func(t *testing.T) {
		f.NameViewer(t)
		refused(t, "someone named on the project")
	})
	for _, role := range []core.ChatMemberRole{core.ChatMemberView, core.ChatMemberReply, core.ChatMemberManage} {
		f.GrantOnSharedChat(t, role)
		refused(t, "member at "+string(role))
	}
}

// What happens in that run reaches neither the viewer's own stream nor the
// org's feed.
func TestUserAndOrgStreams_CarryNothingOfARunASharedChatStarted(t *testing.T) {
	f, client := newOrgFeedService(t)
	run := f.SeedStartedRun(t)
	ctx := context.Background()
	announce := func(userID, chatID string) {
		require.NoError(t, chatupdates.Over(f.Repo).CreateUserUpdate(ctx, &db.UserUpdate{
			UserID: userID, ChatID: &chatID, ProjectID: &f.ProjectID,
			UpdateType: reliantv1.UserUpdateType_USER_UPDATE_TYPE_CHAT_ACTIVITY_CHANGED,
			EntityType: reliantv1.EntityType_ENTITY_TYPE_CHAT, EntityID: chatID,
			Data: json.RawMessage(`{"chat_id":"` + chatID + `","activity":2,"working_threads":1}`),
		}))
	}
	_, start, feed := openOrgFeed(t, client, f.ViewerID, &reliantv1.StreamOrgUpdatesRequest{})
	announce(f.OwnerID, run)
	announce(f.OwnerID, f.ChatID)
	next := nextOrgUpdate(t, feed, "the shared chat's activity")
	require.Equal(t, f.ChatID, next.GetResourceId())
	require.Equal(t, start+1, next.GetSequenceNumber(), "the run's activity wrote no row")

	// An update of the viewer's own, so that there is a replay to read.
	require.NoError(t, chatupdates.Over(f.Repo).CreateUserUpdate(ctx, &db.UserUpdate{
		UserID: f.ViewerID, UpdateType: reliantv1.UserUpdateType_USER_UPDATE_TYPE_CHAT_CONFIG_CHANGED,
		EntityType: reliantv1.EntityType_ENTITY_TYPE_CHAT, EntityID: "the-viewers-own", Data: json.RawMessage(`{}`),
	}))
	streamCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	t.Cleanup(cancel)
	stream, err := client.StreamUserUpdates(streamCtx, as(f.ViewerID, &reliantv1.StreamUserUpdatesRequest{}))
	require.NoError(t, err)
	batch := nextEvent(t, receiveAll(t, stream), "the viewer's replay", func(ev *reliantv1.UserStreamEvent) bool { return ev.GetUpdates() != nil }).GetUpdates()
	require.Len(t, batch.GetUpdates(), 1)
	require.Equal(t, "the-viewers-own", batch.GetUpdates()[0].GetEntityId())
}
