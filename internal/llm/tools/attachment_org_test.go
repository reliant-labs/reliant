package tools

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/ptr"
	"github.com/reliant-labs/reliant/internal/rctx"
)

// orgMembers is an authz.Membership: member[user+"/"+org] is a live
// membership, err fails every check. remove takes one away mid-test.
type orgMembers struct {
	mu     sync.Mutex
	member map[string]bool
	err    error
}

func membersOf(pairs ...string) *orgMembers {
	m := &orgMembers{member: map[string]bool{}}
	for _, p := range pairs {
		m.member[p] = true
	}
	return m
}

func (m *orgMembers) IsMember(_ context.Context, userID, orgID string) (bool, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.err != nil {
		return false, true, m.err
	}
	return m.member[userID+"/"+orgID], true, nil
}

func (m *orgMembers) remove(pair string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.member, pair)
}

func withMembership(tc *rctx.ToolContext, m authz.Membership) *rctx.ToolContext {
	if m != nil {
		tc.Context = authz.WithMembership(tc.Context, m)
	}
	return tc
}

// Every tool that makes an attachment stamps the org of the chat it ran in
// only when the owner is a live member of it at the moment the attachment is
// stored, the contract an upload keeps too. A chat row alone is never
// trusted: an owner who left, a membership that cannot be checked, or no
// membership wired at all stamps none, so an org-scoped read
// (store.GetAttachmentForUserInOrg) cannot take it.
func TestToolAttachmentsStampOnlyALiveMembersOrg(t *testing.T) {
	t.Parallel()

	inOrg := &db.Chat{ID: "chat-1", UserID: "test-user", OrgID: ptr.Of("org-1")}
	for _, tt := range []struct {
		name       string
		chat       *db.Chat
		membership func() authz.Membership
		want       *string
	}{
		{name: "a member", chat: inOrg, membership: func() authz.Membership { return membersOf("test-user/org-1") }, want: ptr.Of("org-1")},
		{name: "an owner who left the org", chat: inOrg, membership: func() authz.Membership { return membersOf("test-user/org-2") }},
		{name: "a membership check that errors", chat: inOrg, membership: func() authz.Membership {
			m := membersOf("test-user/org-1")
			m.err = errors.New("control plane unreachable")
			return m
		}},
		{name: "a deployment with no orgs", chat: inOrg, membership: func() authz.Membership { return authz.NoOrgs{} }},
		{name: "no membership wired", chat: inOrg, membership: func() authz.Membership { return nil }},
		{name: "a chat in no org", chat: &db.Chat{UserID: "test-user"}, membership: func() authz.Membership { return membersOf("test-user/org-1") }},
		{name: "a blank org", chat: &db.Chat{UserID: "test-user", OrgID: ptr.Of("")}, membership: func() authz.Membership { return membersOf("test-user/") }},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			t.Run("generate_image", func(t *testing.T) {
				repo := newFakeAttachmentRepo()
				repo.chat = tt.chat
				tool := &generateImageTool{repo: repo, resolve: resolverFor(okGenerator())}
				resp, err := tool.Execute(withMembership(generateImageCtx(t), tt.membership()), GenerateImageParams{Prompt: "a red bicycle"})
				require.NoError(t, err)
				require.False(t, resp.IsError, resp.Content)
				var output GenerateImageOutput
				require.NoError(t, json.Unmarshal([]byte(resp.Metadata), &output))
				require.NotNil(t, repo.stored[output.AttachmentID])
				assert.Equal(t, tt.want, repo.stored[output.AttachmentID].OrgID)
			})

			t.Run("generate_video", func(t *testing.T) {
				repo := newFakeAttachmentRepo()
				repo.chat = tt.chat
				tool := newVideoTool(repo, newFakeVideoJobs(), &fakeVideoGenerator{caps: veoCaps()})
				resp, err := tool.Execute(withMembership(videoCtx(t, "tc-org"), tt.membership()), GenerateVideoParams{Prompt: "x"})
				require.NoError(t, err)
				require.False(t, resp.IsError, resp.Content)
				var output GenerateVideoOutput
				require.NoError(t, json.Unmarshal([]byte(resp.Metadata), &output))
				require.NotNil(t, repo.stored[output.AttachmentID])
				assert.Equal(t, tt.want, repo.stored[output.AttachmentID].OrgID)
			})

			t.Run("present_image", func(t *testing.T) {
				repo := newFakeAttachmentRepo()
				tool := &presentImageTool{repo: &presentImageTestRepo{fakeAttachmentRepo: repo, chat: tt.chat}}
				ctx := saveAttachmentCtx(t)
				ctx.ChatID = "active-chat"
				ctx = ctx.WithDaemon(&imageFileDaemon{files: map[string][]byte{"/tmp/shot.png": pngOf(t, 4, 4)}})
				resp, err := tool.Execute(withMembership(ctx, tt.membership()), PresentImageParams{Paths: []string{"/tmp/shot.png"}})
				require.NoError(t, err)
				require.False(t, resp.IsError, resp.Content)
				var output PresentImageOutput
				require.NoError(t, json.Unmarshal([]byte(resp.Metadata), &output))
				require.Len(t, output.AttachmentIDs, 1)
				assert.Equal(t, tt.want, repo.stored[output.AttachmentIDs[0]].OrgID)
			})
		})
	}
}

// A clip is stored when its render finishes, which can be long after it was
// asked for. Membership is checked then: an owner removed from the chat's org
// while the job ran gets a clip stamped with none.
func TestGenerateVideo_OwnerRemovedBeforeTheJobFinishesStampsNone(t *testing.T) {
	t.Parallel()

	members := membersOf("test-user/org-1")
	repo := newFakeAttachmentRepo()
	repo.chat = &db.Chat{ID: "chat-1", UserID: "test-user", OrgID: ptr.Of("org-1")}
	generator := &fakeVideoGenerator{caps: veoCaps(), pollsUntil: 2, onFirstPoll: func() { members.remove("test-user/org-1") }}
	tool := newVideoTool(repo, newFakeVideoJobs(), generator)

	resp, err := tool.Execute(withMembership(videoCtx(t, "tc-removed"), members), GenerateVideoParams{Prompt: "x"})
	require.NoError(t, err)
	require.False(t, resp.IsError, resp.Content)
	var output GenerateVideoOutput
	require.NoError(t, json.Unmarshal([]byte(resp.Metadata), &output))
	att := repo.stored[output.AttachmentID]
	require.NotNil(t, att, "the clip is still stored for its owner")
	assert.Nil(t, att.OrgID, "an owner removed while the job ran is not stamped with the org")
}
