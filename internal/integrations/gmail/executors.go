// Copyright (c) 2025 Reliant Labs

package gmail

import (
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/mail"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/net/html/charset"
	"golang.org/x/text/transform"

	"github.com/reliant-labs/reliant/internal/integrations/httpaction"
	"github.com/reliant-labs/reliant/internal/integrations/ownmail"
)

// Executor names, as the manifest writes them after "go:".
const (
	SendExecutor          = "gmail.message_send"
	ListExecutor          = "gmail.message_list"
	GetExecutor           = "gmail.message_get"
	DraftCreateExecutor   = "gmail.draft_create"
	ThreadGetExecutor     = "gmail.thread_get"
	AttachmentGetExecutor = "gmail.attachment_get"
)

func init() {
	httpaction.Executors().MustRegister(SendExecutor, send)
	httpaction.Executors().MustRegister(ListExecutor, list)
	httpaction.Executors().MustRegister(GetExecutor, get)
	httpaction.Executors().MustRegister(DraftCreateExecutor, draftCreate)
	httpaction.Executors().MustRegister(ThreadGetExecutor, threadGet)
	httpaction.Executors().MustRegister(AttachmentGetExecutor, attachmentGet)
}

// messageResponse is the Message resource messages.send answers with, and
// the nested message of drafts.create's Draft (id, threadId, labelIds).
type messageResponse struct {
	ID       string   `json:"id"`
	ThreadID string   `json:"threadId"`
	LabelIDs []string `json:"labelIds"`
}

// draftResponse is drafts.create's answer: the draft's own id and the message
// it holds.
type draftResponse struct {
	ID      string          `json:"id"`
	Message messageResponse `json:"message"`
}

// outgoing is the message both message.send and draft.create post, read from
// the params and built once, so a bad param is refused before any call to
// Gmail. A draft may name no recipient yet; a sent message may not.
type outgoing struct {
	msg      Message
	threadID string
}

func readOutgoing(p map[string]any, draft bool) (*outgoing, error) {
	msg := Message{
		From: str(p["from"]),
		To:   strings2(p["to"]), Cc: strings2(p["cc"]), Bcc: strings2(p["bcc"]),
		Subject: str(p["subject"]), Text: str(p["text"]), HTML: str(p["html"]),
		InReplyTo: str(p["in_reply_to"]), References: str(p["references"]),
		Draft: draft,
	}
	threadID := str(p["thread_id"])
	if msg.InReplyTo != "" && threadID == "" {
		// Gmail threads only when threadId is on the request AND the headers
		// match; without the id the reply would land as a new thread.
		return nil, fmt.Errorf("invalid params: a reply (in_reply_to) also needs thread_id")
	}
	if threadID != "" && msg.InReplyTo != "" && !strings.HasPrefix(strings.ToLower(strings.TrimSpace(msg.Subject)), "re:") {
		msg.Subject = "Re: " + msg.Subject
	}
	if _, err := Build(msg); err != nil {
		return nil, fmt.Errorf("invalid params: %w", err)
	}
	return &outgoing{msg: msg, threadID: threadID}, nil
}

// body is the request body: the base64url RFC 2822 message under "raw", plus
// "threadId" for a reply.
func (o *outgoing) body() (map[string]any, error) {
	raw, err := Build(o.msg)
	if err != nil {
		return nil, fmt.Errorf("invalid params: %w", err)
	}
	body := map[string]any{"raw": EncodeRaw(raw)}
	if o.threadID != "" {
		body["threadId"] = o.threadID
	}
	return body, nil
}

// sendAs is one users.settings.sendAs entry: an address the mailbox may send
// as.
type sendAs struct {
	SendAsEmail        string `json:"sendAsEmail"`
	DisplayName        string `json:"displayName"`
	ReplyToAddress     string `json:"replyToAddress"`
	IsPrimary          bool   `json:"isPrimary"`
	IsDefault          bool   `json:"isDefault"`
	VerificationStatus string `json:"verificationStatus"`
}

// usable reports whether Gmail sends as this address rather than rewriting
// the From to the primary: the primary itself (which carries no
// verificationStatus), or an alias whose verification was accepted.
func (s sendAs) usable() bool { return s.IsPrimary || s.VerificationStatus == "accepted" }

// resolveFrom checks the message's From against the mailbox's sendAs list,
// read live for this call: never from the caller's say-so, and never from a
// cache an alias could have been removed from since. Gmail would quietly send
// a From it does not accept from the primary address instead, so a From that
// is not the primary or an accepted alias is refused, and nothing is sent.
//
// On success the From is the alias as Gmail spells it, with the caller's
// display name, or the alias's configured one when the caller gave none (and
// it passes the same display-name check). A non-nil Result is Gmail's
// failure answering the list call. A refusal wraps errFromNotSendable.
//
// Race: an alias removed or unverified between this check and the send is
// not refused; Gmail then rewrites the From to the primary address.
func (o *outgoing) resolveFrom(ctx context.Context, c *api) (*httpaction.Result, error) {
	if o.msg.From == "" {
		return nil, nil
	}
	want, err := ParseFrom(o.msg.From)
	if err != nil {
		return nil, fmt.Errorf("invalid params: %w", err)
	}
	var list struct {
		SendAs []sendAs `json:"sendAs"`
	}
	if err := c.do(ctx, "GET", "/settings/sendAs", nil, nil, &list); err != nil {
		return asResult(err)
	}
	for _, s := range list.SendAs {
		if !strings.EqualFold(s.SendAsEmail, want.Address) {
			continue
		}
		if !s.usable() {
			status := s.VerificationStatus
			if status == "" {
				status = "unverified"
			}
			return nil, fmt.Errorf("invalid params: %w: from: %s is a send-as address of this Gmail account but its verification is %s, not accepted; finish verifying it in Gmail's settings (Accounts, Send mail as) or omit from", errFromNotSendable, s.SendAsEmail, status)
		}
		name := want.Name
		if name == "" && checkDisplayName(s.DisplayName) == nil {
			name = s.DisplayName
		}
		o.msg.From = (&mail.Address{Name: name, Address: s.SendAsEmail}).String()
		return nil, nil
	}
	return nil, fmt.Errorf("invalid params: %w: from: %s is not a send-as address of this Gmail account; use the primary address or an accepted alias (List send-as addresses), or omit from", errFromNotSendable, want.Address)
}

// errFromNotSendable starts the refusal of a from the mailbox cannot send as
// (a pending alias, or not one of its addresses). The action framework has no
// error code for a params refusal, and the runner hands an error on as
// scrubbed text (the chain does not survive it), so "from_not_sendable" in
// the message is the stable code a caller matches on.
var errFromNotSendable = errors.New("from_not_sendable")

// send is message.send: build the RFC 2822 message, base64url it, POST it.
func send(ctx context.Context, call httpaction.ExecutorCall) (*httpaction.Result, error) {
	o, err := readOutgoing(call.Params, false)
	if err != nil {
		return nil, err
	}
	c, err := newAPI(call.Manifest.GetConnection().GetBaseUrl(), call.Runner.Client(), call.Credential)
	if err != nil {
		return nil, err
	}
	if res, err := o.resolveFrom(ctx, c); res != nil || err != nil {
		return res, err
	}
	body, err := o.body()
	if err != nil {
		return nil, err
	}
	var out messageResponse
	if err := c.do(ctx, "POST", "/messages/send", nil, body, &out); err != nil {
		return asResult(err)
	}
	return &httpaction.Result{StatusCode: 200, Data: map[string]any{
		"id": out.ID, "thread_id": out.ThreadID, "label_ids": anyStrings(out.LabelIDs),
	}}, nil
}

// draftCreate is draft.create: the same message as send, saved to Drafts
// through drafts.create. Nothing is sent.
func draftCreate(ctx context.Context, call httpaction.ExecutorCall) (*httpaction.Result, error) {
	o, err := readOutgoing(call.Params, true)
	if err != nil {
		return nil, err
	}
	c, err := newAPI(call.Manifest.GetConnection().GetBaseUrl(), call.Runner.Client(), call.Credential)
	if err != nil {
		return nil, err
	}
	if res, err := o.resolveFrom(ctx, c); res != nil || err != nil {
		return res, err
	}
	msg, err := o.body()
	if err != nil {
		return nil, err
	}
	var out draftResponse
	if err := c.do(ctx, "POST", "/drafts", nil, map[string]any{"message": msg}, &out); err != nil {
		return asResult(err)
	}
	return &httpaction.Result{StatusCode: 200, Data: map[string]any{
		"draft_id": out.ID, "message_id": out.Message.ID, "thread_id": out.Message.ThreadID,
		"label_ids": anyStrings(out.Message.LabelIDs),
	}}, nil
}

// apiMessage is the slice of a Gmail Message resource this package reads.
type apiMessage struct {
	ID           string      `json:"id"`
	ThreadID     string      `json:"threadId"`
	LabelIDs     []string    `json:"labelIds"`
	Snippet      string      `json:"snippet"`
	InternalDate string      `json:"internalDate"` // ms since the epoch, as a string
	Payload      *apiPart    `json:"payload"`
	HistoryID    string      `json:"historyId"`
	SizeEstimate json.Number `json:"sizeEstimate"`
}

type apiPart struct {
	PartID   string      `json:"partId"`
	MimeType string      `json:"mimeType"`
	Filename string      `json:"filename"`
	Headers  []apiHeader `json:"headers"`
	Body     struct {
		AttachmentID string `json:"attachmentId"`
		Size         int64  `json:"size"`
		Data         string `json:"data"` // base64url
	} `json:"body"`
	Parts []*apiPart `json:"parts"`
}

type apiHeader struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

// metadataHeaders are the headers asked for with format=metadata and
// flattened into every message's output.
var metadataHeaders = []string{"From", "To", "Cc", "Subject", "Date", "Message-ID", "References"}

// get is message.get: fetch the message and flatten it.
func get(ctx context.Context, call httpaction.ExecutorCall) (*httpaction.Result, error) {
	id := str(call.Params["id"])
	format := str(call.Params["format"])
	if format == "" {
		format = "full"
	}
	maxChars := intParam(call.Params["max_body_chars"], 20000)
	c, err := newAPI(call.Manifest.GetConnection().GetBaseUrl(), call.Runner.Client(), call.Credential)
	if err != nil {
		return nil, err
	}
	q := url.Values{"format": {format}}
	if format == "metadata" {
		q["metadataHeaders"] = metadataHeaders
	}
	var m apiMessage
	if err := c.do(ctx, "GET", "/messages/"+url.PathEscape(id), q, nil, &m); err != nil {
		return asResult(err)
	}
	if withheld(&m) {
		return &httpaction.Result{IsError: true, Content: ownmail.Notice}, nil
	}
	data := flatten(&m)
	if format == "full" && m.Payload != nil {
		var b bodies
		b.walk(m.Payload)
		text, textCut := cut(b.text, maxChars)
		html, htmlCut := cut(b.html, maxChars)
		data["text"], data["html"], data["truncated"] = text, html, textCut || htmlCut
		data["attachments"] = b.attachments
	}
	return &httpaction.Result{StatusCode: 200, Data: data}, nil
}

// threadHeaders are the headers thread.get asks for with format=metadata:
// message.get's, plus what a reply and an auto-reply check need.
var threadHeaders = append(append([]string(nil), metadataHeaders...), "In-Reply-To", "Auto-Submitted", "Precedence")

// apiThread is the slice of a Gmail Thread resource this package reads.
type apiThread struct {
	ID       string       `json:"id"`
	Messages []apiMessage `json:"messages"`
}

// threadGet is thread.get: fetch a thread and flatten each of its messages
// as message.get does, with the threading and auto-reply headers, and with
// format full each message's decoded body.
func threadGet(ctx context.Context, call httpaction.ExecutorCall) (*httpaction.Result, error) {
	id := str(call.Params["id"])
	format := str(call.Params["format"])
	if format == "" {
		format = "full"
	}
	maxChars := intParam(call.Params["max_body_chars"], 20000)
	budget := min(intParam(call.Params["max_total_chars"], defaultThreadChars), maxThreadChars)
	c, err := newAPI(call.Manifest.GetConnection().GetBaseUrl(), call.Runner.Client(), call.Credential)
	if err != nil {
		return nil, err
	}
	q := url.Values{"format": {format}}
	if format == "metadata" {
		q["metadataHeaders"] = threadHeaders
	}
	var t apiThread
	if err := c.do(ctx, "GET", "/threads/"+url.PathEscape(id), q, nil, &t); err != nil {
		return asResult(err)
	}
	// Drafts are not part of the conversation anyone received: leave them
	// out, and count them.
	kept := t.Messages[:0]
	drafts, own := 0, false
	for _, m := range t.Messages {
		if withheld(&m) {
			own = true
			continue
		}
		if slices.Contains(m.LabelIDs, "DRAFT") {
			drafts++
			continue
		}
		kept = append(kept, m)
	}
	t.Messages = kept
	if own && len(kept) == 0 {
		return &httpaction.Result{IsError: true, Content: ownmail.Notice}, nil
	}
	// Oldest first by when Gmail received each message, whatever order the
	// API answered in, so "the newest" below really is. Stable: messages
	// with the same (or no) internalDate keep Gmail's order, and one without
	// a date sorts first.
	slices.SortStableFunc(t.Messages, func(a, b apiMessage) int {
		return cmp.Compare(receivedMillis(a.InternalDate), receivedMillis(b.InternalDate))
	})
	// Keep the newest maxThreadMessages: a long thread's latest messages are
	// the ones a reply check reads.
	omitted := 0
	if len(t.Messages) > maxThreadMessages {
		omitted = len(t.Messages) - maxThreadMessages
		t.Messages = t.Messages[omitted:]
	}
	messages := make([]any, len(t.Messages))
	// Bodies are filled newest first from one budget across the thread, so
	// the output stays bounded however long the thread is (a workflow
	// action's output must fit a Temporal payload), and what the budget
	// cuts is the oldest text.
	for i := len(t.Messages) - 1; i >= 0; i-- {
		m := &t.Messages[i]
		data := flatten(m)
		h := headerMap(m)
		data["in_reply_to"], data["auto_submitted"], data["precedence"] = h["in-reply-to"], h["auto-submitted"], h["precedence"]
		if format == "full" && m.Payload != nil {
			var b bodies
			b.walk(m.Payload)
			// Only the text, or the HTML of a message with no text part:
			// both would spend the budget twice on the same content.
			key, body := "text", b.text
			if b.text == "" && b.html != "" {
				key, body = "html", b.html
			}
			out, cutByMax := cut(body, maxChars)
			out, cutByBudget := cut(out, budget)
			budget -= utf8.RuneCountInString(out)
			data[key], data["truncated"] = out, cutByMax || cutByBudget
		}
		messages[i] = data
	}
	out := map[string]any{"id": t.ID, "messages": messages, "messages_omitted": omitted, "drafts_omitted": drafts}
	if own {
		out["notice"] = ownmail.Notice
	}
	return &httpaction.Result{StatusCode: 200, Data: out}, nil
}

// withheld reports whether m is one of Reliant's own sign-in mails, which no
// read returns (internal/integrations/ownmail).
func withheld(m *apiMessage) bool {
	h := headerMap(m)
	return ownmail.Withheld(h["from"], h["subject"])
}

// receivedMillis is Gmail's internalDate (ms since the epoch, as a string),
// or 0 when it is absent or not a number.
func receivedMillis(ms string) int64 {
	n, err := strconv.ParseInt(ms, 10, 64)
	if err != nil {
		return 0
	}
	return n
}

const (
	// maxThreadMessages is how many of a thread's messages thread.get
	// returns, the newest.
	maxThreadMessages = 50
	// defaultThreadChars and maxThreadChars bound thread.get's bodies all
	// together (max_total_chars): well under Temporal's 2 MB payload limit
	// even when every character takes several bytes.
	defaultThreadChars = 100000
	maxThreadChars     = 400000
)

// intParam is a positive integer param, whether it came from JSON (float64)
// or from Go (an int); def when it is absent or not positive.
func intParam(v any, def int) int {
	var n int
	switch x := v.(type) {
	case float64:
		n = int(x)
	case int:
		n = x
	case int64:
		n = int(x)
	case json.Number:
		i, err := x.Int64()
		if err != nil {
			return def
		}
		n = int(i)
	}
	if n <= 0 {
		return def
	}
	return n
}

// headerMap is a message's headers by lower-cased name, the first of each,
// RFC 2047 decoded.
func headerMap(m *apiMessage) map[string]string {
	h := map[string]string{}
	if m.Payload != nil {
		for _, hdr := range m.Payload.Headers {
			key := strings.ToLower(hdr.Name)
			if _, seen := h[key]; !seen {
				h[key] = decodeHeader(hdr.Value)
			}
		}
	}
	return h
}

// flatten is a message's identity, labels, snippet and headers — what both
// message.get and the trigger payload carry.
func flatten(m *apiMessage) map[string]any {
	h := headerMap(m)
	return map[string]any{
		"id": m.ID, "thread_id": m.ThreadID, "label_ids": anyStrings(m.LabelIDs), "snippet": m.Snippet,
		"internal_date": internalDate(m.InternalDate),
		"from":          h["from"], "to": h["to"], "cc": h["cc"], "subject": h["subject"], "date": h["date"],
		"message_id": h["message-id"], "references": h["references"],
	}
}

// bodies collects a message's text and HTML bodies and its attachments.
type bodies struct {
	text, html  string
	attachments []any
}

// walk visits the part tree depth-first. The first text/plain and the first
// text/html that are not attachments are the bodies (in multipart/alternative
// they are the same content); a part with a filename or attachmentId is an
// attachment, listed with the part_id and attachment_id attachment.get takes,
// and never fetched here.
func (b *bodies) walk(p *apiPart) {
	if p == nil {
		return
	}
	mediaType, params := partMediaType(p)
	if isAttachment(p) {
		b.attachments = append(b.attachments, map[string]any{
			"filename": decodeHeader(p.Filename), "mime_type": mediaType, "size": p.Body.Size,
			"part_id": p.PartID, "attachment_id": p.Body.AttachmentID,
		})
		return
	}
	switch {
	case strings.HasPrefix(mediaType, "multipart/"):
		for _, child := range p.Parts {
			b.walk(child)
		}
	case mediaType == "text/plain" && b.text == "":
		b.text = decodeBody(p.Body.Data, params["charset"])
	case mediaType == "text/html" && b.html == "":
		b.html = decodeBody(p.Body.Data, params["charset"])
	default:
		for _, child := range p.Parts {
			b.walk(child)
		}
	}
}

// isAttachment reports whether a part is an attachment rather than a body:
// it has a filename, or its bytes are held apart (body.attachmentId).
func isAttachment(p *apiPart) bool { return p.Filename != "" || p.Body.AttachmentID != "" }

// partMediaType is a part's media type, lower-cased, and its parameters: its
// Content-Type header when that parses, else Gmail's mimeType.
func partMediaType(p *apiPart) (string, map[string]string) {
	mediaType, params, _ := mime.ParseMediaType(p.MimeType)
	if mediaType == "" {
		mediaType = strings.ToLower(p.MimeType)
	}
	for _, h := range p.Headers {
		if strings.EqualFold(h.Name, "Content-Type") {
			if mt, ps, err := mime.ParseMediaType(h.Value); err == nil {
				mediaType, params = mt, ps
			}
		}
	}
	return mediaType, params
}

// decodeBody turns a part's body.data (base64url; Gmail has already undone
// the part's Content-Transfer-Encoding) into UTF-8 text.
func decodeBody(data, cs string) string {
	if data == "" {
		return ""
	}
	raw, err := base64.URLEncoding.DecodeString(data)
	if err != nil {
		raw, err = base64.RawURLEncoding.DecodeString(strings.TrimRight(data, "="))
		if err != nil {
			return ""
		}
	}
	if cs == "" || strings.EqualFold(cs, "utf-8") || strings.EqualFold(cs, "us-ascii") {
		return strings.ToValidUTF8(string(raw), "\uFFFD")
	}
	if enc, _ := charset.Lookup(cs); enc != nil {
		if out, _, err := transform.Bytes(enc.NewDecoder(), raw); err == nil {
			return string(out)
		}
	}
	return strings.ToValidUTF8(string(raw), "\uFFFD")
}

// headerDecoder decodes RFC 2047 encoded-words in any charset x/text knows.
var headerDecoder = &mime.WordDecoder{CharsetReader: func(cs string, input io.Reader) (io.Reader, error) {
	enc, _ := charset.Lookup(cs)
	if enc == nil {
		return nil, fmt.Errorf("unknown charset %q", cs)
	}
	return transform.NewReader(input, enc.NewDecoder()), nil
}}

func decodeHeader(v string) string {
	if out, err := headerDecoder.DecodeHeader(v); err == nil {
		return out
	}
	return v
}

// internalDate renders Gmail's ms-since-epoch string as RFC 3339; "" when it
// is absent or not a number.
func internalDate(ms string) string {
	n, err := strconv.ParseInt(ms, 10, 64)
	if err != nil || n <= 0 {
		return ""
	}
	return time.UnixMilli(n).UTC().Format(time.RFC3339)
}

func cut(s string, n int) (string, bool) {
	if utf8.RuneCountInString(s) <= n {
		return s, false
	}
	r := []rune(s)
	return string(r[:n]), true
}

func str(v any) string {
	s, _ := v.(string)
	return strings.TrimSpace(s)
}

func strings2(v any) []string {
	list, _ := v.([]any)
	out := make([]string, 0, len(list))
	for _, e := range list {
		if s, ok := e.(string); ok && strings.TrimSpace(s) != "" {
			out = append(out, strings.TrimSpace(s))
		}
	}
	return out
}

func anyStrings(in []string) []any {
	out := make([]any, len(in))
	for i, s := range in {
		out[i] = s
	}
	return out
}
