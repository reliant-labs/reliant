// Copyright (c) 2025 Reliant Labs

package gmail_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/integrations/gmail"
	"github.com/reliant-labs/reliant/internal/integrations/httpaction"
	"github.com/reliant-labs/reliant/internal/netguard/netguardtest"
)

// attachmentGmail is fakeGmail plus users.messages.attachments.get, which
// answers {size, data} with data base64url WITHOUT padding, as Google does.
type attachmentGmail struct {
	*fakeGmail
	blobs map[string][]byte // attachmentId -> bytes
	// forbidden makes messages.get answer as Google does for a token without
	// a read scope.
	forbidden bool
}

func newAttachmentGmail(t *testing.T) *attachmentGmail {
	t.Helper()
	f := &fakeGmail{t: t, email: "me@example.com", history: 1000, messages: map[string]map[string]any{}}
	a := &attachmentGmail{fakeGmail: f, blobs: map[string][]byte{}}
	f.srv = netguardtest.NewTLSServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := strings.TrimPrefix(r.URL.Path, prefix)
		if a.forbidden && r.Header.Get("Authorization") == "Bearer "+token {
			googleErr(w, 403, "PERMISSION_DENIED", "insufficientPermissions", "Request had insufficient authentication scopes.")
			return
		}
		msg, aid, ok := strings.Cut(strings.TrimPrefix(path, "/messages/"), "/attachments/")
		if r.Method != "GET" || !strings.HasPrefix(path, "/messages/") || !ok {
			f.serve(w, r)
			return
		}
		f.mu.Lock()
		f.got = append(f.got, recorded{Method: r.Method, Path: r.URL.Path, Query: r.URL.Query(), Header: r.Header.Clone()})
		_, known := f.messages[msg]
		blob, found := a.blobs[aid]
		f.mu.Unlock()
		w.Header().Set("Content-Type", "application/json; charset=UTF-8")
		if r.Header.Get("Authorization") != "Bearer "+token {
			googleErr(w, 401, "UNAUTHENTICATED", "authError", "Request had invalid authentication credentials.")
			return
		}
		if !known || !found {
			googleErr(w, 404, "NOT_FOUND", "notFound", "Requested entity was not found.")
			return
		}
		writeJSON(w, map[string]any{"size": len(blob), "data": base64.RawURLEncoding.EncodeToString(blob)})
	}))
	return a
}

// memAttachments is a chat's attachment store: Save keeps the file and
// hands out the next id.
type memAttachments struct {
	mu    sync.Mutex
	saved []httpaction.AttachmentFile
}

func (m *memAttachments) Open(context.Context, string, int64) (*httpaction.AttachmentFile, error) {
	return nil, httpaction.ErrAttachmentNotFound
}

func (m *memAttachments) Save(_ context.Context, f httpaction.AttachmentFile) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.saved = append(m.saved, f)
	return fmt.Sprintf("att-%d", len(m.saved)), nil
}

// runIn executes gmail/<id>@1 in a chat whose attachments are store (nil: a
// call outside any chat).
func (f *fakeGmail) runIn(id string, params map[string]any, store httpaction.Attachments) (*httpaction.Result, error) {
	m, a := f.action(id)
	site := httpaction.CallSite{RunID: "run-1", NodeID: "n", ToolCallID: "tc-1"}
	if store != nil {
		site.Attachments = store
	}
	return f.runner().RunAuthenticated(context.Background(), m, a, params, staticSource{}, site)
}

var (
	pdfBytes = append([]byte("%PDF-1.7\n"), bytes.Repeat([]byte{0x00, 0xff, 0x7f, 0x80}, 300)...)
	pngBytes = []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR tiny")
	csvBytes = []byte("name,role\nZoë,chef\n")
)

// addMenuMessage stores a message with three attachments: menu.pdf behind an
// attachmentId (part 1), dot.png inline in body.data (part 2), and a
// résumé.csv nested in a multipart/related (part 3.0).
func (a *attachmentGmail) addMenuMessage() {
	a.blobs["ANGjdJ8-menu"] = pdfBytes
	a.blobs["ANGjdJ8-resume"] = csvBytes
	a.addMessage("18c1f001", "18c1f0aa", []string{"INBOX"}, map[string]string{"Subject": "Menu"}, map[string]any{
		"partId": "", "mimeType": "multipart/mixed",
		"parts": []any{
			map[string]any{"partId": "0", "mimeType": "multipart/alternative", "parts": []any{
				map[string]any{"partId": "0.0", "mimeType": "text/plain", "body": map[string]any{"data": b64url("See attached."), "size": 13}},
				map[string]any{"partId": "0.1", "mimeType": "text/html", "body": map[string]any{"data": b64url("<p>See attached.</p>"), "size": 20}},
			}},
			map[string]any{"partId": "1", "mimeType": "application/pdf", "filename": "menu.pdf",
				"body": map[string]any{"attachmentId": "ANGjdJ8-menu", "size": len(pdfBytes)}},
			map[string]any{"partId": "2", "mimeType": "image/png", "filename": "dot.png",
				"body": map[string]any{"data": base64.URLEncoding.EncodeToString(pngBytes), "size": len(pngBytes)}},
			map[string]any{"partId": "3", "mimeType": "multipart/related", "parts": []any{
				map[string]any{"partId": "3.0", "mimeType": "text/csv", "filename": "=?UTF-8?q?r=C3=A9sum=C3=A9.csv?=",
					"body": map[string]any{"attachmentId": "ANGjdJ8-resume", "size": len(csvBytes)}},
			}},
		},
	})
}

func TestAttachmentGetByPartIDFetchesTheAttachment(t *testing.T) {
	f := newAttachmentGmail(t)
	f.addMenuMessage()
	store := &memAttachments{}
	res, err := f.runIn("attachment.get", map[string]any{"message_id": "18c1f001", "part_id": "1"}, store)
	require.NoError(t, err)
	require.False(t, res.IsError, res.Content)

	require.Len(t, store.saved, 1)
	assert.Equal(t, httpaction.AttachmentFile{Filename: "menu.pdf", MimeType: "application/pdf", Content: pdfBytes}, store.saved[0])
	assert.Equal(t, map[string]any{
		"attachment_id": "att-1", "filename": "menu.pdf", "mime_type": "application/pdf", "size": float64(len(pdfBytes)),
		"message_id": "18c1f001", "part_id": "1",
	}, res.Data, "the output went through JSON on its way out: numbers are float64")
	assert.Contains(t, res.Content, "att-1")
	assert.Contains(t, res.Content, "read_attachment")
	assert.Contains(t, res.Content, "save_attachment")

	reqs := f.requests()
	require.Len(t, reqs, 2)
	assert.Equal(t, "/gmail/v1/users/me/messages/18c1f001", reqs[0].Path)
	assert.Equal(t, "full", reqs[0].Query.Get("format"))
	assert.Equal(t, "/gmail/v1/users/me/messages/18c1f001/attachments/ANGjdJ8-menu", reqs[1].Path)
}

func TestAttachmentGetUsesInlineBodyData(t *testing.T) {
	f := newAttachmentGmail(t)
	f.addMenuMessage()
	store := &memAttachments{}
	res, err := f.runIn("attachment.get", map[string]any{"message_id": "18c1f001", "part_id": "2"}, store)
	require.NoError(t, err)
	require.False(t, res.IsError, res.Content)
	require.Len(t, store.saved, 1)
	assert.Equal(t, httpaction.AttachmentFile{Filename: "dot.png", MimeType: "image/png", Content: pngBytes}, store.saved[0])
	assert.Len(t, f.requests(), 1, "inline data needs no attachments.get")
}

func TestAttachmentGetByAttachmentID(t *testing.T) {
	f := newAttachmentGmail(t)
	f.addMenuMessage()
	store := &memAttachments{}
	res, err := f.runIn("attachment.get", map[string]any{"message_id": "18c1f001", "attachment_id": "ANGjdJ8-menu"}, store)
	require.NoError(t, err)
	require.False(t, res.IsError, res.Content)
	assert.Equal(t, "1", res.Data["part_id"], "the part the attachment id names")
	assert.Equal(t, "menu.pdf", res.Data["filename"])
	require.Len(t, store.saved, 1)
	assert.Equal(t, pdfBytes, store.saved[0].Content)
}

func TestAttachmentGetFindsANestedPart(t *testing.T) {
	f := newAttachmentGmail(t)
	f.addMenuMessage()
	store := &memAttachments{}
	res, err := f.runIn("attachment.get", map[string]any{"message_id": "18c1f001", "part_id": "3.0"}, store)
	require.NoError(t, err)
	require.False(t, res.IsError, res.Content)
	require.Len(t, store.saved, 1)
	assert.Equal(t, httpaction.AttachmentFile{Filename: "résumé.csv", MimeType: "text/csv", Content: csvBytes}, store.saved[0],
		"the RFC 2047 filename is decoded")
	assert.Equal(t, "/gmail/v1/users/me/messages/18c1f001/attachments/ANGjdJ8-resume", f.requests()[1].Path)
}

// Gmail regenerates attachment ids on every fetch, so an id from an earlier
// read may match no part of this one; it still names the attachment.
func TestAttachmentGetFetchesAnAttachmentIDNoPartCarries(t *testing.T) {
	f := newAttachmentGmail(t)
	f.addMenuMessage()
	f.blobs["ANGjdJ8-regenerated"] = pdfBytes
	store := &memAttachments{}
	res, err := f.runIn("attachment.get", map[string]any{
		"message_id": "18c1f001", "attachment_id": "ANGjdJ8-regenerated", "filename": "carte.pdf",
	}, store)
	require.NoError(t, err)
	require.False(t, res.IsError, res.Content)
	require.Len(t, store.saved, 1)
	assert.Equal(t, httpaction.AttachmentFile{Filename: "carte.pdf", MimeType: "application/pdf", Content: pdfBytes}, store.saved[0],
		"the type follows the filename when no part says")
	assert.Equal(t, "", res.Data["part_id"])

	// Without a filename it is "attachment", of no particular type.
	res, err = f.runIn("attachment.get", map[string]any{"message_id": "18c1f001", "attachment_id": "ANGjdJ8-regenerated"}, store)
	require.NoError(t, err)
	require.False(t, res.IsError, res.Content)
	require.Len(t, store.saved, 2)
	assert.Equal(t, "attachment", store.saved[1].Filename)
	assert.Equal(t, "application/octet-stream", store.saved[1].MimeType)

	// A part_id that matches nothing falls back to the attachment id too.
	res, err = f.runIn("attachment.get", map[string]any{"message_id": "18c1f001", "part_id": "9", "attachment_id": "ANGjdJ8-menu"}, store)
	require.NoError(t, err)
	require.False(t, res.IsError, res.Content)
	assert.Equal(t, "menu.pdf", res.Data["filename"])
}

func TestAttachmentGetFilenameParamOverridesThePart(t *testing.T) {
	f := newAttachmentGmail(t)
	f.addMenuMessage()
	store := &memAttachments{}
	res, err := f.runIn("attachment.get", map[string]any{"message_id": "18c1f001", "part_id": "1", "filename": "lunch.pdf"}, store)
	require.NoError(t, err)
	require.False(t, res.IsError, res.Content)
	assert.Equal(t, "lunch.pdf", store.saved[0].Filename)
	assert.Equal(t, "application/pdf", store.saved[0].MimeType)
}

func TestAttachmentGetRefusesAPartThatIsNotThere(t *testing.T) {
	f := newAttachmentGmail(t)
	f.addMenuMessage()
	store := &memAttachments{}
	res, err := f.runIn("attachment.get", map[string]any{"message_id": "18c1f001", "part_id": "7"}, store)
	require.NoError(t, err)
	require.True(t, res.IsError)
	assert.Contains(t, res.Content, `no part "7"`)
	assert.Contains(t, res.Content, "1 (menu.pdf)", "the error lists the parts there are")

	// A multipart container is a part, but not a file.
	res, err = f.runIn("attachment.get", map[string]any{"message_id": "18c1f001", "part_id": "0"}, store)
	require.NoError(t, err)
	require.True(t, res.IsError)
	assert.Contains(t, res.Content, "holds other parts")
	assert.Empty(t, store.saved)
}

func TestAttachmentGetRefusesAnAttachmentOverGmailsLimit(t *testing.T) {
	f := newAttachmentGmail(t)
	f.blobs["ANGjdJ8-huge"] = []byte("never fetched")
	f.addMessage("18c1f002", "18c1f0aa", []string{"INBOX"}, nil, map[string]any{
		"partId": "", "mimeType": "multipart/mixed", "parts": []any{
			map[string]any{"partId": "0", "mimeType": "video/mp4", "filename": "huge.mp4",
				"body": map[string]any{"attachmentId": "ANGjdJ8-huge", "size": 30 << 20}},
		},
	})
	store := &memAttachments{}
	res, err := f.runIn("attachment.get", map[string]any{"message_id": "18c1f002", "part_id": "0"}, store)
	require.NoError(t, err)
	require.True(t, res.IsError)
	assert.Contains(t, res.Content, "25 MiB")
	assert.Empty(t, store.saved)
	assert.Len(t, f.requests(), 1, "the bytes are never downloaded")
}

// What Gmail sends can be larger than its part claimed: the decoded bytes
// are held to the cap too.
func TestAttachmentGetRefusesBytesOverTheCap(t *testing.T) {
	defer gmail.SetMaxAttachmentBytes(1024)()
	f := newAttachmentGmail(t)
	f.addMenuMessage()
	f.blobs["ANGjdJ8-menu"] = bytes.Repeat([]byte("x"), 2048)
	store := &memAttachments{}
	res, err := f.runIn("attachment.get", map[string]any{"message_id": "18c1f001", "part_id": "1"}, store)
	require.NoError(t, err)
	require.True(t, res.IsError, res.Content)
	assert.Contains(t, res.Content, "larger than")
	assert.Empty(t, store.saved)
}

func TestAttachmentGetOutsideAChatIsAToolError(t *testing.T) {
	f := newAttachmentGmail(t)
	f.addMenuMessage()
	res, err := f.runIn("attachment.get", map[string]any{"message_id": "18c1f001", "part_id": "1"}, nil)
	require.NoError(t, err)
	require.True(t, res.IsError)
	assert.Contains(t, res.Content, "chat")
	assert.Empty(t, f.requests(), "Gmail is not called for bytes that cannot be kept")
}

func TestAttachmentGetMessageNotFound(t *testing.T) {
	f := newAttachmentGmail(t)
	res, err := f.runIn("attachment.get", map[string]any{"message_id": "18c1ffff", "part_id": "1"}, &memAttachments{})
	require.NoError(t, err)
	require.True(t, res.IsError)
	assert.Equal(t, 404, res.StatusCode)
	assert.Contains(t, res.Content, "not found")
}

func TestAttachmentGetAttachmentNotFound(t *testing.T) {
	f := newAttachmentGmail(t)
	f.addMenuMessage()
	res, err := f.runIn("attachment.get", map[string]any{"message_id": "18c1f001", "attachment_id": "ANGjdJ8-gone"}, &memAttachments{})
	require.NoError(t, err)
	require.True(t, res.IsError)
	assert.Equal(t, 404, res.StatusCode)
}

func TestAttachmentGetInsufficientScopeSaysReconnect(t *testing.T) {
	f := newAttachmentGmail(t)
	f.addMenuMessage()
	f.forbidden = true
	res, err := f.runIn("attachment.get", map[string]any{"message_id": "18c1f001", "part_id": "1"}, &memAttachments{})
	require.NoError(t, err)
	require.True(t, res.IsError)
	assert.Equal(t, 403, res.StatusCode)
	assert.Contains(t, res.Content, "reconnect Gmail")
}

func TestAttachmentGetNeedsAPartOrAnAttachmentID(t *testing.T) {
	f := newAttachmentGmail(t)
	_, err := f.runIn("attachment.get", map[string]any{"message_id": "18c1f001"}, &memAttachments{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "invalid params")
	assert.Empty(t, f.requests())
}

// message.get names each attachment's part and Gmail attachment id: what
// Download attachment takes.
func TestGetListsAttachmentPartAndAttachmentIDs(t *testing.T) {
	f := newAttachmentGmail(t)
	f.addMenuMessage()
	res := f.run("message.get", map[string]any{"id": "18c1f001"})
	require.False(t, res.IsError, res.Content)
	atts, _ := res.Data["attachments"].([]any)
	require.Len(t, atts, 3)
	// The output went through JSON on its way out: numbers are float64.
	assert.Equal(t, map[string]any{
		"filename": "menu.pdf", "mime_type": "application/pdf", "size": float64(len(pdfBytes)),
		"part_id": "1", "attachment_id": "ANGjdJ8-menu",
	}, atts[0])
	assert.Equal(t, "2", atts[1].(map[string]any)["part_id"])
	assert.Equal(t, "", atts[1].(map[string]any)["attachment_id"], "inline data has no attachment id")
	assert.Equal(t, "3.0", atts[2].(map[string]any)["part_id"])
}
