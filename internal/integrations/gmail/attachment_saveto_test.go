// Copyright (c) 2025 Reliant Labs

package gmail_test

import (
	"context"
	"fmt"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/integrations/httpaction"
)

// memFiles is a chat's machine: Create keeps a new file under /work and
// refuses an existing one, as the daemon does.
type memFiles struct {
	mu    sync.Mutex
	files map[string][]byte
}

func (m *memFiles) Read(context.Context, string, int64) (*httpaction.AttachmentFile, error) {
	return nil, httpaction.ErrFileNotFound
}

func (m *memFiles) Create(_ context.Context, path string, content []byte) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	resolved := "/work/" + path
	if _, ok := m.files[resolved]; ok {
		return "", fmt.Errorf("%w: %s; nothing was replaced", httpaction.ErrFileExists, resolved)
	}
	if m.files == nil {
		m.files = map[string][]byte{}
	}
	m.files[resolved] = append([]byte(nil), content...)
	return resolved, nil
}

// runOn is runIn on a chat whose machine's files are files (nil: none).
func (a *attachmentGmail) runOn(params map[string]any, store httpaction.Attachments, files httpaction.Files) (*httpaction.Result, error) {
	m, act := a.action("attachment.get")
	site := httpaction.CallSite{RunID: "run-1", NodeID: "n", ToolCallID: "tc-1", Attachments: store}
	if files != nil {
		site.Files = files
	}
	return a.runner().RunAuthenticated(context.Background(), m, act, params, staticSource{}, site)
}

// save_to also writes the downloaded file on the chat's machine; the chat
// attachment is stored either way.
func TestAttachmentGetSaveTo(t *testing.T) {
	a := newAttachmentGmail(t)
	a.addMenuMessage()
	store, files := &memAttachments{}, &memFiles{}
	res, err := a.runOn(map[string]any{"message_id": "18c1f001", "part_id": "1", "save_to": "docs/menu.pdf"}, store, files)
	require.NoError(t, err)
	require.False(t, res.IsError, res.Content)
	assert.Equal(t, pdfBytes, files.files["/work/docs/menu.pdf"])
	require.Len(t, store.saved, 1, "the chat attachment is stored too")
	assert.Equal(t, "att-1", res.Data["attachment_id"])
	assert.Equal(t, "/work/docs/menu.pdf", res.Data["saved_to"])
	assert.Contains(t, res.Content, "Also wrote it to /work/docs/menu.pdf.")

	// An existing file is never replaced: the download still succeeds as a
	// chat attachment, and the message says the write did not happen.
	res, err = a.runOn(map[string]any{"message_id": "18c1f001", "part_id": "2", "save_to": "docs/menu.pdf"}, store, files)
	require.NoError(t, err)
	assert.False(t, res.IsError, res.Content)
	assert.Equal(t, pdfBytes, files.files["/work/docs/menu.pdf"], "the existing file is untouched")
	assert.NotContains(t, res.Data, "saved_to")
	assert.Contains(t, res.Content, "NOT written to docs/menu.pdf")
	assert.Contains(t, res.Content, "save_attachment")
	assert.Equal(t, "att-2", res.Data["attachment_id"])
}

// Without a machine, save_to is refused before Gmail is called.
func TestAttachmentGetSaveToNeedsAMachine(t *testing.T) {
	a := newAttachmentGmail(t)
	a.addMenuMessage()
	store := &memAttachments{}
	res, err := a.runOn(map[string]any{"message_id": "18c1f001", "part_id": "1", "save_to": "menu.pdf"}, store, nil)
	require.NoError(t, err)
	assert.True(t, res.IsError)
	assert.Contains(t, res.Content, "Nothing was downloaded")
	assert.Empty(t, store.saved)
	assert.Empty(t, a.requests(), "Gmail was never called")
}
