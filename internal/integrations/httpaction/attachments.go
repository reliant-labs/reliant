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
	// ErrAttachmentTooLarge: the attachment (or file) is over the caller's
	// cap.
	ErrAttachmentTooLarge = errors.New("attachment too large")
	// ErrFileNotFound: no file at that path, or the path is a directory.
	ErrFileNotFound = errors.New("file not found")
	// ErrFileExists: Files.Create was given a path that already exists.
	ErrFileExists = errors.New("file already exists")
)

// Files reads and creates files on the machine a call's chat works on: for
// an integration param that takes a file path in place of an attachment id
// (McpAttachmentParam.path_param), and for one that saves what the call
// fetched to a path (gmail's attachment.get save_to). The servers never see a
// user's disk: an implementation goes through the chat's daemon, resolves a
// relative path against the chat's workspace, and is held to the daemon's
// per-chat path policy. The bytes never pass through the model.
type Files interface {
	// Read returns a file's bytes, with its base name and the media type
	// its extension names. A missing path, or a directory, is
	// ErrFileNotFound; a file over maxBytes is ErrAttachmentTooLarge
	// (maxBytes <= 0 means no cap). Any other error is the daemon's
	// refusal or failure, worded for the agent.
	Read(ctx context.Context, path string, maxBytes int64) (*AttachmentFile, error)
	// Create writes content to a new file at path, creating its parent
	// directories, and returns the path it resolved to. It never replaces
	// a file: an existing path (a directory included) is ErrFileExists,
	// and nothing is written. Any other error is the daemon's refusal or
	// failure, worded for the agent.
	Create(ctx context.Context, path string, content []byte) (string, error)
}
