// Copyright (c) 2025 Reliant Labs
package handlers

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/types/known/structpb"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/integrations/catalog"
	"github.com/reliant-labs/reliant/internal/integrations/httpaction"
	"github.com/reliant-labs/reliant/internal/integrations/manifest"
	"github.com/reliant-labs/reliant/internal/netguard"
	"github.com/reliant-labs/reliant/internal/temporal/temporaltest"
	"github.com/reliant-labs/reliant/internal/workflow/runtime/activities/types"
)

// actionAttachmentStore is chatattach.Store over one chat and a map.
type actionAttachmentStore struct {
	chat        *db.Chat
	attachments map[string]*db.Attachment
}

// GetAttachmentsForChat answers every row for every chat: which of them a run
// may name is store.GetAttachmentsForChat's, tested on a real database.
func (s *actionAttachmentStore) GetAttachmentsForChat(_ context.Context, _ string, ids []string) (map[string]*db.Attachment, error) {
	found := map[string]*db.Attachment{}
	for _, id := range ids {
		if att := s.attachments[id]; att != nil {
			found[id] = att
		}
	}
	return found, nil
}

func (*actionAttachmentStore) ChatRunNamesEndUser(context.Context, string) (bool, error) {
	return false, nil
}

func (s *actionAttachmentStore) GetChat(_ context.Context, id string) (*db.Chat, error) {
	if s.chat != nil && s.chat.ID == id {
		return s.chat, nil
	}
	return nil, nil
}

func (s *actionAttachmentStore) GetAttachment(_ context.Context, id string) (*db.Attachment, error) {
	return s.attachments[id], nil
}

func (s *actionAttachmentStore) CreateAttachment(_ context.Context, a *db.Attachment) error {
	s.attachments[a.ID] = a
	return nil
}

// An action node in a run with a chat hands its executor that chat's
// attachments, bound to the chat's owner: the owner's attachment opens, and
// what the executor saves is the owner's. A run with no chat gets none.
func TestActionNodeHandsExecutorTheChatOwnersAttachments(t *testing.T) {
	t.Parallel()

	m, err := manifest.Parse([]byte(signManifest), manifest.TrustCurated)
	require.NoError(t, err)
	store := &actionAttachmentStore{
		chat: &db.Chat{ID: "chat-1", UserID: "alice"},
		attachments: map[string]*db.Attachment{
			"alices": {ID: "alices", UserID: "alice", Filename: "q3.pdf", MimeType: "application/pdf", Content: []byte("%PDF")},
			"bobs":   {ID: "bobs", UserID: "bob", Filename: "x.txt", Content: []byte("x")},
		},
	}
	var sites []httpaction.Attachments
	var opened *httpaction.AttachmentFile
	var otherErr error
	var savedID string
	reg := httpaction.NewExecutorRegistry()
	require.NoError(t, reg.Register("signer.sign", func(ctx context.Context, call httpaction.ExecutorCall) (*httpaction.Result, error) {
		sites = append(sites, call.Site.Attachments)
		if call.Site.Attachments != nil {
			var err error
			if opened, err = call.Site.Attachments.Open(ctx, "alices", 0); err != nil {
				return nil, err
			}
			_, otherErr = call.Site.Attachments.Open(ctx, "bobs", 0)
			if savedID, err = call.Site.Attachments.Save(ctx, httpaction.AttachmentFile{Filename: "a.txt", Content: []byte("a")}); err != nil {
				return nil, err
			}
		}
		return &httpaction.Result{StatusCode: 200, Data: map[string]any{"signature": "s"}}, nil
	}))
	a := NewActionActivityWith(catalog.New([]*reliantv1.IntegrationManifest{m}),
		httpaction.NewRunner(netguard.New()).WithExecutors(reg), staticCred{id: "conn_s", secret: "k"}).WithAttachments(store)

	node := &reliantv1.Node{Id: "sign", Type: "action", Args: &reliantv1.Node_Action{Action: &reliantv1.ActionArgs{
		Uses: &reliantv1.CelString{Value: &reliantv1.CelString_Literal{Literal: "signer/sign@1"}},
		With: map[string]*structpb.Value{"text": structpb.NewStringValue("hello")},
	}}}
	var suite temporaltest.WorkflowTestSuite
	env := suite.NewTestActivityEnvironment()
	env.RegisterActivity(a.Execute)
	for _, chatID := range []string{"chat-1", ""} {
		val, err := env.ExecuteActivity(a.Execute, types.ActivityInput{Runtime: types.RuntimeContext{WorkflowID: "run-1", StepID: "sign", ChatID: chatID}, Node: node})
		require.NoError(t, err)
		var out reliantv1.ActionOutput
		require.NoError(t, val.Get(&out))
		require.False(t, out.GetIsError(), out.GetContent())
	}

	require.Len(t, sites, 2)
	require.NotNil(t, sites[0], "a run in a chat has its attachments")
	assert.Nil(t, sites[1], "a run with no chat has none")
	require.NotNil(t, opened)
	assert.Equal(t, []byte("%PDF"), opened.Content)
	assert.ErrorIs(t, otherErr, httpaction.ErrAttachmentNotFound)
	require.Contains(t, store.attachments, savedID)
	assert.Equal(t, "alice", store.attachments[savedID].UserID)
}
