// Copyright (c) 2025 Reliant Labs

package mcpaction

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/integrations/httpaction"
	"github.com/reliant-labs/reliant/internal/mcp/serverclient/mcptest"
)

// fakeFiles serves files by path, as the chat's daemon would, and records
// what was read with which cap.
type fakeFiles struct {
	files map[string]httpaction.AttachmentFile
	err   error // returned by every Read when set
	read  []string
	caps  []int64
}

func (f *fakeFiles) Read(_ context.Context, path string, maxBytes int64) (*httpaction.AttachmentFile, error) {
	f.read = append(f.read, path)
	f.caps = append(f.caps, maxBytes)
	if f.err != nil {
		return nil, f.err
	}
	file, ok := f.files[path]
	if !ok {
		return nil, fmt.Errorf("%w: %s", httpaction.ErrFileNotFound, path)
	}
	if maxBytes > 0 && int64(len(file.Content)) > maxBytes {
		return nil, httpaction.ErrAttachmentTooLarge
	}
	return &file, nil
}

func (f *fakeFiles) Create(context.Context, string, []byte) (string, error) {
	return "", errors.New("not used")
}

var report = httpaction.AttachmentFile{Filename: "report.pdf", MimeType: "application/pdf", Content: []byte("%PDF-1.7 report")}

func diskFiles() *fakeFiles {
	return &fakeFiles{files: map[string]httpaction.AttachmentFile{"out/report.pdf": report}}
}

// gmailAttachmentsWithPath is the override the Gmail manifest writes for
// send_message's attachments[].content: an attachment id or a file path.
func gmailAttachmentsWithPath() map[string]*reliantv1.McpParamOverride {
	return map[string]*reliantv1.McpParamOverride{"attachments[].content": fromAttachment(&reliantv1.McpAttachmentParam{
		Param: "attachment_id", PathParam: "path", Filename: "filename", MimeType: "mimeType",
	})}
}

// executeWithFiles is executeWithParams in a chat whose machine's files are
// files (nil: no daemon).
func executeWithFiles(ctx context.Context, t *testing.T, srv *mcptest.Server, overrides map[string]*reliantv1.McpParamOverride, att httpaction.Attachments, files httpaction.Files, params map[string]any) (*httpaction.Result, error) {
	t.Helper()
	m, a := testManifest(t, srv.URL, options{})
	m.Mcp.Tools = map[string]*reliantv1.McpToolOverride{a.GetMcpTool(): {Params: overrides}}
	site := httpaction.CallSite{RunID: "run-1", ToolCallID: callID}
	if att != nil {
		site.Attachments = att
	}
	if files != nil {
		site.Files = files
	}
	return run(ctx, httpaction.ExecutorCall{
		Manifest: m, Action: a, Params: params, Credential: staticCred{tok: token}, Runner: runner(srv), Site: site,
	})
}

// One call may mix attachment ids and file paths; each becomes the vendor's
// base64 content, under one budget, and neither agent property reaches the
// vendor.
func TestFilePathsBecomeContent(t *testing.T) {
	srv := mcptest.NewServer(t, mcptest.Tool{Name: "update_doc"})
	att, files := chatFiles(), diskFiles()
	params := map[string]any{"attachments": []any{
		map[string]any{"path": "out/report.pdf"},
		map[string]any{"attachment_id": "att-note"},
		// What the agent set is kept.
		map[string]any{"path": "out/report.pdf", "filename": "Q3.pdf"},
		// A model filling every optional property sends the other one empty.
		map[string]any{"path": "out/report.pdf", "attachment_id": ""},
		map[string]any{"path": "", "attachment_id": "att-note"},
	}}
	res, err := executeWithFiles(context.Background(), t, srv, gmailAttachmentsWithPath(), att, files, params)
	require.NoError(t, err)
	assert.False(t, res.IsError, res.Content)
	calls := srv.Calls()
	require.Len(t, calls, 1)
	assert.Equal(t, map[string]any{"attachments": []any{
		map[string]any{"content": b64(report.Content), "filename": "report.pdf", "mimeType": "application/pdf"},
		map[string]any{"content": b64(note.Content), "filename": "note.txt", "mimeType": "text/plain"},
		map[string]any{"content": b64(report.Content), "filename": "Q3.pdf", "mimeType": "application/pdf"},
		map[string]any{"content": b64(report.Content), "filename": "report.pdf", "mimeType": "application/pdf"},
		map[string]any{"content": b64(note.Content), "filename": "note.txt", "mimeType": "text/plain"},
	}}, calls[0].Arguments)
	assert.Equal(t, []string{"out/report.pdf", "out/report.pdf", "out/report.pdf"}, files.read)
	assert.Equal(t, []string{"att-note", "att-note"}, att.opened)
	reportLen, noteLen := int64(len(report.Content)), int64(len(note.Content))
	assert.Equal(t, []int64{25 << 20, 25<<20 - reportLen - noteLen, 25<<20 - 2*reportLen - noteLen}, files.caps,
		"files and attachments share the call's budget")
	assert.Equal(t, map[string]any{"path": "out/report.pdf"}, params["attachments"].([]any)[0], "the agent's params are not rewritten")
}

// Each refusal is the agent's to fix: a tool error, and the vendor is never
// called.
func TestFilePathRefusals(t *testing.T) {
	one := func(item map[string]any) map[string]any {
		return map[string]any{"attachments": []any{map[string]any{"attachment_id": "att-note"}, item}}
	}
	cases := []struct {
		name     string
		files    httpaction.Files
		params   map[string]any
		contains []string
	}{
		{name: "no daemon", params: one(map[string]any{"path": "out/report.pdf"}),
			contains: []string{"connected machine", "Pass a chat attachment id as attachment_id instead", "nothing was sent"}},
		{name: "both set", files: diskFiles(), params: one(map[string]any{"path": "out/report.pdf", "attachment_id": "att-pdf"}),
			contains: []string{"attachments[1]", "attachment_id", "path", "pass one of them"}},
		{name: "not found", files: diskFiles(), params: one(map[string]any{"path": "out/missing.pdf"}),
			contains: []string{"no file at out/missing.pdf", "relative to this chat's workspace"}},
		{name: "path not a string", files: diskFiles(), params: one(map[string]any{"path": 7}),
			contains: []string{"attachments[1].path", "must be a file path"}},
		{name: "empty path alone", files: diskFiles(), params: one(map[string]any{"path": " "}),
			contains: []string{"attachments[1].path", "must be a file path"}},
		{name: "both content and path", files: diskFiles(), params: one(map[string]any{"path": "out/report.pdf", "content": "aGk="}),
			contains: []string{"attachments[1]", "content", "path", "not both"}},
		{name: "daemon refuses", files: &fakeFiles{err: errors.New("access denied: outside the chat's workspace")},
			params:   one(map[string]any{"path": "/etc/shadow"}),
			contains: []string{"could not read /etc/shadow", "access denied"}},
		{name: "empty file", files: &fakeFiles{files: map[string]httpaction.AttachmentFile{"empty.txt": {Filename: "empty.txt"}}},
			params: one(map[string]any{"path": "empty.txt"}), contains: []string{"empty.txt is empty"}},
		{name: "too large", files: &fakeFiles{files: map[string]httpaction.AttachmentFile{"big.bin": {Filename: "big.bin", Content: make([]byte, 1<<20+1)}}},
			params: one(map[string]any{"path": "big.bin"}), contains: []string{"file big.bin", "1 MB"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := mcptest.NewServer(t, mcptest.Tool{Name: "update_doc"})
			overrides := gmailAttachmentsWithPath()
			if tc.name == "too large" {
				overrides["attachments[].content"].GetFromAttachment().MaxBytes = 1 << 20
			}
			res, err := executeWithFiles(context.Background(), t, srv, overrides, chatFiles(), tc.files, tc.params)
			require.NoError(t, err)
			require.NotNil(t, res)
			assert.True(t, res.IsError)
			for _, c := range tc.contains {
				assert.Contains(t, res.Content, c)
			}
			assert.Empty(t, srv.Calls(), "nothing reached the vendor")
		})
	}
}

// A missing attachment id points the agent at the path param, when the tool
// has one.
func TestMissingAttachmentSuggestsPath(t *testing.T) {
	srv := mcptest.NewServer(t, mcptest.Tool{Name: "update_doc"})
	res, err := executeWithFiles(context.Background(), t, srv, gmailAttachmentsWithPath(), chatFiles(), diskFiles(),
		map[string]any{"attachments": []any{map[string]any{"attachment_id": "out/report.pdf"}}})
	require.NoError(t, err)
	assert.True(t, res.IsError)
	assert.Contains(t, res.Content, "pass its path as path instead")
	assert.Empty(t, srv.Calls())
}

// Files count against the same per-call budget as attachments.
func TestFilesShareTheBudget(t *testing.T) {
	prev := maxCallAttachmentBytes
	maxCallAttachmentBytes = int64(len(report.Content)) + 2
	t.Cleanup(func() { maxCallAttachmentBytes = prev })
	srv := mcptest.NewServer(t, mcptest.Tool{Name: "update_doc"})
	res, err := executeWithFiles(context.Background(), t, srv, gmailAttachmentsWithPath(), chatFiles(), diskFiles(),
		map[string]any{"attachments": []any{map[string]any{"path": "out/report.pdf"}, map[string]any{"attachment_id": "att-note"}}})
	require.NoError(t, err)
	assert.True(t, res.IsError)
	assert.Contains(t, res.Content, `attachment "att-note" would take the attachments in one call past`)
	assert.Empty(t, srv.Calls())
}
