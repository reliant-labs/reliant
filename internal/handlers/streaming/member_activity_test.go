package streaming

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	configv1 "github.com/reliant-labs/reliant/gen/reliant/config/v1"
	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/streaming"
	"github.com/reliant-labs/reliant/internal/viewertest"
)

// A member at reply or manage follows the chat's activity, the owner's
// user-level update (member_activity.go): built from an allow-list, about
// this chat alone, with collaboration on, from the state at open, and not
// for a viewer at view or the owner.

// userHubs hands each subscriber a channel of the user it subscribed to, and
// records who was subscribed to.
type userHubs struct {
	mu   sync.Mutex
	subs map[string]chan streaming.UpdateEvent[db.UserUpdate]
	who  []string
}

func newUserHubs() *userHubs {
	return &userHubs{subs: map[string]chan streaming.UpdateEvent[db.UserUpdate]{}}
}

func (h *userHubs) ch(userID string) chan streaming.UpdateEvent[db.UserUpdate] {
	h.mu.Lock()
	defer h.mu.Unlock()
	c, ok := h.subs[userID]
	if !ok {
		c = make(chan streaming.UpdateEvent[db.UserUpdate], 16)
		h.subs[userID] = c
	}
	return c
}

func (h *userHubs) Subscribe(_ context.Context, userID string) streaming.UpdateSubscription[db.UserUpdate] {
	h.mu.Lock()
	h.who = append(h.who, userID)
	h.mu.Unlock()
	return chanUserSub{events: h.ch(userID)}
}

func (h *userHubs) subscribed() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]string(nil), h.who...)
}

// fixedActivity is a chat's activity as GetChatActivityState reads it.
type fixedActivity core.ChatActivityState

func (a fixedActivity) GetChatActivityState(context.Context, string) (core.ChatActivityState, error) {
	return core.ChatActivityState(a), nil
}

var waitingForOrgAccounts = fixedActivity{Activity: int(reliantv1.ChatActivity_CHAT_ACTIVITY_WAITING_FOR_USAGE_LIMIT), WorkingThreads: 1}

func memberActivityService(t *testing.T, f *viewertest.Fixture, on bool, hubs *userHubs) *Service {
	t.Helper()
	repo := rowreads.WithRepo(f.Repo)
	svc := NewTestStreaming(t, WithStreamingDeps(withRoles(Deps{
		TriggerReads: fixtureTriggerReads(repo), Repo: repo, Deltas: noopHub{}, Orgs: f.Membership,
		UserUpdates: hubs, Collaboration: &configv1.ChatCollaborationConfig{Enabled: on}, ChatActivity: waitingForOrgAccounts,
	})))
	svc.heartbeatInterval = time.Hour
	svc.reauthorizeInterval = 10 * time.Millisecond
	return svc
}

// ownerActivity is the owner's update about chatID's activity as chatactivity
// writes it, with everything the owner's update carries set, and a field a
// later writer might add.
func ownerActivity(f *viewertest.Fixture, chatID string, activity reliantv1.ChatActivity, seq int64) streaming.UpdateEvent[db.UserUpdate] {
	worktree, org, project := "owner-worktree", viewertest.OrgID, f.ProjectID
	data, _ := json.Marshal(map[string]any{
		"chat_id": chatID, "activity": int32(activity), "working_threads": 2, "timestamp": "2026-12-25T19:00:00Z",
		"provider": "your organization's AI accounts (rate-limited)", "account_id": "owner-personal-claude",
	})
	return streaming.UpdateEvent[db.UserUpdate]{Key: f.OwnerID, SequenceNumber: seq, Payload: db.UserUpdate{
		ID: "uu-owner", UserID: f.OwnerID, SequenceNumber: seq, ProjectID: &project, WorktreeID: &worktree, ChatID: &chatID,
		UpdateType: reliantv1.UserUpdateType_USER_UPDATE_TYPE_CHAT_ACTIVITY_CHANGED, EntityType: reliantv1.EntityType_ENTITY_TYPE_CHAT,
		EntityID: chatID, Data: data, CreatedAt: time.Now(), OrgID: &org,
	}}
}

// memberFrame is exactly what a member's activity frame is.
func memberFrame(chatID string, activity reliantv1.ChatActivity, working int32) *reliantv1.UserUpdateData {
	id := chatID
	data, _ := json.Marshal(map[string]any{"chat_id": chatID, "activity": int32(activity), "working_threads": working})
	return &reliantv1.UserUpdateData{
		UpdateType: reliantv1.UserUpdateType_USER_UPDATE_TYPE_CHAT_ACTIVITY_CHANGED, EntityType: reliantv1.EntityType_ENTITY_TYPE_CHAT,
		EntityId: chatID, ChatId: &id, DataJson: string(data),
	}
}

// nextFrame is the stream's next frame that is not a heartbeat.
func nextFrame(t *testing.T, events <-chan *reliantv1.ChatStreamEvent) *reliantv1.ChatStreamEvent {
	t.Helper()
	timeout := time.After(10 * time.Second)
	for {
		select {
		case ev, open := <-events:
			require.True(t, open, "the stream ended")
			if ev.GetHeartbeat() == nil {
				return ev
			}
		case <-timeout:
			t.Fatal("no frame")
		}
	}
}

func requireUserUpdate(t *testing.T, ev *reliantv1.ChatStreamEvent, want *reliantv1.UserUpdateData) {
	t.Helper()
	updates := ev.GetUserUpdates().GetUpdates()
	require.Len(t, updates, 1, "one user update: %v", ev)
	require.JSONEq(t, want.GetDataJson(), updates[0].GetDataJson(), "the data is the allow-list, nothing else")
	got := proto.Clone(updates[0]).(*reliantv1.UserUpdateData)
	got.DataJson = want.GetDataJson()
	require.True(t, proto.Equal(want, got), "the frame names the chat and nothing of the owner's:\nwant %v\ngot  %v", want, updates[0])
}

func TestStreamChatUpdates_AReplyingMemberFollowsTheChatsActivity(t *testing.T) {
	for _, role := range []core.ChatMemberRole{core.ChatMemberReply, core.ChatMemberManage} {
		t.Run(string(role), func(t *testing.T) {
			f, _ := newSharedChatService(t)
			makePrivate(t, f)
			hubs := newUserHubs()
			svc := memberActivityService(t, f, true, hubs)
			grants := newSwitchableGrants(f.ViewerID, role)
			_, events, _ := openChatStream(t, memberStreams(t, svc, f.Membership, grants), f.ViewerID, &reliantv1.StreamChatUpdatesRequest{ChatId: f.ChatID})

			// Opened mid-wait: the first frame after the sync is the state now.
			requireUserUpdate(t, nextFrame(t, events), memberFrame(f.ChatID, reliantv1.ChatActivity_CHAT_ACTIVITY_WAITING_FOR_USAGE_LIMIT, 1))
			assert.Equal(t, []string{f.OwnerID}, hubs.subscribed(), "the stream follows the owner's updates, not the member's")

			// Another chat of the owner's and another kind of update about
			// this one never reach the member; this chat's activity does,
			// as the allow-list alone.
			owner := hubs.ch(f.OwnerID)
			owner <- ownerActivity(f, f.PrivateChatID, reliantv1.ChatActivity_CHAT_ACTIVITY_RUNNING, 40)
			other := ownerActivity(f, f.ChatID, reliantv1.ChatActivity_CHAT_ACTIVITY_RUNNING, 41)
			other.Payload.UpdateType = reliantv1.UserUpdateType_USER_UPDATE_TYPE_CHAT_STATE_CHANGE
			owner <- other
			owner <- ownerActivity(f, f.ChatID, reliantv1.ChatActivity_CHAT_ACTIVITY_RUNNING, 42)
			requireUserUpdate(t, nextFrame(t, events), memberFrame(f.ChatID, reliantv1.ChatActivity_CHAT_ACTIVITY_RUNNING, 2))
		})
	}
}

func TestStreamChatUpdates_NoActivityFramesForViewOwnerOrCollaborationOff(t *testing.T) {
	for _, tc := range []struct {
		name   string
		on     bool
		role   core.ChatMemberRole
		owner  bool
		shared bool
	}{
		{name: "a view grant", on: true, role: core.ChatMemberView},
		{name: "an org-wide viewer", on: true, shared: true},
		{name: "a reply member, collaboration off", on: false, role: core.ChatMemberReply},
		{name: "the owner", on: true, owner: true, shared: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, _ := newSharedChatService(t)
			if !tc.shared {
				makePrivate(t, f)
			}
			hubs := newUserHubs()
			svc := memberActivityService(t, f, tc.on, hubs)
			reader := f.ViewerID
			if tc.owner {
				reader = f.OwnerID
			}
			grants := newSwitchableGrants(f.ViewerID, tc.role)
			_, events, _ := openChatStream(t, memberStreams(t, svc, f.Membership, grants), reader, &reliantv1.StreamChatUpdatesRequest{ChatId: f.ChatID})
			hubs.ch(f.OwnerID) <- ownerActivity(f, f.ChatID, reliantv1.ChatActivity_CHAT_ACTIVITY_RUNNING, 50)

			if tc.owner {
				// The owner's own user stream carries their activity; this
				// one (no project named) forwards none of it.
				requireNoFrameWithin(t, events, 300*time.Millisecond, "the owner's update")
			} else {
				requireStaysOpen(t, grants, events, "the open and the owner's update")
			}
			assert.Empty(t, hubs.subscribed(), "nothing follows the owner's updates")
		})
	}
}

// A member lowered to view, or removed, mid-wait: the stream ends, and the
// one they reopen at view carries no activity.
func TestStreamChatUpdates_AMemberLoweredToViewStopsFollowingTheActivity(t *testing.T) {
	f, _ := newSharedChatService(t)
	makePrivate(t, f)
	hubs := newUserHubs()
	svc := memberActivityService(t, f, true, hubs)
	grants := newSwitchableGrants(f.ViewerID, core.ChatMemberReply)
	client := memberStreams(t, svc, f.Membership, grants)
	_, events, stream := openChatStream(t, client, f.ViewerID, &reliantv1.StreamChatUpdatesRequest{ChatId: f.ChatID})
	requireUserUpdate(t, nextFrame(t, events), memberFrame(f.ChatID, reliantv1.ChatActivity_CHAT_ACTIVITY_WAITING_FOR_USAGE_LIMIT, 1))

	grants.role.Store(core.ChatMemberView)
	requireEndsNotFound(t, events, stream, "the demotion")

	_, events, _ = openChatStream(t, client, f.ViewerID, &reliantv1.StreamChatUpdatesRequest{ChatId: f.ChatID})
	hubs.ch(f.OwnerID) <- ownerActivity(f, f.ChatID, reliantv1.ChatActivity_CHAT_ACTIVITY_RUNNING, 60)
	requireStaysOpen(t, grants, events, "reopening at view")
	assert.Equal(t, []string{f.OwnerID}, hubs.subscribed(), "only the reply stream followed the owner")
}

// A member whose grant is removed mid-wait: the stream ends with no further
// frame, whatever the owner's run does next.
func TestStreamChatUpdates_AMemberRemovedMidWaitStopsFollowingTheActivity(t *testing.T) {
	f, _ := newSharedChatService(t)
	makePrivate(t, f)
	hubs := newUserHubs()
	svc := memberActivityService(t, f, true, hubs)
	grants := newSwitchableGrants(f.ViewerID, core.ChatMemberManage)
	_, events, stream := openChatStream(t, memberStreams(t, svc, f.Membership, grants), f.ViewerID, &reliantv1.StreamChatUpdatesRequest{ChatId: f.ChatID})
	requireUserUpdate(t, nextFrame(t, events), memberFrame(f.ChatID, reliantv1.ChatActivity_CHAT_ACTIVITY_WAITING_FOR_USAGE_LIMIT, 1))

	grants.role.Store(core.ChatMemberRole(""))
	requireEndsNotFound(t, events, stream, "the removal")
	hubs.ch(f.OwnerID) <- ownerActivity(f, f.ChatID, reliantv1.ChatActivity_CHAT_ACTIVITY_RUNNING, 70)
}

// The frame is built from the allow-list: whatever the owner's update holds
// besides (their user, sequence, project, worktree, org, account, a field a
// later writer adds), the frame does not.
func TestMemberActivityFrame_IsTheAllowListAlone(t *testing.T) {
	f := &viewertest.Fixture{OwnerID: "owner", ProjectID: "p"}
	ev := ownerActivity(f, "c1", reliantv1.ChatActivity_CHAT_ACTIVITY_WAITING_FOR_USAGE_LIMIT, 9)
	frame, ok := memberActivityFrame("c1", &ev.Payload)
	require.True(t, ok)
	requireUserUpdate(t, frame, memberFrame("c1", reliantv1.ChatActivity_CHAT_ACTIVITY_WAITING_FOR_USAGE_LIMIT, 2))

	_, ok = memberActivityFrame("another-chat", &ev.Payload)
	assert.False(t, ok, "another chat's activity")
	ev.Payload.Data = json.RawMessage(`{"chat_id":"c1"}`)
	_, ok = memberActivityFrame("c1", &ev.Payload)
	assert.False(t, ok, "a payload that names no activity")
}

// requireNoFrameWithin requires the stream sends nothing but heartbeats for d.
func requireNoFrameWithin(t *testing.T, events <-chan *reliantv1.ChatStreamEvent, d time.Duration, why string) {
	t.Helper()
	timeout := time.After(d)
	for {
		select {
		case ev, open := <-events:
			require.True(t, open, "the stream ended after %s", why)
			require.NotNil(t, ev.GetHeartbeat(), "a frame after %s: %v", why, ev)
		case <-timeout:
			return
		}
	}
}
