// Copyright (c) 2026 Reliant Labs

package tools

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/integrations/chatattach"
	"github.com/reliant-labs/reliant/internal/integrations/httpaction"
)

// An attachment belongs to the end user its run acts for. Every file here is
// made the way a run makes one, in a chat of the end user named.
var toolEndUserCases = []struct {
	name       string
	chat, file string // the end user of the reading and the making chat
	ok         bool
}{
	{"its own end user's", "a", "a", true},
	{"no end user on either side", "", "", true},
	{"another end user's", "a", "b", false},
	{"an end user's, in a chat without one", "", "a", false},
	{"no end user's, in an end user's chat", "a", "", false},
}

func chatForEndUser(endUser string) *db.Chat {
	chat := &db.Chat{ID: "chat-1", UserID: "test-user"}
	if endUser != "" {
		chat.EndUserID = &endUser
	}
	return chat
}

func madeForEndUser(t *testing.T, repo *fakeAttachmentRepo, endUser, filename string, content []byte) string {
	t.Helper()
	repo.chat = chatForEndUser(endUser)
	id, err := chatattach.ForChat(repo, "chat-1").Save(context.Background(), httpaction.AttachmentFile{Filename: filename, Content: content})
	require.NoError(t, err)
	return id
}

// requireAsMissing is that refused says of id what missing says of the id no
// file has.
func requireAsMissing(t *testing.T, refused ToolResponse, id string, missing ToolResponse, missingID string) {
	t.Helper()
	require.True(t, refused.IsError, refused.Content)
	assert.Equal(t, strings.ReplaceAll(missing.Content, missingID, id), refused.Content, "answers as a missing file")
}

func TestReadAttachmentReadsTheRunsEndUsersFiles(t *testing.T) {
	t.Parallel()
	for _, tc := range toolEndUserCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			repo := newFakeAttachmentRepo()
			id := madeForEndUser(t, repo, tc.file, "notes.txt", []byte("the notes"))
			repo.chat = chatForEndUser(tc.chat)
			tool := &ReadAttachmentTool{repo: repo}

			resp, err := tool.Execute(createTestContext(t, "chat-1"), ReadAttachmentParams{AttachmentID: id})
			require.NoError(t, err)
			if tc.ok {
				assert.False(t, resp.IsError, resp.Content)
				assert.Contains(t, resp.Content, "the notes")
				return
			}
			missingID := uuid.NewString()
			missing, err := tool.Execute(createTestContext(t, "chat-1"), ReadAttachmentParams{AttachmentID: missingID})
			require.NoError(t, err)
			requireAsMissing(t, resp, id, missing, missingID)
		})
	}
}

func TestSaveAttachmentWritesTheRunsEndUsersFiles(t *testing.T) {
	t.Parallel()
	for _, tc := range toolEndUserCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			repo := newFakeAttachmentRepo()
			id := madeForEndUser(t, repo, tc.file, "shot.png", pngBytes)
			repo.chat = chatForEndUser(tc.chat)
			tool := &saveAttachmentTool{repo: repo}
			save := func(id string) (ToolResponse, *recordingDaemon) {
				written := &recordingDaemon{}
				ctx := saveAttachmentCtx(t).WithDaemon(written)
				ctx.ChatID = "chat-1"
				resp, err := tool.Execute(ctx, SaveAttachmentParams{AttachmentID: id, SaveTo: "out.png"})
				require.NoError(t, err)
				return resp, written
			}

			resp, written := save(id)
			if tc.ok {
				assert.False(t, resp.IsError, resp.Content)
				assert.Equal(t, pngBytes, written.content)
				return
			}
			assert.Nil(t, written.content, "nothing is written")
			missingID := uuid.NewString()
			missing, _ := save(missingID)
			requireAsMissing(t, resp, id, missing, missingID)
		})
	}
}

func TestGenerateVideoStartsFromTheRunsEndUsersImages(t *testing.T) {
	t.Parallel()
	for _, tc := range toolEndUserCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			for param, params := range map[string]func(id string) GenerateVideoParams{
				"reference_images": func(id string) GenerateVideoParams {
					return GenerateVideoParams{Prompt: "x", ReferenceImages: []string{id}}
				},
				"start_frame": func(id string) GenerateVideoParams { return GenerateVideoParams{Prompt: "x", StartFrame: id} },
			} {
				repo := newFakeAttachmentRepo()
				id := madeForEndUser(t, repo, tc.file, "frame.png", pngBytes)
				repo.chat = chatForEndUser(tc.chat)
				generator := &fakeVideoGenerator{caps: veoCaps()}
				tool := newVideoTool(repo, newFakeVideoJobs(), generator)

				resp, err := tool.Execute(videoCtx(t, "tc-"+param), params(id))
				require.NoError(t, err)
				if tc.ok {
					assert.False(t, resp.IsError, "%s: %s", param, resp.Content)
					continue
				}
				assert.Zero(t, generator.submits, "%s: nothing is submitted", param)
				missingID := uuid.NewString()
				missing, err := tool.Execute(videoCtx(t, "tc-missing-"+param), params(missingID))
				require.NoError(t, err)
				requireAsMissing(t, resp, id, missing, missingID)
			}
		})
	}
}

func TestGenerateVideoEditsTheRunsEndUsersClips(t *testing.T) {
	t.Parallel()
	for _, tc := range toolEndUserCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			repo, jobs := newFakeAttachmentRepo(), newFakeVideoJobs()
			repo.chat = chatForEndUser(tc.file)
			first, err := newVideoTool(repo, jobs, &fakeVideoGenerator{caps: omniCaps()}).
				Execute(videoCtx(t, "tc-first"), GenerateVideoParams{Prompt: "a marble rolling"})
			require.NoError(t, err)
			var made GenerateVideoOutput
			require.NoError(t, json.Unmarshal([]byte(first.Metadata), &made), first.Content)

			repo.chat = chatForEndUser(tc.chat)
			generator := &fakeVideoGenerator{caps: omniCaps()}
			tool := newVideoTool(repo, jobs, generator)
			resp, err := tool.Execute(videoCtx(t, "tc-edit"), GenerateVideoParams{Prompt: "slower", EditFrom: made.EditHandle})
			require.NoError(t, err)
			if tc.ok {
				assert.False(t, resp.IsError, resp.Content)
				return
			}
			assert.Zero(t, generator.submits, "nothing is submitted")
			missingID := uuid.NewString()
			missing, err := tool.Execute(videoCtx(t, "tc-edit-missing"), GenerateVideoParams{Prompt: "slower", EditFrom: missingID})
			require.NoError(t, err)
			requireAsMissing(t, resp, made.EditHandle, missing, missingID)
		})
	}
}

// Every tool that makes a file records the end user its run acts for, and
// makes none for a chat it cannot read.
func TestToolsStampTheRunsEndUser(t *testing.T) {
	t.Parallel()
	tools := map[string]func(t *testing.T, repo *fakeAttachmentRepo) ToolResponse{
		"generate_image": func(t *testing.T, repo *fakeAttachmentRepo) ToolResponse {
			tool := &generateImageTool{repo: repo, resolve: resolverFor(okGenerator())}
			resp, err := tool.Execute(createTestContext(t, "chat-1"), GenerateImageParams{Prompt: "a bicycle"})
			require.NoError(t, err)
			return resp
		},
		"generate_video": func(t *testing.T, repo *fakeAttachmentRepo) ToolResponse {
			tool := newVideoTool(repo, newFakeVideoJobs(), &fakeVideoGenerator{caps: veoCaps()})
			resp, err := tool.Execute(videoCtx(t, "tc-stamp"), GenerateVideoParams{Prompt: "x"})
			require.NoError(t, err)
			return resp
		},
		"present_image": func(t *testing.T, repo *fakeAttachmentRepo) ToolResponse {
			ctx := saveInChatCtx(t).WithDaemon(&imageFileDaemon{files: map[string][]byte{"/tmp/shot.png": pngOf(t, 4, 4)}})
			resp, err := (&presentImageTool{repo: &presentImageTestRepo{fakeAttachmentRepo: repo, chat: repo.chat}}).
				Execute(ctx, PresentImageParams{Paths: []string{"/tmp/shot.png"}})
			require.NoError(t, err)
			return resp
		},
	}
	for name, run := range tools {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			repo := newFakeAttachmentRepo()
			repo.chat = chatForEndUser("a")
			resp := run(t, repo)
			require.False(t, resp.IsError, resp.Content)
			require.Len(t, repo.stored, 1)
			for _, att := range repo.stored {
				assert.Equal(t, "test-user", att.UserID)
				assert.Equal(t, chatForEndUser("a").EndUserID, att.EndUserID)
				require.NotNil(t, att.MadeInChatID)
				assert.Equal(t, repo.chat.ID, *att.MadeInChatID)
			}

			unreadable := newFakeAttachmentRepo()
			unreadable.chat = nil
			resp = run(t, unreadable)
			assert.True(t, resp.IsError, resp.Content)
			assert.Empty(t, unreadable.stored)
		})
	}
}
