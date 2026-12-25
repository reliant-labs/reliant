// Copyright (c) 2026 Reliant Labs
package tools

import (
	"encoding/binary"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/integrations/chatattach"
	"github.com/reliant-labs/reliant/internal/rctx"
)

const attachFileTestChat = "chat-8cd5"

func attachFileRun(t *testing.T, files map[string][]byte, sizes map[string]int64, params AttachFileParams) (*presentImageTestRepo, ToolResponse, *rctx.ToolContext) {
	t.Helper()
	repo := &presentImageTestRepo{fakeAttachmentRepo: newFakeAttachmentRepo(), chat: &db.Chat{ID: attachFileTestChat, UserID: "chat-owner"}}
	ctx := saveAttachmentCtx(t) // workspace /workspace, caller test-user
	ctx.ChatID = attachFileTestChat
	ctx = ctx.WithDaemon(&imageFileDaemon{files: files, sizes: sizes, dirs: map[string]bool{"/workspace/out": true}})
	resp, err := (&attachFileTool{repo: repo}).Execute(ctx, params)
	require.NoError(t, err)
	return repo, resp, ctx
}

// The whole point: a file the agent wrote becomes an attachment id that the
// Gmail MCP executor's read (chatattach.Open, the same call resolveParams
// makes) accepts in the same chat, byte for byte, and the bytes never reach
// the model's side of the result.
func TestAttachFile_AFileTheAgentWroteBecomesAnAttachmentGmailCanSend(t *testing.T) {
	report := []byte("# Weekly report\n\nSECRET-BODY-MARKER: numbers went up.\n")
	pdf := append([]byte("%PDF-1.7\n"), make([]byte, 64)...)
	for _, tc := range []struct {
		name, path, repoParam, wantPath, wantName, wantMIME string
		data                                                []byte
		filename                                            string
	}{
		{name: "relative to the workspace", path: "reports/weekly.md", data: report,
			wantPath: "/workspace/reports/weekly.md", wantName: "weekly.md", wantMIME: "text/markdown"},
		{name: "in the chat's scratch directory", path: "/home/u/.reliant/scratch/" + attachFileTestChat + "/agent-1/report.pdf", data: pdf,
			wantPath: "/home/u/.reliant/scratch/" + attachFileTestChat + "/agent-1/report.pdf", wantName: "report.pdf", wantMIME: "application/pdf"},
		{name: "renamed for the recipient", path: "/workspace/out.csv", data: []byte("a,b\n1,2\n"), filename: "Q4 numbers.csv",
			wantPath: "/workspace/out.csv", wantName: "Q4 numbers.csv", wantMIME: "text/csv"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo, resp, ctx := attachFileRun(t, map[string][]byte{tc.wantPath: tc.data}, nil,
				AttachFileParams{Path: tc.path, Repo: tc.repoParam, Filename: tc.filename})
			require.False(t, resp.IsError, resp.Content)

			var out AttachFileOutput
			require.NoError(t, json.Unmarshal([]byte(resp.Metadata), &out))
			assert.Equal(t, tc.wantPath, out.Path)
			assert.Equal(t, tc.wantName, out.Filename)
			assert.Equal(t, tc.wantMIME, out.MimeType)
			assert.Equal(t, len(tc.data), out.Size)
			assert.NotContains(t, resp.Content, "SECRET-BODY-MARKER", "the file's bytes never pass through the model")
			assert.NotContains(t, resp.Metadata, "SECRET-BODY-MARKER")
			assert.NotContains(t, resp.Metadata, "attachment_ids", "not a timeline attachment")
			assert.Contains(t, resp.Content, out.AttachmentID)
			assert.Contains(t, resp.Content, "gmail__send_message")

			stored := repo.stored[out.AttachmentID]
			require.NotNil(t, stored)
			assert.Equal(t, "chat-owner", stored.UserID, "owned by the chat's owner, never the context identity")
			assert.Equal(t, tc.data, stored.Content)

			// What the Gmail MCP executor does with attachments[].attachment_id.
			f, err := chatattach.ForChat(repo, ctx.ChatID).Open(ctx.Context, out.AttachmentID, 25<<20)
			require.NoError(t, err)
			assert.Equal(t, tc.data, f.Content)
			assert.Equal(t, tc.wantName, f.Filename)
			assert.Equal(t, tc.wantMIME, f.MimeType)
		})
	}
}

// Only the workspace and the chat's own scratch directory are readable, and
// what is refused stores nothing.
func TestAttachFile_RefusesFilesOutsideTheWorkspaceAndScratch(t *testing.T) {
	for _, path := range []string{
		"/home/u/.ssh/id_rsa",
		"/workspace/../etc/passwd",
		"../outside.txt",
		"/home/u/.reliant/scratch/another-chat/report.md",
		"/home/u/.reliant/scratch/" + attachFileTestChat + "-suffix/report.md",
		"/workspace-evil/report.md",
	} {
		t.Run(path, func(t *testing.T) {
			repo, resp, _ := attachFileRun(t, map[string][]byte{
				"/home/u/.ssh/id_rsa": []byte("key"), "/etc/passwd": []byte("root"), "/outside.txt": []byte("x"),
				"/home/u/.reliant/scratch/another-chat/report.md":                      []byte("x"),
				"/home/u/.reliant/scratch/" + attachFileTestChat + "-suffix/report.md": []byte("x"),
				"/workspace-evil/report.md":                                            []byte("x"),
			}, nil, AttachFileParams{Path: path})
			require.True(t, resp.IsError, resp.Content)
			assert.Contains(t, resp.Content, "outside the workspace")
			assert.Empty(t, repo.stored)
		})
	}
}

// A group chat's call that names no repo starts in its folder, so a file
// written there, or reached through one of its project links, is in the
// workspace. Another chat's folder is not.
func TestAttachFile_AGroupChatAttachesFromItsFolder(t *testing.T) {
	const folders = "/home/u/.reliant/group-workspaces/"
	folder := folders + attachFileTestChat
	files := map[string][]byte{
		folder + "/report.md":              []byte("# Report\n"),
		folder + "/reliant/docs/a.md":      []byte("a\n"),
		folders + "another-chat/report.md": []byte("x"),
		folder + "-suffix/report.md":       []byte("x"),
	}
	for _, tc := range []struct{ name, path, wantPath string }{
		{name: "relative, with no project or repo named", path: "report.md", wantPath: folder + "/report.md"},
		{name: "through a project link", path: folder + "/reliant/docs/a.md", wantPath: folder + "/reliant/docs/a.md"},
		{name: "another chat's folder", path: folders + "another-chat/report.md"},
		{name: "a folder whose name starts the same", path: folder + "-suffix/report.md"},
		{name: "above the folder", path: "../another-chat/report.md"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo := &presentImageTestRepo{fakeAttachmentRepo: newFakeAttachmentRepo(), chat: &db.Chat{ID: attachFileTestChat, UserID: "chat-owner"}}
			ctx := saveAttachmentCtx(t)
			ctx.ChatID = attachFileTestChat
			ctx.GroupFolder = folder
			ctx = ctx.WithDaemon(&imageFileDaemon{files: files})
			resp, err := (&attachFileTool{repo: repo}).Execute(ctx, AttachFileParams{Path: tc.path})
			require.NoError(t, err)
			if tc.wantPath == "" {
				require.True(t, resp.IsError, resp.Content)
				assert.Contains(t, resp.Content, "outside the workspace")
				assert.Empty(t, repo.stored)
				return
			}
			require.False(t, resp.IsError, resp.Content)
			var out AttachFileOutput
			require.NoError(t, json.Unmarshal([]byte(resp.Metadata), &out))
			assert.Equal(t, tc.wantPath, out.Path)
			require.NotNil(t, repo.stored[out.AttachmentID])
			assert.Equal(t, files[tc.wantPath], repo.stored[out.AttachmentID].Content)
		})
	}
}

func TestAttachFile_SizeAndTypeLimits(t *testing.T) {
	elf := append([]byte("\x7fELF\x02\x01\x01"), make([]byte, 64)...)
	pe := make([]byte, 0x80)
	copy(pe, "MZ")
	binary.LittleEndian.PutUint32(pe[0x3c:], 0x40)
	copy(pe[0x40:], "PE\x00\x00")
	machO := append([]byte{0xcf, 0xfa, 0xed, 0xfe}, make([]byte, 32)...)

	for _, tc := range []struct {
		name, path string
		files      map[string][]byte
		sizes      map[string]int64
		want       string
	}{
		{name: "missing", path: "/workspace/nope.md", want: "not found"},
		{name: "directory", path: "/workspace/out", want: "is a directory"},
		{name: "empty", path: "/workspace/empty.txt", files: map[string][]byte{"/workspace/empty.txt": {}}, want: "is empty"},
		{name: "over 25MB", path: "/workspace/big.zip", files: map[string][]byte{"/workspace/big.zip": []byte("PK")},
			sizes: map[string]int64{"/workspace/big.zip": 25<<20 + 1}, want: "above the"},
		{name: "ELF", path: "/workspace/bin/tool", files: map[string][]byte{"/workspace/bin/tool": elf}, want: "native executable (ELF)"},
		{name: "PE", path: "/workspace/setup.exe", files: map[string][]byte{"/workspace/setup.exe": pe}, want: "native executable (Windows PE)"},
		{name: "Mach-O", path: "/workspace/a.out", files: map[string][]byte{"/workspace/a.out": machO}, want: "native executable (Mach-O)"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo, resp, _ := attachFileRun(t, tc.files, tc.sizes, AttachFileParams{Path: tc.path})
			require.True(t, resp.IsError, resp.Content)
			assert.Contains(t, resp.Content, tc.want)
			assert.Empty(t, repo.stored)
		})
	}

	t.Run("a text file that starts with MZ is not an executable", func(t *testing.T) {
		_, resp, _ := attachFileRun(t, map[string][]byte{"/workspace/mz.csv": []byte("MZ,state\n1,FL\n")}, nil, AttachFileParams{Path: "/workspace/mz.csv"})
		assert.False(t, resp.IsError, resp.Content)
	})
}

func TestAttachFile_NeedsAChatAndADaemon(t *testing.T) {
	repo := &presentImageTestRepo{fakeAttachmentRepo: newFakeAttachmentRepo(), chat: &db.Chat{UserID: "chat-owner"}}
	ctx := saveAttachmentCtx(t)
	resp, err := (&attachFileTool{repo: repo}).Execute(ctx.WithDaemon(&imageFileDaemon{}), AttachFileParams{Path: "/workspace/a.md"})
	require.NoError(t, err)
	assert.True(t, resp.IsError)
	assert.Contains(t, resp.Content, "belongs to a chat")

	ctx.ChatID = attachFileTestChat
	resp, err = (&attachFileTool{repo: repo}).Execute(ctx, AttachFileParams{Path: "/workspace/a.md"})
	require.NoError(t, err)
	assert.True(t, resp.IsError)
	assert.Contains(t, resp.Content, "daemon")
	assert.Empty(t, repo.stored)
}

// An agent reaches attach_file without discovery, and the Gmail attachment
// param it would feed names it, so a model reading send_message's schema
// learns the route.
func TestAttachFile_IsRegisteredWhereAnAgentFindsIt(t *testing.T) {
	var found *ToolDefinition
	for _, def := range GetToolRegistry() {
		if def.Name == ToolAttachFile {
			d := def
			found = &d
		}
	}
	require.NotNil(t, found, "attach_file is in the registry")
	assert.Subset(t, found.Tags, []ToolTag{TagFile, TagReadOnly, TagCodingDefault, TagCodingPlan})
	assert.Contains(t, searchResultNames(SearchTools("attach", LegacyCapabilities(false))), ToolAttachFile)
	assert.NotContains(t, searchResultNames(SearchTools("attach", LegacyCapabilities(true))), ToolAttachFile,
		"it reads the machine's disk, so a run with no machine is not offered it")
}
