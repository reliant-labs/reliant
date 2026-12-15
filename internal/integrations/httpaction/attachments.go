package httpaction

import (
	"context"
	"errors"
)

// Attachments is the chat attachments an executor may read and store for one
// call (CallSite.Attachments): files moved by reference, so their bytes never
// pass through the model. An implementation is bound to the user the call
// acts for and to the chat it runs in, and enforces both: Open returns only an
// attachment that user may read, and Save stores one that user owns.
type Attachments interface {
	// Open returns an attachment's metadata and bytes. An attachment that
	// does not exist, that the user may not read, or that stores no bytes
	// (a file reference) is ErrAttachmentNotFound, so an id is never an
	// oracle for another user's files. An attachment over maxBytes is
	// ErrAttachmentTooLarge (maxBytes <= 0 means no cap).
	Open(ctx context.Context, id string, maxBytes int64) (*AttachmentFile, error)
	// Save stores f as a new chat attachment owned by the user and returns
	// its id, which read_attachment, save_attachment and the integration
	// params that take an attachment id accept.
	Save(ctx context.Context, f AttachmentFile) (string, error)
}

// AttachmentFile is one attachment's bytes and what they are.
type AttachmentFile struct {
	Filename string
	MimeType string
	Content  []byte
}

var (
	// ErrAttachmentNotFound: no attachment with that id that the call's user
	// may read.
	ErrAttachmentNotFound = errors.New("attachment not found")
	// ErrAttachmentTooLarge: the attachment is over the caller's cap.
	ErrAttachmentTooLarge = errors.New("attachment too large")
)
