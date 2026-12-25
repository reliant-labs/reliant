// Copyright (c) 2026 Reliant Labs
package tools

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"mime"
	"net/http"
	"path/filepath"
	"strings"

	"github.com/reliant-labs/reliant/internal/attachment"
	"github.com/reliant-labs/reliant/internal/integrations/chatattach"
	"github.com/reliant-labs/reliant/internal/integrations/httpaction"
	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/rctx"
)

// AttachFileToolName is the registered name for the attach_file tool.
const AttachFileToolName = ToolAttachFile

// maxAttachFileBytes is the largest file attach_file stores: what one chat
// attachment an executor stores may hold (chatattach.MaxSaveBytes), which is
// also the most any from_attachment param accepts (Gmail's 25 MiB).
const maxAttachFileBytes = chatattach.MaxSaveBytes

// AttachFileParams names the file to turn into a chat attachment.
//
// path and repo are spelled and described as on present_image: both read a
// file from the machine the way view does.
type AttachFileParams struct {
	Path     string `json:"path" jsonschema:"required,description=The file to attach. Relative paths resolve against the working directory. It must be inside the workspace or this chat's scratch directory."`
	Filename string `json:"filename,omitempty" jsonschema:"description=The name the attachment carries (what an email recipient sees). Defaults to the file's own name."`
	Repo     string `json:"repo,omitempty" jsonschema:"description=Multi-repo only. Which repo path is relative to: 'root' for the project root\\, or a repo name (e.g. 'api'\\, 'web'). Omit in single-repo projects or when path is absolute."`
}

const attachFileDescription = `Turn a file on the machine into a chat attachment, and get its attachment id.

WHEN TO USE:
- A tool takes an attachment_id and the file is one you wrote or found: a
  report to email (gmail__send_message, gmail__create_draft, gmail__reply and
  gmail__forward take attachments[].attachment_id), a PDF or CSV to send on.
- You would otherwise tell the user you "can't attach files". You can: attach
  it here, then pass the id.

HOW IT WORKS:
- The file's bytes go from the machine to Reliant's attachment store; they
  never pass through the conversation, so attaching a large or binary file
  costs no context. The result is the id, the name, the type and the size.
- The tool that takes the id reads the bytes server-side when it runs.

LIMITS:
- The file must be inside the workspace (the working directory and its
  repos) or this chat's scratch directory. Copy a file from elsewhere there
  first.
- Up to 25MB, not empty, not a directory, and not a native executable.

THIS IS NOT present_image or save_attachment:
- present_image shows an image to the user in the chat; save_attachment
  writes an attachment back to a file. This only stores the file and hands
  you its id.`

// AttachFileOutput is the structured result of one attach. Deliberately not
// attachment_ids: that field puts attachments in the timeline
// (save_message), and this file is for a tool, not for the user to look at.
type AttachFileOutput struct {
	AttachmentID string `json:"attachment_id"`
	Filename     string `json:"filename"`
	MimeType     string `json:"mime_type"`
	Size         int    `json:"size"`
	// Path is the resolved ABSOLUTE path read, as present_image reports it.
	Path string `json:"path"`
}

// attachFileTool reads a file from the machine through the daemon client and
// stores it as an attachment of the chat's owner, stamped with the chat's org
// (chatattach.Save), so an integration call in the same chat opens it again
// (chatattach.Readable).
//
// Server-run: the attachment is a database row, and the bytes are read from
// the user's disk the way present_image reads an image.
type attachFileTool struct {
	repo chatattach.Store
}

// NewAttachFileTool creates the attach_file tool.
func NewAttachFileTool(repo chatattach.Store) Tool {
	return NewToolWrapper[AttachFileParams, ToolResponse](&attachFileTool{repo: repo})
}

func (t *attachFileTool) Name() string        { return AttachFileToolName }
func (t *attachFileTool) Description() string { return attachFileDescription }

// IsReadOnly: it reads a file and stores a copy only its owner can reach;
// nothing on the machine changes and nothing leaves Reliant. Sending the
// attachment anywhere is the job of the tool that takes its id, which asks
// for whatever permission that send needs.
func (t *attachFileTool) IsReadOnly() bool { return true }

func (t *attachFileTool) RequiresPermission(AttachFileParams) (bool, error) {
	return false, nil
}

func (t *attachFileTool) Execute(tc *rctx.ToolContext, params AttachFileParams) (ToolResponse, error) {
	if t.repo == nil {
		return NewTextErrorResponse("attaching a file requires a database connection and is not available in this context"), nil
	}
	raw := strings.TrimSpace(params.Path)
	if raw == "" {
		return NewTextErrorResponse("path is required: name the file to attach"), nil
	}
	if strings.TrimSpace(tc.ChatID) == "" {
		return NewTextErrorResponse("an attachment belongs to a chat, and this call has none, so nothing was attached"), nil
	}
	if tc.Daemon == nil {
		return NewTextErrorResponse("Reading a file from the machine requires a connected daemon, and none is available in this context."), nil
	}

	path := raw
	if !filepath.IsAbs(path) {
		base, err := ResolveRepoPath(tc, params.Repo)
		if err != nil {
			return NewTextErrorResponse(fmt.Sprintf("Couldn't determine the working directory (%v); pass an absolute path.", err)), nil
		}
		path = filepath.Join(base, path)
	}
	path = filepath.Clean(path)
	if !attachFileAllowed(tc, path) {
		return NewTextErrorResponse(fmt.Sprintf(
			"%s is outside the workspace and this chat's scratch directory, so it was not attached. "+
				"attach_file reads only files under %s. Copy the file there first if it should be sent.",
			path, strings.Join(attachFileRoots(tc), " or "))), nil
	}

	stat, err := tc.Daemon.StatFile(tc.Context, path)
	switch {
	case err != nil:
		return NewTextErrorResponse(fmt.Sprintf("Could not access %s: %v", path, err)), nil
	case !stat.Exists:
		return NewTextErrorResponse(fmt.Sprintf("%s: file not found", path)), nil
	case stat.IsDir:
		return NewTextErrorResponse(fmt.Sprintf("%s is a directory; attach one file (archive a directory first, e.g. `zip -r out.zip dir`)", path)), nil
	case stat.Size == 0:
		return NewTextErrorResponse(fmt.Sprintf("%s is empty, so there is nothing to attach", path)), nil
	case stat.Size > maxAttachFileBytes:
		return NewTextErrorResponse(fmt.Sprintf("%s is %s, above the %s an attachment may hold", path,
			formatFileSize(stat.Size), formatFileSize(maxAttachFileBytes))), nil
	}

	// ReadBinaryFile, never ReadFile: the text read path decodes content as
	// UTF-8, which corrupts a PDF or an image at its first non-UTF-8 byte.
	data, err := tc.Daemon.ReadBinaryFile(tc.Context, path, maxAttachFileBytes)
	if err != nil {
		return NewTextErrorResponse(fmt.Sprintf("Could not read %s: %v", path, err)), nil
	}
	if len(data) == 0 {
		return NewTextErrorResponse(fmt.Sprintf("%s is empty, so there is nothing to attach", path)), nil
	}
	if len(data) > maxAttachFileBytes {
		return NewTextErrorResponse(fmt.Sprintf("%s is above the %s an attachment may hold", path, formatFileSize(maxAttachFileBytes))), nil
	}
	if kind := nativeExecutableKind(data); kind != "" {
		return NewTextErrorResponse(fmt.Sprintf("%s is a native executable (%s), which attach_file does not attach; mail providers refuse them too", path, kind)), nil
	}

	filename := strings.TrimSpace(params.Filename)
	if filename == "" {
		filename = filepath.Base(path)
	}
	mimeType := attachFileMIMEType(filename, data)
	id, err := chatattach.ForChat(t.repo, tc.ChatID).Save(tc.Context, httpaction.AttachmentFile{
		Filename: filename,
		MimeType: mimeType,
		Content:  data,
	})
	if err != nil {
		if errors.Is(err, httpaction.ErrAttachmentTooLarge) {
			return NewTextErrorResponse(fmt.Sprintf("%s is above the %s an attachment may hold", path, formatFileSize(maxAttachFileBytes))), nil
		}
		return NewTextErrorResponse(fmt.Sprintf("Could not store %s as an attachment: %v", path, err)), nil
	}

	logging.Debug("Attached a file from the machine",
		"chat_id", tc.ChatID, "attachment_id", id, "path", path, "bytes", len(data), "mime_type", mimeType)

	output := AttachFileOutput{AttachmentID: id, Filename: filename, MimeType: mimeType, Size: len(data), Path: path}
	text := fmt.Sprintf("Attached %s (%s, %s) as attachment id %s.\n\n"+
		"Pass this id wherever a tool takes an attachment_id (for Gmail, attachments[].attachment_id on "+
		"gmail__send_message, gmail__create_draft, gmail__reply or gmail__forward). "+
		"Its contents were not read into the conversation; the tool that takes the id reads them when it runs.",
		filename, mimeType, formatFileSize(int64(len(data))), id)
	return WithResponseMetadata(NewTextResponse(text), output), nil
}

// attachFileRoots are the directories attach_file reads from: the workspace
// (a group chat's folder, where its calls start and which links each of its
// projects; the worktree, and the project checkout it was made from, under
// which every repo of the chat lives) and the chat's scratch directory, which
// the prompt names as ~/.reliant/scratch/<chat>/ (scratchDirGuidance).
func attachFileRoots(tc *rctx.ToolContext) []string {
	var roots []string
	if tc.GroupFolder != "" {
		roots = append(roots, filepath.Clean(tc.GroupFolder))
	}
	if tc.Worktree != nil && tc.Worktree.Path != "" {
		roots = append(roots, filepath.Clean(tc.Worktree.Path))
	}
	if tc.Project != nil && tc.Project.Checkout != "" {
		roots = append(roots, filepath.Clean(tc.Project.Checkout))
	}
	if tc.ChatID != "" {
		roots = append(roots, "~/.reliant/scratch/"+tc.ChatID)
	}
	return roots
}

// attachFileAllowed reports whether path, absolute and cleaned, is inside the
// workspace or the chat's scratch directory.
//
// The check is lexical. The server does not know the machine's home
// directory, so the scratch directory is recognised by its own name: a
// .reliant/scratch/<chat id> directory, which no other chat's id matches.
// Symlinks are not resolved (the daemon client has no realpath), so this
// confines what an agent names, not what a link it made points at; the agent
// can copy any file it can read into the workspace anyway. What it buys is
// that a file goes out only after the transcript shows it placed there.
func attachFileAllowed(tc *rctx.ToolContext, path string) bool {
	if !filepath.IsAbs(path) {
		return false
	}
	for _, root := range attachFileRoots(tc) {
		if strings.HasPrefix(root, "~") {
			continue
		}
		if pathWithin(root, path) {
			return true
		}
	}
	if tc.ChatID == "" {
		return false
	}
	scratch := string(filepath.Separator) + filepath.Join(".reliant", "scratch", tc.ChatID) + string(filepath.Separator)
	return strings.Contains(path, scratch)
}

// pathWithin reports whether path is root or below it.
func pathWithin(root, path string) bool {
	rel, err := filepath.Rel(root, path)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel))
}

// attachFileMIMEType is the attachment's type: the one an upload of the same
// name gets (attachment.GetMimeType), then the system's table for the
// extension, then a sniff of the bytes.
func attachFileMIMEType(filename string, data []byte) string {
	ext := strings.ToLower(filepath.Ext(filename))
	if t := attachment.GetMimeType(ext); t != "application/octet-stream" {
		return t
	}
	if t := mime.TypeByExtension(ext); t != "" {
		if media, _, err := mime.ParseMediaType(t); err == nil {
			return media
		}
	}
	if t, _, err := mime.ParseMediaType(http.DetectContentType(data)); err == nil {
		return t
	}
	return "application/octet-stream"
}

// nativeExecutableKind names the executable format data starts with, or ""
// when it is not one: ELF, PE (Windows) and Mach-O, the formats a machine
// runs directly. Mail providers refuse them, and an agent has no reason to
// send one.
func nativeExecutableKind(data []byte) string {
	switch {
	case bytes.HasPrefix(data, []byte("\x7fELF")):
		return "ELF"
	case isPE(data):
		return "Windows PE"
	case bytes.HasPrefix(data, []byte{0xfe, 0xed, 0xfa, 0xce}), bytes.HasPrefix(data, []byte{0xfe, 0xed, 0xfa, 0xcf}),
		bytes.HasPrefix(data, []byte{0xce, 0xfa, 0xed, 0xfe}), bytes.HasPrefix(data, []byte{0xcf, 0xfa, 0xed, 0xfe}):
		return "Mach-O"
	}
	return ""
}

// isPE reports a Windows PE image: the "MZ" DOS header whose e_lfanew (the
// little-endian offset at 0x3c) points at the "PE\0\0" signature. "MZ" alone
// is two letters a text file can start with.
func isPE(data []byte) bool {
	if len(data) < 0x40 || !bytes.HasPrefix(data, []byte("MZ")) {
		return false
	}
	off := int(binary.LittleEndian.Uint32(data[0x3c:0x40]))
	return off >= 0x40 && off+4 <= len(data) && bytes.Equal(data[off:off+4], []byte("PE\x00\x00"))
}
