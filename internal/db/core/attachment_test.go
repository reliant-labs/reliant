// Copyright (c) 2027 Reliant Labs
package core_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/attachment"
	"github.com/reliant-labs/reliant/internal/db/core"
)

// Every attachment type has an answer here. A new one fails until it gets one:
// a type nobody thought of is how an uploaded video came to be refused.
func TestAttachmentBlockTypeAnswersForEveryType(t *testing.T) {
	t.Parallel()
	want := map[attachment.AttachmentType]reliantv1.ContentBlockType{
		attachment.TypeImage:         reliantv1.ContentBlockType_CONTENT_BLOCK_TYPE_IMAGE,
		attachment.TypeVideo:         reliantv1.ContentBlockType_CONTENT_BLOCK_TYPE_IMAGE,
		attachment.TypeDisplay:       reliantv1.ContentBlockType_CONTENT_BLOCK_TYPE_IMAGE,
		attachment.TypeDocument:      reliantv1.ContentBlockType_CONTENT_BLOCK_TYPE_DOCUMENT,
		attachment.TypeFileReference: reliantv1.ContentBlockType_CONTENT_BLOCK_TYPE_FILE_REFERENCE,
	}
	for _, typ := range attachment.Types() {
		got, ok := core.AttachmentBlockType(string(typ))
		if typ == attachment.TypeUnsupported { // never stored
			assert.False(t, ok, typ)
			continue
		}
		assert.True(t, ok, "%s: no message can hold it", typ)
		assert.Contains(t, want, typ, "say which block %s gets", typ)
		assert.Equal(t, want[typ], got, typ)
	}
	_, ok := core.AttachmentBlockType("hologram")
	assert.False(t, ok)
}
