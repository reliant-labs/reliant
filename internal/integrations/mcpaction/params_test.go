// Copyright (c) 2025 Reliant Labs

package mcpaction

import (
	"context"
	"encoding/base64"
	"errors"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/integrations/httpaction"
	"github.com/reliant-labs/reliant/internal/mcp/serverclient/mcptest"
	"github.com/reliant-labs/reliant/internal/toolinput"
)

// fakeAttachments serves files by id, as the chat's attachments would, and
// records what was opened with which cap.
type fakeAttachments struct {
	files  map[string]httpaction.AttachmentFile
	err    error // returned by every Open when set
	opened []string
	caps   []int64
}

func (f *fakeAttachments) Open(_ context.Context, id string, maxBytes int64) (*httpaction.AttachmentFile, error) {
	f.opened = append(f.opened, id)
	f.caps = append(f.caps, maxBytes)
	if f.err != nil {
		return nil, f.err
	}
	file, ok := f.files[id]
	if !ok {
		return nil, httpaction.ErrAttachmentNotFound
	}
	if maxBytes > 0 && int64(len(file.Content)) > maxBytes {
		return nil, httpaction.ErrAttachmentTooLarge
	}
	return &file, nil
}

func (f *fakeAttachments) Save(context.Context, httpaction.AttachmentFile) (string, error) {
	return "", errors.New("not used")
}

var (
	pdf  = httpaction.AttachmentFile{Filename: "plan.pdf", MimeType: "application/pdf", Content: []byte("%PDF-1.7 plan")}
	note = httpaction.AttachmentFile{Filename: "note.txt", MimeType: "text/plain", Content: []byte("hello")}
)

func chatFiles() *fakeAttachments {
	return &fakeAttachments{files: map[string]httpaction.AttachmentFile{"att-pdf": pdf, "att-note": note}}
}

// gmailAttachments is the override the Gmail manifest writes for
// send_message's attachments[].content.
func gmailAttachments() map[string]*reliantv1.McpParamOverride {
	return map[string]*reliantv1.McpParamOverride{"attachments[].content": fromAttachment(&reliantv1.McpAttachmentParam{
		Param: "attachment_id", Filename: "filename", MimeType: "mimeType",
	})}
}

func fromAttachment(p *reliantv1.McpAttachmentParam) *reliantv1.McpParamOverride {
	return &reliantv1.McpParamOverride{Source: &reliantv1.McpParamOverride_FromAttachment{FromAttachment: p}}
}

// executeWithParams runs the test action with overrides on its tool, in a
// chat whose attachments are att (nil: not a chat).
func executeWithParams(ctx context.Context, t *testing.T, srv *mcptest.Server, overrides map[string]*reliantv1.McpParamOverride, att httpaction.Attachments, params map[string]any) (*httpaction.Result, error) {
	t.Helper()
	m, a := testManifest(t, srv.URL, options{})
	if overrides != nil {
		m.Mcp.Tools = map[string]*reliantv1.McpToolOverride{a.GetMcpTool(): {Params: overrides}}
	}
	site := httpaction.CallSite{RunID: "run-1", ToolCallID: callID}
	if att != nil {
		site.Attachments = att
	}
	return run(ctx, httpaction.ExecutorCall{
		Manifest: m, Action: a, Params: params, Credential: staticCred{tok: token}, Runner: runner(srv), Site: site,
	})
}

func b64(b []byte) string { return base64.StdEncoding.EncodeToString(b) }

func TestAttachmentIDsBecomeContent(t *testing.T) {
	srv := mcptest.NewServer(t, mcptest.Tool{Name: "update_doc"})
	att := chatFiles()
	params := map[string]any{
		"to": "a@example.com",
		"attachments": []any{
			map[string]any{"attachment_id": "att-pdf"},
			map[string]any{"attachment_id": "att-note", "filename": "greeting.txt", "mimeType": "text/x-greeting", "inline": true},
			map[string]any{"attachment_id": "att-pdf", "filename": "", "mimeType": ""},
		},
	}
	res, err := executeWithParams(context.Background(), t, srv, gmailAttachments(), att, params)
	require.NoError(t, err)
	assert.False(t, res.IsError, res.Content)
	calls := srv.Calls()
	require.Len(t, calls, 1)
	assert.Equal(t, map[string]any{
		"to": "a@example.com",
		"attachments": []any{
			map[string]any{"content": b64(pdf.Content), "filename": "plan.pdf", "mimeType": "application/pdf"},
			// What the agent set is kept.
			map[string]any{"content": b64(note.Content), "filename": "greeting.txt", "mimeType": "text/x-greeting", "inline": true},
			// Empty counts as unset.
			map[string]any{"content": b64(pdf.Content), "filename": "plan.pdf", "mimeType": "application/pdf"},
		},
	}, calls[0].Arguments)
	assert.Equal(t, []string{"att-pdf", "att-note", "att-pdf"}, att.opened)
	pdfLen, noteLen := int64(len(pdf.Content)), int64(len(note.Content))
	assert.Equal(t, []int64{25 << 20, 25<<20 - pdfLen, 25<<20 - pdfLen - noteLen}, att.caps,
		"the default cap, less what the call's earlier attachments took")
	// The agent's params are not rewritten underneath the caller.
	assert.Equal(t, map[string]any{"attachment_id": "att-pdf"}, params["attachments"].([]any)[0])
	assert.NotContains(t, res.Content, "attachment_id", "the vendor never saw the agent's property")
}

func TestTopLevelAttachmentParam(t *testing.T) {
	srv := mcptest.NewServer(t, mcptest.Tool{Name: "update_doc"})
	overrides := map[string]*reliantv1.McpParamOverride{"content": fromAttachment(&reliantv1.McpAttachmentParam{Param: "file", Filename: "name"})}
	_, err := executeWithParams(context.Background(), t, srv, overrides, chatFiles(), map[string]any{"document_id": "d1", "file": "att-note"})
	require.NoError(t, err)
	calls := srv.Calls()
	require.Len(t, calls, 1)
	assert.Equal(t, map[string]any{"document_id": "d1", "content": b64(note.Content), "name": "note.txt"}, calls[0].Arguments)
}

func TestAttachmentParamMatchesVendorProperty(t *testing.T) {
	srv := mcptest.NewServer(t, mcptest.Tool{Name: "update_doc"})
	att := chatFiles()
	overrides := map[string]*reliantv1.McpParamOverride{"attachments[].content": fromAttachment(&reliantv1.McpAttachmentParam{
		Param: "content", Filename: "filename", MimeType: "mimeType",
	})}
	params := map[string]any{"attachments": []any{map[string]any{"content": "att-note"}}}
	res, err := executeWithParams(context.Background(), t, srv, overrides, att, params)
	require.NoError(t, err)
	assert.False(t, res.IsError, res.Content)
	calls := srv.Calls()
	require.Len(t, calls, 1)
	assert.Equal(t, map[string]any{"attachments": []any{map[string]any{
		"content": b64(note.Content), "filename": "note.txt", "mimeType": "text/plain",
	}}}, calls[0].Arguments)
	assert.Equal(t, []string{"att-note"}, att.opened)
	assert.Equal(t, map[string]any{"content": "att-note"}, params["attachments"].([]any)[0])
}

func TestAttachmentParamDefaultsToAttachmentID(t *testing.T) {
	srv := mcptest.NewServer(t, mcptest.Tool{Name: "update_doc"})
	overrides := map[string]*reliantv1.McpParamOverride{"content": fromAttachment(&reliantv1.McpAttachmentParam{})}
	_, err := executeWithParams(context.Background(), t, srv, overrides, chatFiles(), map[string]any{"attachment_id": "att-note"})
	require.NoError(t, err)
	calls := srv.Calls()
	require.Len(t, calls, 1)
	assert.Equal(t, map[string]any{"content": b64(note.Content)}, calls[0].Arguments)
}

func TestAttachmentBase64URL(t *testing.T) {
	srv := mcptest.NewServer(t, mcptest.Tool{Name: "update_doc"})
	att := &fakeAttachments{files: map[string]httpaction.AttachmentFile{"att-bin": {Filename: "x.bin", Content: []byte{0xfb, 0xff, 0xfe}}}}
	overrides := map[string]*reliantv1.McpParamOverride{"raw": fromAttachment(&reliantv1.McpAttachmentParam{Encoding: "base64url"})}
	_, err := executeWithParams(context.Background(), t, srv, overrides, att, map[string]any{"attachment_id": "att-bin"})
	require.NoError(t, err)
	calls := srv.Calls()
	require.Len(t, calls, 1)
	assert.Equal(t, map[string]any{"raw": "-__-"}, calls[0].Arguments)
}

func TestAttachmentMaxBytesIsTheCap(t *testing.T) {
	srv := mcptest.NewServer(t, mcptest.Tool{Name: "update_doc"})
	att := chatFiles()
	overrides := map[string]*reliantv1.McpParamOverride{"content": fromAttachment(&reliantv1.McpAttachmentParam{MaxBytes: 1 << 20})}
	res, err := executeWithParams(context.Background(), t, srv, overrides, att, map[string]any{"attachment_id": "att-note"})
	require.NoError(t, err)
	assert.False(t, res.IsError, res.Content)
	assert.Equal(t, []int64{1 << 20}, att.caps)
}

// Each refusal is the agent's to fix, so it is a tool error, and the vendor
// is never called with half the attachments.
func TestAttachmentRefusals(t *testing.T) {
	overrides := gmailAttachments()
	one := func(item map[string]any) map[string]any {
		return map[string]any{"attachments": []any{map[string]any{"attachment_id": "att-note"}, item}}
	}
	cases := []struct {
		name      string
		att       httpaction.Attachments
		overrides map[string]*reliantv1.McpParamOverride
		params    map[string]any
		contains  []string
	}{
		{name: "not in a chat", params: one(map[string]any{"attachment_id": "att-pdf"}),
			contains: []string{"Google Docs: attachments can only be sent from a chat; this call has none, so nothing was sent."}},
		{name: "not found", att: chatFiles(), params: one(map[string]any{"attachment_id": "att-gone"}),
			contains: []string{`"att-gone"`, "attachment id from this conversation", "nothing was sent"}},
		{name: "too large", att: chatFiles(), params: one(map[string]any{"attachment_id": "att-pdf"}),
			overrides: map[string]*reliantv1.McpParamOverride{"attachments[].content": fromAttachment(&reliantv1.McpAttachmentParam{MaxBytes: 1 << 20})},
			contains:  []string{`"att-pdf"`, "1 MB"}},
		{name: "both content and id", att: chatFiles(), params: one(map[string]any{"attachment_id": "att-pdf", "content": "aGk="}),
			contains: []string{"attachments[1]", "content", "attachment_id", "not both"}},
		{name: "id not a string", att: chatFiles(), params: one(map[string]any{"attachment_id": 7}),
			contains: []string{"attachments[1].attachment_id", "must be an attachment id"}},
		{name: "empty id", att: chatFiles(), params: one(map[string]any{"attachment_id": " "}),
			contains: []string{"attachments[1].attachment_id", "must be an attachment id"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := mcptest.NewServer(t, mcptest.Tool{Name: "update_doc"})
			if tc.name == "too large" {
				big := chatFiles()
				big.files["att-pdf"] = httpaction.AttachmentFile{Filename: "big.pdf", Content: make([]byte, 1<<20+1)}
				tc.att = big
			}
			o := overrides
			if tc.overrides != nil {
				o = tc.overrides
			}
			res, err := executeWithParams(context.Background(), t, srv, o, tc.att, tc.params)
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

// The attachments of one call share one budget, so a call naming many large
// files is refused before they are all held in memory.
func TestAttachmentsShareOneBudget(t *testing.T) {
	prev := maxCallAttachmentBytes
	maxCallAttachmentBytes = 8
	t.Cleanup(func() { maxCallAttachmentBytes = prev })
	srv := mcptest.NewServer(t, mcptest.Tool{Name: "update_doc"})
	att := chatFiles() // note is 5 bytes
	res, err := executeWithParams(context.Background(), t, srv, gmailAttachments(), att, map[string]any{"attachments": []any{
		map[string]any{"attachment_id": "att-note"}, map[string]any{"attachment_id": "att-note"},
	}})
	require.NoError(t, err)
	assert.True(t, res.IsError)
	assert.Contains(t, res.Content, "in one call")
	assert.Equal(t, []int64{8, 3}, att.caps, "the second may use only what the first left")
	assert.Empty(t, srv.Calls())
}

func TestAttachmentOpenFailureIsAGoError(t *testing.T) {
	srv := mcptest.NewServer(t, mcptest.Tool{Name: "update_doc"})
	att := &fakeAttachments{err: errors.New("store unavailable " + token)}
	res, err := executeWithParams(context.Background(), t, srv, gmailAttachments(), att,
		map[string]any{"attachments": []any{map[string]any{"attachment_id": "att-pdf"}}})
	require.Error(t, err)
	assert.Nil(t, res)
	assert.Contains(t, err.Error(), "store unavailable")
	assert.NotContains(t, err.Error(), token)
	assert.Empty(t, srv.Calls())
}

// Without an override, or without the path in the call, the arguments go out
// as the agent sent them and no attachment is read.
func TestAttachmentParamsLeaveOtherCallsAlone(t *testing.T) {
	cases := []struct {
		name      string
		overrides map[string]*reliantv1.McpParamOverride
		params    map[string]any
	}{
		{name: "tool without overrides", params: map[string]any{"attachments": []any{map[string]any{"attachment_id": "att-pdf"}}}},
		{name: "path absent", overrides: gmailAttachments(), params: map[string]any{"to": "a@example.com"}},
		{name: "array empty", overrides: gmailAttachments(), params: map[string]any{"attachments": []any{}}},
		{name: "not an array", overrides: gmailAttachments(), params: map[string]any{"attachments": "none"}},
		{name: "item not an object", overrides: gmailAttachments(), params: map[string]any{"attachments": []any{"att-pdf"}}},
		{name: "content sent directly", overrides: gmailAttachments(), params: map[string]any{"attachments": []any{map[string]any{"content": "aGk="}}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := mcptest.NewServer(t, mcptest.Tool{Name: "update_doc"})
			att := chatFiles()
			res, err := executeWithParams(context.Background(), t, srv, tc.overrides, att, tc.params)
			require.NoError(t, err)
			assert.False(t, res.IsError, res.Content)
			calls := srv.Calls()
			require.Len(t, calls, 1)
			assert.Equal(t, tc.params, calls[0].Arguments)
			assert.Empty(t, att.opened)
		})
	}
}

// The approval's requestState is bound to the agent's arguments (ids, not
// bytes), and the replay resolves the attachments again, so the vendor gets
// the same arguments both times.
func TestAttachmentsResolvedOnReplay(t *testing.T) {
	srv := mcptest.NewScripted(t,
		mcptest.ApprovalRequired("vendor-state-1", "Send with attachments?"),
		mcptest.Text("Sent.").Replayed(),
	)
	att := chatFiles()
	params := map[string]any{"to": "a@example.com", "attachments": []any{map[string]any{"attachment_id": "att-pdf"}}}
	res, err := executeWithParams(context.Background(), t, srv, gmailAttachments(), att, params)
	require.NoError(t, err)
	ir := res.InputRequired
	require.NotNil(t, ir)
	assert.True(t, strings.HasPrefix(ir.RequestState, stateVersion+"."+toolinput.ArgsHash("update_doc", params)+"."),
		"bound to the agent's arguments")

	ctx := toolinput.WithResumes(context.Background(), map[string]*toolinput.Resume{callID: {
		Source: toolinput.SourceVendor, RequestState: ir.RequestState, Key: ir.Key,
		Decision: toolinput.Decision{Action: toolinput.ActionAccept, Value: "ALLOW_ONCE"},
	}})
	res, err = executeWithParams(ctx, t, srv, gmailAttachments(), att, params)
	require.NoError(t, err)
	assert.Equal(t, "Sent.", res.Content)
	calls := srv.Calls()
	require.Len(t, calls, 2)
	want := map[string]any{"to": "a@example.com", "attachments": []any{
		map[string]any{"content": b64(pdf.Content), "filename": "plan.pdf", "mimeType": "application/pdf"},
	}}
	assert.Equal(t, want, calls[0].Arguments)
	assert.Equal(t, want, calls[1].Arguments)
	assert.Equal(t, "vendor-state-1", calls[1].RequestState)
	assert.Equal(t, []string{"att-pdf", "att-pdf"}, att.opened)
}

// A replay bound to other arguments is refused before any attachment is read.
func TestReplayForOtherArgumentsReadsNoAttachment(t *testing.T) {
	srv := mcptest.NewScripted(t, mcptest.ApprovalRequired("vendor-state-1", "Allow?"), mcptest.Text("Sent.").Replayed())
	att := chatFiles()
	res, err := executeWithParams(context.Background(), t, srv, gmailAttachments(), att,
		map[string]any{"attachments": []any{map[string]any{"attachment_id": "att-pdf"}}})
	require.NoError(t, err)
	require.NotNil(t, res.InputRequired)
	ctx := toolinput.WithResumes(context.Background(), map[string]*toolinput.Resume{callID: {
		Source: toolinput.SourceVendor, RequestState: res.InputRequired.RequestState, Key: res.InputRequired.Key,
		Decision: toolinput.Decision{Action: toolinput.ActionAccept, Value: "ALLOW_ONCE"},
	}})
	res, err = executeWithParams(ctx, t, srv, gmailAttachments(), att,
		map[string]any{"attachments": []any{map[string]any{"attachment_id": "att-note"}}})
	require.NoError(t, err)
	assert.True(t, res.IsError)
	assert.Contains(t, res.Content, "different call")
	assert.Equal(t, []string{"att-pdf"}, att.opened)
	assert.Len(t, srv.Calls(), 1)
}
