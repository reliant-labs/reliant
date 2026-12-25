package messageconv

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db"
)

// A file reference with no stored content is never read from its path: the
// path came from the request that made the record, and the server holds none
// of the user's files. It is reported unreadable instead.
func TestLoadFileReferenceNeverReadsItsPath(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "server-file.txt")
	require.NoError(t, os.WriteFile(path, []byte("SERVER_SECRET"), 0o600))
	repo := &MockStore{GetAttachmentFunc: func(context.Context, string) (*db.Attachment, error) {
		return &db.Attachment{ID: "legacy", Filename: "notes.txt", FilePath: path}, nil
	}}

	content, filename, err := LoadFileReference(context.Background(), "chat", "legacy", repo)
	require.Error(t, err)
	assert.Empty(t, content)
	assert.Equal(t, "notes.txt", filename)
	assert.NotContains(t, err.Error(), "SERVER_SECRET")
}

// A missing attachment is an error, not a nil dereference.
func TestLoadFileReferenceOfAMissingAttachmentIsAnError(t *testing.T) {
	t.Parallel()

	repo := &MockStore{GetAttachmentFunc: func(context.Context, string) (*db.Attachment, error) { return nil, nil }}
	_, _, err := LoadFileReference(context.Background(), "chat", "gone", repo)
	require.Error(t, err)
}
