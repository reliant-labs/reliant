package chat

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/orgs"
	"github.com/reliant-labs/reliant/internal/ptr"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
)

func opening(r *pb.StartChatRequest) { r.Messages[0].Content = core.PhoneChatOpening }

// A phone chat is one its start says is, or one an older app starts with its
// fixed message alone. That sentence anywhere else marks nothing.
func TestStartChat_PhoneChat(t *testing.T) {
	e := newStartDaemonEnv(t)
	for name, tc := range map[string]struct {
		mutate func(*pb.StartChatRequest)
		phone  bool
	}{
		"a typed chat":              {func(*pb.StartChatRequest) {}, false},
		"marked":                    {func(r *pb.StartChatRequest) { r.PhoneChat = true }, true},
		"marked, without a project": {func(r *pb.StartChatRequest) { r.PhoneChat, r.GeneralChat, r.ProjectId, r.Workflow = true, true, "", "" }, true},
		"an older app's":            {opening, true},
		"an older app's, without a project": {func(r *pb.StartChatRequest) {
			opening(r)
			r.GeneralChat, r.ProjectId, r.Workflow = true, "", ""
		}, true},
		"titled like one":        {func(r *pb.StartChatRequest) { r.Title = ptr.Of("Voice call · Dec 23, 9:05 AM") }, false},
		"more than the sentence": {func(r *pb.StartChatRequest) { r.Messages[0].Content = core.PhoneChatOpening + " Why?" }, false},
		"beside another message": {func(r *pb.StartChatRequest) {
			opening(r)
			r.Messages = append(r.Messages, &pb.InputMessage{Role: pb.MessageRole_MESSAGE_ROLE_USER, Content: "hello"})
		}, false},
	} {
		t.Run(name, func(t *testing.T) {
			resp, err := e.start(t, tc.mutate)
			require.NoError(t, err)
			assert.Equal(t, tc.phone, resp.Msg.GetChat().GetPhoneChat())
			stored, err := store.GetChat(e.ctx, e.repo.ORM(), resp.Msg.GetChat().GetId())
			require.NoError(t, err)
			assert.Equal(t, tc.phone, stored.PhoneChat)
		})
	}
	for name, mutate := range map[string]func(*pb.StartChatRequest){
		"an existing chat":   func(r *pb.StartChatRequest) { r.ChatId = ptr.Of(uuid.NewString()) },
		"a builder test":     func(r *pb.StartChatRequest) { r.BuilderTest = ptr.Of(true) },
		"a command-line run": func(r *pb.StartChatRequest) { r.CliRun = ptr.Of(true) },
	} {
		_, err := e.start(t, func(r *pb.StartChatRequest) { r.PhoneChat = true; mutate(r) })
		assert.True(t, svcerr.IsInvalidArgument(err), "%s: %v", name, err)
	}
}

// markPhoneChats runs the marking of older chats to its end.
func markPhoneChats(t *testing.T, repo *db.TestDB) (marked int) {
	t.Helper()
	for after := ""; ; {
		last, n, err := store.MarkPhoneChats(t.Context(), repo.ORM(), after, 100)
		require.NoError(t, err)
		marked += n
		if last == "" {
			return marked
		}
		after = last
	}
}

// What the marking looks for is what a start leaves: a call an older server
// created is found, and a typed chat beside it is not.
func TestMarkPhoneChats_FindsAStartedCall(t *testing.T) {
	e := newStartDaemonEnv(t)
	call, err := e.start(t, opening)
	require.NoError(t, err)
	typed, err := e.start(t, nil)
	require.NoError(t, err)
	_, err = e.repo.ORM().Bun().NewRaw(`UPDATE chats SET phone_chat = false`).Exec(e.ctx)
	require.NoError(t, err)

	assert.Equal(t, 1, markPhoneChats(t, e.repo))
	for id, want := range map[string]bool{call.Msg.GetChat().GetId(): true, typed.Msg.GetChat().GetId(): false} {
		stored, err := store.GetChat(e.ctx, e.repo.ORM(), id)
		require.NoError(t, err)
		assert.Equal(t, want, stored.PhoneChat)
	}
	assert.Zero(t, markPhoneChats(t, e.repo))
}

func TestMarkPhoneChats_OpeningBesideOtherMaterial(t *testing.T) {
	e := newStartDaemonEnv(t)
	attachment := uuid.NewString()
	require.NoError(t, rowreads.Of(e.repo).CreateAttachment(e.ctx, &db.Attachment{
		ID: attachment, UserID: "test-user", Filename: "note.png", MimeType: "image/png", AttachmentType: "image", Content: []byte("note"),
	}))
	var ids []string
	for _, mutate := range []func(*pb.StartChatRequest){
		func(r *pb.StartChatRequest) { r.Attachments = []string{attachment} },
		func(r *pb.StartChatRequest) {
			r.Messages = append(r.Messages, &pb.InputMessage{Role: pb.MessageRole_MESSAGE_ROLE_USER, Content: "hello"})
		},
	} {
		resp, err := e.start(t, func(r *pb.StartChatRequest) { opening(r); mutate(r) })
		require.NoError(t, err)
		require.False(t, resp.Msg.GetChat().GetPhoneChat())
		ids = append(ids, resp.Msg.GetChat().GetId())
	}
	assert.Zero(t, markPhoneChats(t, e.repo))
	for _, id := range ids {
		stored, err := store.GetChat(e.ctx, e.repo.ORM(), id)
		require.NoError(t, err)
		assert.False(t, stored.PhoneChat)
	}
}

// Nothing changes the mark: not a rename, nor the sentence typed later.
func TestPhoneChatMarkIsFixed(t *testing.T) {
	e := newStartDaemonEnv(t)
	resp, err := e.start(t, func(r *pb.StartChatRequest) { r.PhoneChat = true })
	require.NoError(t, err)
	id := resp.Msg.GetChat().GetId()
	chat, err := store.GetChat(e.ctx, e.repo.ORM(), id)
	require.NoError(t, err)
	chat.Title, chat.PhoneChat = "Renamed", false
	require.NoError(t, store.SaveChat(e.ctx, e.repo.ORM(), chat))
	chat, err = store.GetChat(e.ctx, e.repo.ORM(), id)
	require.NoError(t, err)
	assert.Equal(t, "Renamed", chat.Title)
	assert.True(t, chat.PhoneChat)
}

// The server knows an older app's phone chat by the app's own sentence.
func TestPhoneChatOpeningIsTheApps(t *testing.T) {
	source, err := os.ReadFile("../../../frontends/web/src/components/Voice/voiceChat.ts")
	require.NoError(t, err)
	assert.Contains(t, string(source), fmt.Sprintf("export const VOICE_CHAT_BOOTSTRAP = %q;", core.PhoneChatOpening))
}

type phoneListEnv struct {
	*startDaemonEnv
	base time.Time
}

func newPhoneListEnv(t *testing.T) *phoneListEnv {
	return &phoneListEnv{startDaemonEnv: newStartDaemonEnv(t), base: time.Date(2026, 12, 23, 9, 0, 0, 0, time.UTC)}
}

func (e *phoneListEnv) add(t *testing.T, id string, phone bool, minute int, state db.ChatState) {
	t.Helper()
	at := e.base.Add(time.Duration(minute) * time.Minute)
	require.NoError(t, rowreads.Of(e.repo).CreateChat(e.ctx, &db.Chat{
		ID: id, Title: "needle " + id, ProjectID: e.projectID, UserID: "test-user", PhoneChat: phone, Origin: db.ChatOriginUser,
		State: state, CreatedAt: at, UpdatedAt: at, LastActive: at,
	}))
}

func (e *phoneListEnv) touch(t *testing.T, id string, minute int) {
	t.Helper()
	_, err := e.repo.ORM().Bun().NewRaw(`UPDATE chats SET last_active = ? WHERE id = ?`, e.base.Add(time.Duration(minute)*time.Minute), id).Exec(e.ctx)
	require.NoError(t, err)
}

func (e *phoneListEnv) page(t *testing.T, kind core.ChatKind, limit int32, token string) ([]string, string) {
	t.Helper()
	req := &pb.ListChatsRequest{Kind: kind, Limit: &limit}
	if token != "" {
		req.PageToken = &token
	}
	resp, err := e.svc.ListChats(e.ctx, connect.NewRequest(req))
	require.NoError(t, err)
	require.LessOrEqual(t, len(resp.Msg.GetChats()), int(limit))
	return chatIDs(resp.Msg.GetChats()), resp.Msg.GetNextPageToken()
}

func chatIDs(chats []*pb.Chat) []string {
	ids := make([]string, len(chats))
	for i, c := range chats {
		ids[i] = c.GetId()
	}
	return ids
}

// Text and phone chats list apart, in every list, and together without a kind.
// The kind applies before the limit.
func TestChatLists_ByKind(t *testing.T) {
	e := newPhoneListEnv(t)
	for i := range 6 {
		e.add(t, fmt.Sprintf("phone-%d", i), true, 100+i, db.ChatStateIdle)
	}
	e.add(t, "text-0", false, 1, db.ChatStateIdle)
	e.add(t, "text-1", false, 2, db.ChatStateIdle)
	e.add(t, "phone-old", true, 3, db.ChatStateArchived)
	e.add(t, "text-old", false, 4, db.ChatStateArchived)

	text, _ := e.page(t, core.ChatKindText, 2, "")
	assert.Equal(t, []string{"text-1", "text-0"}, text)
	phone, _ := e.page(t, core.ChatKindPhone, 10, "")
	assert.Equal(t, []string{"phone-5", "phone-4", "phone-3", "phone-2", "phone-1", "phone-0"}, phone)
	both, _ := e.page(t, core.ChatKindAny, 10, "")
	assert.Equal(t, append(slices.Clone(phone), text...), both)

	for kind, want := range map[core.ChatKind][2]int{core.ChatKindAny: {10, 2}, core.ChatKindText: {3, 1}, core.ChatKindPhone: {7, 1}} {
		found, err := e.svc.SearchChats(e.ctx, connect.NewRequest(&pb.SearchChatsRequest{Query: "needle", Kind: kind}))
		require.NoError(t, err)
		assert.Len(t, found.Msg.GetChats(), want[0], "search %s", kind)
		archived, err := e.svc.ListArchivedChats(e.ctx, connect.NewRequest(&pb.ListArchivedChatsRequest{Kind: kind}))
		require.NoError(t, err)
		assert.Len(t, archived.Msg.GetChats(), want[1], "archive %s", kind)
		for _, c := range archived.Msg.GetChats() {
			assert.True(t, kind == core.ChatKindAny || c.GetChat().GetPhoneChat() == (kind == core.ChatKindPhone))
		}
	}

	unknown := core.ChatKind(9)
	_, err := e.svc.ListChats(e.ctx, connect.NewRequest(&pb.ListChatsRequest{Kind: unknown}))
	assert.True(t, svcerr.IsInvalidArgument(err), "%v", err)
	_, err = e.svc.SearchChats(e.ctx, connect.NewRequest(&pb.SearchChatsRequest{Query: "needle", Kind: unknown}))
	assert.True(t, svcerr.IsInvalidArgument(err), "%v", err)
	_, err = e.svc.ListArchivedChats(e.ctx, connect.NewRequest(&pb.ListArchivedChatsRequest{Kind: unknown}))
	assert.True(t, svcerr.IsInvalidArgument(err), "%v", err)
}

// Read page by page, the list holds every chat in its order, chats active at
// the same moment included. One page that holds them all is the last.
func TestListChats_Pages(t *testing.T) {
	e := newPhoneListEnv(t)
	for i := range 7 {
		e.add(t, fmt.Sprintf("p-%d", i), true, 10*(i/2), db.ChatStateIdle) // pairs share a moment
	}
	all, next := e.page(t, core.ChatKindPhone, 7, "")
	assert.Equal(t, []string{"p-6", "p-5", "p-4", "p-3", "p-2", "p-1", "p-0"}, all)
	assert.Empty(t, next, "a page that holds them all is the last")

	seen, token := e.page(t, core.ChatKindPhone, 3, "")
	for pages := 1; token != ""; pages++ {
		require.Less(t, pages, 10, "paging did not end")
		var ids []string
		ids, token = e.page(t, core.ChatKindPhone, 3, token)
		seen = append(seen, ids...)
	}
	assert.Equal(t, all, seen[:7], "down to the least recently active")
	assert.Equal(t, []string{"p-6"}, seen[7:], "then what may have moved since the first page")

	for _, token := range []string{"nonsense", "ZG93bg", "c2lkZXdheXN8MHwwfHg"} {
		_, err := e.svc.ListChats(e.ctx, connect.NewRequest(&pb.ListChatsRequest{PageToken: &token}))
		assert.True(t, svcerr.IsInvalidArgument(err), "%q: %v", token, err)
	}
}

func TestListChats_PagesDoNotDiscloseDeniedChats(t *testing.T) {
	e := newPhoneListEnv(t)
	// The caller has left every org; their unassigned chats remain visible.
	e.ctx = authz.WithMembership(e.ctx, orgs.New(orgSource{}))
	for i := range 9 {
		id := fmt.Sprintf("denied-%d", i)
		e.add(t, id, true, i*10, db.ChatStateIdle)
		_, err := e.repo.ORM().Bun().NewRaw(`UPDATE chats SET org_id = 'left-org' WHERE id = ?`, id).Exec(e.ctx)
		require.NoError(t, err)
	}
	for _, minute := range []int{5, 25, 45, 65} {
		e.add(t, fmt.Sprintf("visible-%d", minute), true, minute, db.ChatStateIdle)
	}
	seen := map[string]bool{}
	token := ""
	for pages := 0; ; pages++ {
		require.Less(t, pages, 12)
		ids, next := e.page(t, core.ChatKindPhone, 1, token)
		for _, id := range ids {
			require.Contains(t, id, "visible-")
			seen[id] = true
		}
		if next == "" {
			break
		}
		decoded, err := decodeChatPage(next)
		require.NoError(t, err)
		cursor := decoded.before
		if cursor == nil {
			cursor = decoded.since
		}
		require.NotNil(t, cursor)
		require.NotContains(t, cursor.ChatID, "denied-")
		for i := range 9 {
			deniedAt := e.base.Add(time.Duration(i*10) * time.Minute)
			require.False(t, deniedAt.Equal(cursor.LastActive), "denied cursor activity")
			require.False(t, deniedAt.Equal(decoded.top), "denied newest activity")
		}
		token = next
	}
	require.Len(t, seen, 4)

	// An entirely denied list returns neither rows nor a cursor.
	_, err := e.repo.ORM().Bun().NewRaw(`UPDATE chats SET org_id = 'left-org'`).Exec(e.ctx)
	require.NoError(t, err)
	ids, next := e.page(t, core.ChatKindPhone, 1, "")
	require.Empty(t, ids)
	require.Empty(t, next)
}

// orgMembers is a membership that counts what it is asked.
type orgMembers struct {
	left map[string]bool
	down bool
	asks int
}

func (m *orgMembers) IsMember(_ context.Context, _, orgID string) (member, ok bool, err error) {
	m.asks++
	if m.down {
		return false, true, errors.New("control plane is down")
	}
	return !m.left[orgID], true, nil
}

// countedLists counts the reads one list costs.
type countedLists struct {
	ChatLists
	lists, orgs int
}

func (c *countedLists) ListChats(ctx context.Context, f db.ChatFilters) ([]*db.Chat, error) {
	c.lists++
	return c.ChatLists.ListChats(ctx, f)
}

func (c *countedLists) ListChatOrgs(ctx context.Context, userID string, limit int) ([]string, error) {
	c.orgs++
	return c.ChatLists.ListChatOrgs(ctx, userID, limit)
}

func (e *phoneListEnv) setOrg(t *testing.T, orgID, where string) {
	t.Helper()
	_, err := e.repo.ORM().Bun().NewRaw(`UPDATE chats SET org_id = ? WHERE `+where, orgID).Exec(e.ctx)
	require.NoError(t, err)
}

// Someone who loses an org between two pages gets every chat still theirs, once
// on the way down, and no page or token tells of the org's.
func TestListChats_AccessLostBetweenPages(t *testing.T) {
	e := newPhoneListEnv(t)
	var mine []string
	theirs := map[string]time.Time{}
	for i := range 12 {
		id := fmt.Sprintf("p-%02d", i)
		e.add(t, id, true, 10*i, db.ChatStateIdle)
		if i%3 == 0 {
			mine = append(mine, id)
		} else {
			theirs[id] = e.base.Add(time.Duration(10*i) * time.Minute)
		}
	}
	e.setOrg(t, "acme", `id NOT IN ('p-00','p-03','p-06','p-09')`)
	base := e.ctx
	for limit := int32(1); limit <= 4; limit++ {
		for leaveAfter := 1; leaveAfter <= 4; leaveAfter++ {
			t.Run(fmt.Sprintf("pages of %d, left after %d", limit, leaveAfter), func(t *testing.T) {
				members := &orgMembers{left: map[string]bool{}}
				e.ctx = authz.WithMembership(base, members)
				down := map[string]int{}
				token := ""
				for page := 1; ; page++ {
					require.Less(t, page, 40, "paging did not end")
					up := false
					if token != "" {
						at, err := decodeChatPage(token)
						require.NoError(t, err)
						up = at.since != nil
					}
					ids, next := e.page(t, core.ChatKindPhone, limit, token)
					for _, id := range ids {
						if members.left["acme"] {
							assert.NotContains(t, theirs, id)
						}
						if !up {
							down[id]++
						}
					}
					if next == "" {
						break
					}
					if members.left["acme"] {
						at, err := decodeChatPage(next)
						require.NoError(t, err)
						if at.before != nil {
							assert.Contains(t, mine, at.before.ChatID)
						} else if at.since.ChatID != "" {
							assert.Contains(t, mine, at.since.ChatID)
						}
					}
					token = next
					if page == leaveAfter {
						members.left["acme"] = true
					}
				}
				for _, id := range mine {
					assert.Equal(t, 1, down[id], "%s on the way down", id)
				}
				for id, n := range down {
					assert.Equal(t, 1, n, "%s came twice on the way down", id)
				}
			})
		}
	}
}

// However many chats are denied, a page costs two reads of the list, one of the
// orgs, and one membership question for each org.
func TestListChats_ManyDeniedChatsCostNoMore(t *testing.T) {
	e := newPhoneListEnv(t)
	for i := range 300 {
		e.add(t, fmt.Sprintf("theirs-%03d", i), true, 10+i, db.ChatStateIdle)
	}
	e.setOrg(t, "acme", `id < 'theirs-150'`)
	e.setOrg(t, "globex", `id >= 'theirs-150'`)
	for i := range 3 {
		e.add(t, fmt.Sprintf("mine-%d", i), true, i, db.ChatStateIdle)
	}
	base, lists := e.ctx, e.svc.chatLists()
	ask := func(members *orgMembers, limit int32, token string) (*countedLists, *pb.ListChatsResponse, error) {
		counted := &countedLists{ChatLists: lists}
		e.svc.deps.ChatLists = counted
		req := &pb.ListChatsRequest{Kind: core.ChatKindPhone, Limit: &limit}
		if token != "" {
			req.PageToken = &token
		}
		resp, err := e.svc.ListChats(authz.WithMembership(base, members), connect.NewRequest(req))
		if err != nil {
			return counted, nil, err
		}
		return counted, resp.Msg, nil
	}
	for _, limit := range []int32{1, 2, 100} {
		members := &orgMembers{left: map[string]bool{"acme": true, "globex": true}}
		counted, page, err := ask(members, limit, "")
		require.NoError(t, err)
		assert.Equal(t, []string{"mine-2", "mine-1", "mine-0"}[:min(limit, 3)], chatIDs(page.GetChats()))
		assert.Equal(t, limit < 3, page.GetNextPageToken() != "", "a list that goes on says so")
		assert.Equal(t, 2, counted.lists, "reads of the list, pages of %d", limit)
		assert.Equal(t, 1, counted.orgs)
		assert.Equal(t, 2, members.asks, "one question for each org")
	}

	// A list with nothing denied costs one read, as it always did.
	members := &orgMembers{}
	counted, first, err := ask(members, 100, "")
	require.NoError(t, err)
	assert.Equal(t, 1, counted.lists)
	assert.Zero(t, counted.orgs)

	// A membership nobody can check fails the page, first or later: left out,
	// the org's chats would be missed and the list look whole.
	for _, token := range []string{"", first.GetNextPageToken()} {
		members := &orgMembers{down: true}
		counted, _, err := ask(members, 100, token)
		assert.True(t, svcerr.IsUnavailable(err), "%v", err)
		assert.LessOrEqual(t, members.asks, 2, "a failure is not asked again")
		assert.LessOrEqual(t, counted.lists, 2)
	}
}

// A chat that becomes active while the list is read leaves the pages still to
// come. It is listed all the same, however often it moves, and so is a chat
// started meanwhile.
func TestListChats_PagesMissNoChatThatMoves(t *testing.T) {
	e := newPhoneListEnv(t)
	var want []string
	for i := range 9 {
		id := fmt.Sprintf("p-%d", i)
		e.add(t, id, true, i, db.ChatStateIdle)
		want = append(want, id)
	}
	seen := map[string]bool{}
	read := func(token string) string {
		ids, next := e.page(t, core.ChatKindPhone, 2, token)
		for _, id := range ids {
			seen[id] = true
		}
		return next
	}
	token := read("") // p-8, p-7
	e.touch(t, "p-0", 60)
	token = read(token) // p-6, p-5
	e.touch(t, "p-1", 61)
	e.add(t, "p-new", true, 62, db.ChatStateIdle)
	want = append(want, "p-new")
	for pages := 0; token != ""; pages++ {
		require.Less(t, pages, 20, "paging did not end")
		token = read(token)
		if pages < 3 {
			e.touch(t, "p-0", 63+pages) // and again
		}
	}
	for _, id := range want {
		assert.True(t, seen[id], "%s was missed", id)
	}
	assert.Len(t, seen, len(want))
}
