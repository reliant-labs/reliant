// Copyright (c) 2025 Reliant Labs

package gmail

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"mime"
	"net/url"
	"path/filepath"
	"strings"
	"time"
	"unicode"

	"github.com/reliant-labs/reliant/internal/integrations/httpaction"
	"github.com/reliant-labs/reliant/internal/integrations/ownmail"
)

// attachment.get downloads one attachment of a message and stores it as a
// chat attachment, answering with the chat attachment id. Google's Gmail MCP
// server lists a message's attachments (get_message's attachments[{id,
// filename, mimeType, partId}]) but has no tool that returns their bytes;
// this is that tool. The bytes go from Gmail straight into the chat's
// attachment store and never through the model: the id it answers with is
// what read_attachment, save_attachment and the MCP send tools' attachments
// take (their from_attachment params turn it back into content).
//
// With save_to, the file is also written to that path on the chat's machine
// (CallSite.Files, through its daemon), as generate_image's save_to does: the
// chat attachment is stored either way, so its id still works with the tools
// above, and a path that cannot be written is reported beside it rather than
// failing the download. The path is never an existing file: nothing is
// replaced. The agent tool asks for approval for such a call
// (tool.file_write_params).
//
// A part is found by part_id first: Gmail regenerates a part's attachmentId
// on every fetch of the message, so an attachment_id from an earlier read
// (get_message, message.get) may match no part of this one. Such an id still
// names the attachment for attachments.get, so it is fetched anyway, under
// the filename param or "attachment".

var (
	// maxAttachmentBytes is the largest attachment attachment.get saves,
	// decoded: 25 MiB, Gmail's own limit on a message's attachments. A var
	// so a test can lower it (export_test.go).
	maxAttachmentBytes int64 = 25 << 20
	// attachmentTimeout bounds each of attachment.get's calls: the largest
	// attachment is about 34 MB of base64 on the wire, more than
	// apiTimeout allows on a slow link.
	attachmentTimeout = 2 * time.Minute
)

// attachmentLimits bound attachment.get's calls: the base64 of the largest
// attachment, plus maxResponse for the JSON around it (attachments.get) or
// the message's other inline parts (messages.get with format=full).
func attachmentLimits() callLimits {
	return callLimits{timeout: attachmentTimeout, maxBody: base64.URLEncoding.EncodedLen(int(maxAttachmentBytes)) + maxResponse}
}

// attachmentGet is attachment.get: find the part, take its bytes (inline
// body.data, else attachments.get), and save them in the chat.
func attachmentGet(ctx context.Context, call httpaction.ExecutorCall) (*httpaction.Result, error) {
	msgID := str(call.Params["message_id"])
	partID := str(call.Params["part_id"])
	attID := str(call.Params["attachment_id"])
	name := cleanFilename(str(call.Params["filename"]))
	if partID == "" && attID == "" {
		return nil, fmt.Errorf("invalid params: give part_id or attachment_id, from Get email's attachments")
	}
	saveTo := str(call.Params["save_to"])
	store := call.Site.Attachments
	if store == nil {
		// Checked before Gmail is called: there is nowhere to keep the bytes.
		return &httpaction.Result{IsError: true, Content: "Download attachment saves the file as a chat attachment, so it " +
			"runs only in a chat, and this call is not in one. Nothing was downloaded."}, nil
	}
	if saveTo != "" && call.Site.Files == nil {
		return &httpaction.Result{IsError: true, Content: "save_to writes the file on this chat's machine, and this call has " +
			"none connected. Nothing was downloaded; call again without save_to to keep it as a chat attachment."}, nil
	}
	c, err := newAPI(call.Manifest.GetConnection().GetBaseUrl(), call.Runner.Client(), call.Credential)
	if err != nil {
		return nil, err
	}
	lim := attachmentLimits()
	msgPath := "/messages/" + url.PathEscape(msgID)
	var m apiMessage
	if err := c.doWith(ctx, lim, "GET", msgPath, url.Values{"format": {"full"}}, nil, &m); err != nil {
		return attachmentFailure(err)
	}
	if withheld(&m) {
		// A part can be the body itself, not only a file.
		return &httpaction.Result{IsError: true, Content: ownmail.Notice}, nil
	}
	p := findPart(m.Payload, func(p *apiPart) bool { return partID != "" && p.PartID == partID })
	if p == nil && attID != "" {
		p = findPart(m.Payload, func(p *apiPart) bool { return p.Body.AttachmentID == attID })
	}
	if p == nil && attID == "" {
		return &httpaction.Result{IsError: true, Content: noSuchPart(&m, msgID, partID, "has no part")}, nil
	}
	if p != nil && len(p.Parts) > 0 && p.Body.Data == "" && p.Body.AttachmentID == "" {
		// A multipart container holds parts, not bytes of its own.
		return &httpaction.Result{IsError: true, Content: noSuchPart(&m, msgID, p.PartID, "holds other parts, not a file, in part")}, nil
	}

	var file httpaction.AttachmentFile
	var data, outPartID string
	fetchID := attID
	if p != nil {
		outPartID = p.PartID
		file.Filename = cleanFilename(decodeHeader(p.Filename))
		file.MimeType, _ = partMediaType(p)
		if p.Body.Size > maxAttachmentBytes {
			return tooLarge(file.Filename, p.Body.Size), nil
		}
		data = p.Body.Data
		if p.Body.AttachmentID != "" {
			// The part's own id, fresh from this fetch, over one the caller
			// may have kept from an earlier one.
			fetchID = p.Body.AttachmentID
		}
	}
	if name != "" {
		file.Filename = name
	}
	if file.Filename == "" {
		file.Filename = "attachment"
	}
	if file.MimeType == "" {
		file.MimeType = typeByFilename(file.Filename)
	}
	if data == "" && fetchID != "" {
		var att struct {
			Size int64  `json:"size"`
			Data string `json:"data"` // base64url
		}
		if err := c.doWith(ctx, lim, "GET", msgPath+"/attachments/"+url.PathEscape(fetchID), nil, nil, &att); err != nil {
			return attachmentFailure(err)
		}
		if att.Size > maxAttachmentBytes {
			return tooLarge(file.Filename, att.Size), nil
		}
		data = att.Data
	}
	if len(data) > base64.URLEncoding.EncodedLen(int(maxAttachmentBytes)) {
		return tooLarge(file.Filename, int64(base64.RawURLEncoding.DecodedLen(len(data)))), nil
	}
	file.Content, err = decodeBase64URL(data)
	if err != nil {
		return &httpaction.Result{IsError: true, Content: fmt.Sprintf("Gmail sent %s in a form that does not decode: %v.", file.Filename, err)}, nil
	}
	if int64(len(file.Content)) > maxAttachmentBytes {
		return tooLarge(file.Filename, int64(len(file.Content))), nil
	}
	id, err := store.Save(ctx, file)
	if err != nil {
		return nil, fmt.Errorf("gmail: saving %s as a chat attachment: %w", file.Filename, err)
	}
	out := map[string]any{
		"attachment_id": id, "filename": file.Filename, "mime_type": file.MimeType, "size": len(file.Content),
		"message_id": msgID, "part_id": outPartID,
	}
	content := fmt.Sprintf("Saved %s (%s, %d bytes) from Gmail message %s as chat attachment %s. Pass attachment_id %q "+
		"to read_attachment to read it, to save_attachment to write it to a file, or as attachments[].attachment_id "+
		"of gmail__send_message, gmail__create_draft, gmail__reply or gmail__forward to send it.",
		file.Filename, file.MimeType, len(file.Content), msgID, id, id)
	if saveTo != "" {
		content += saveToFile(ctx, call.Site.Files, saveTo, &file, out)
	}
	return &httpaction.Result{StatusCode: 200, Data: out, Content: content}, nil
}

// saveToFile writes the downloaded file to path through files and says how
// that went, for the end of attachment.get's message; on success data gets
// saved_to, the path it resolved to. A failure is reported, not returned:
// the chat attachment is already stored, and its id is the way to retry
// (save_attachment).
func saveToFile(ctx context.Context, files httpaction.Files, path string, file *httpaction.AttachmentFile, data map[string]any) string {
	savedTo, err := files.Create(ctx, path, file.Content)
	if err != nil {
		return fmt.Sprintf("\n\nWARNING: it was NOT written to %s: %v. The chat attachment above has it; "+
			"save_attachment writes it to another path.", path, err)
	}
	data["saved_to"] = savedTo
	return fmt.Sprintf(" Also wrote it to %s.", savedTo)
}

// findPart is the first part of the tree, depth-first, that match accepts.
func findPart(p *apiPart, match func(*apiPart) bool) *apiPart {
	if p == nil {
		return nil
	}
	if match(p) {
		return p
	}
	for _, child := range p.Parts {
		if found := findPart(child, match); found != nil {
			return found
		}
	}
	return nil
}

// noSuchPart says what is wrong with a message's part partID (problem, e.g.
// "has no part"), and lists the attachments it has, by part id, so the next
// call can name one.
func noSuchPart(m *apiMessage, msgID, partID, problem string) string {
	var have []string
	findPart(m.Payload, func(p *apiPart) bool {
		if isAttachment(p) {
			have = append(have, fmt.Sprintf("%s (%s)", p.PartID, decodeHeader(p.Filename)))
		}
		return false
	})
	if len(have) == 0 {
		return fmt.Sprintf("Gmail message %s %s %q, and it has no attachments.", msgID, problem, partID)
	}
	return fmt.Sprintf("Gmail message %s %s %q. Its attachments, by part_id: %s.", msgID, problem, partID, strings.Join(have, ", "))
}

// attachmentFailure is a failed Gmail call as attachment.get's result: a
// response over the call's bound is an attachment too large to save, and
// anything else is asResult's.
func attachmentFailure(err error) (*httpaction.Result, error) {
	if errors.Is(err, errResponseTooLarge) {
		return tooLarge("the attachment", 0), nil
	}
	return asResult(err)
}

// tooLarge refuses an attachment over maxAttachmentBytes; size is 0 when
// unknown.
func tooLarge(name string, size int64) *httpaction.Result {
	what := name
	if size > 0 {
		what = fmt.Sprintf("%s (%d bytes)", name, size)
	}
	return &httpaction.Result{IsError: true, Content: fmt.Sprintf(
		"%s is larger than %s, the most Download attachment saves (Gmail's own limit for a message's attachments). Nothing was saved.",
		what, byteSize(maxAttachmentBytes))}
}

// byteSize writes n in MiB when it is a whole number of them, else in bytes.
func byteSize(n int64) string {
	if n >= 1<<20 && n%(1<<20) == 0 {
		return fmt.Sprintf("%d MiB", n>>20)
	}
	return fmt.Sprintf("%d bytes", n)
}

// decodeBase64URL decodes Gmail's base64url, padded or not. Standard-alphabet
// base64 and line breaks are accepted too: decoding leniently costs nothing,
// and a strict decoder would turn a harmless variation into a failure.
func decodeBase64URL(data string) ([]byte, error) {
	data = strings.Map(func(r rune) rune {
		switch {
		case r == '+':
			return '-'
		case r == '/':
			return '_'
		case r == '=' || unicode.IsSpace(r):
			return -1
		}
		return r
	}, data)
	return base64.RawURLEncoding.DecodeString(data)
}

// cleanFilename makes a filename safe to store and to write to disk later:
// no directory separators, no control characters, no surrounding space.
func cleanFilename(name string) string {
	name = strings.Map(func(r rune) rune {
		switch {
		case r == '/' || r == '\\':
			return '_'
		case unicode.IsControl(r):
			return -1
		}
		return r
	}, name)
	return strings.TrimSpace(name)
}

// typeByFilename is the media type a filename's extension names, or
// application/octet-stream, for an attachment no part describes.
func typeByFilename(name string) string {
	if t := mime.TypeByExtension(filepath.Ext(name)); t != "" {
		if mt, _, err := mime.ParseMediaType(t); err == nil {
			return mt
		}
	}
	return "application/octet-stream"
}
