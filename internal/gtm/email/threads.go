// Copyright (c) 2026 Reliant Labs

package email

import (
	"context"
	"errors"
	"fmt"
	"net/mail"
	"strings"
	"time"
	"unicode"

	"github.com/reliant-labs/forge/pkg/svcerr"
	"golang.org/x/net/html"

	"github.com/reliant-labs/reliant/internal/gtm"
	"github.com/reliant-labs/reliant/internal/integrations/catalog"
	"github.com/reliant-labs/reliant/internal/integrations/httpaction"
	"github.com/reliant-labs/reliant/internal/integrations/writeledger"
)

// ThreadAction is the catalog action ThreadReader reads a thread with.
const ThreadAction = "gmail/thread.get@1"

// maxThreadChars bounds a thread read's bodies all together (thread.get's
// max_total_chars): a refresh stores at most this much text.
const maxThreadChars = 200000

// ThreadDeps are ThreadReader's collaborators.
type ThreadDeps struct {
	// Runner runs the catalog actions. *httpaction.Runner satisfies it.
	// Required.
	Runner writeledger.Runner
	// Credentials authenticates the read as the person asking. Required.
	Credentials MemberReads
	// Catalog resolves ThreadAction and GetAction; nil is the builtin
	// catalog.
	Catalog ActionCatalog
}

// ThreadReader reads a sent email's Gmail thread through a person's
// connection, their own or their org's (gmail/thread.get@1,
// gmail/message.get@1), read-only. It implements gtm.Threads.
type ThreadReader struct {
	runner writeledger.Runner
	creds  MemberReads
	thread *catalog.Action
	get    *catalog.Action
}

var _ gtm.Threads = (*ThreadReader)(nil)

// NewThreadReader builds the reader. A missing runner or credential source
// is an error: a thread is only ever read as the person asking.
func NewThreadReader(deps ThreadDeps) (*ThreadReader, error) {
	if deps.Runner == nil || deps.Credentials == nil {
		return nil, errors.New("email: a runner and a credential source are required to read threads")
	}
	c := deps.Catalog
	if c == nil {
		builtin, err := catalog.Builtin()
		if err != nil {
			return nil, fmt.Errorf("email: load the integrations catalog: %w", err)
		}
		c = builtin
	}
	thread, err := c.Resolve(ThreadAction)
	if err != nil {
		return nil, fmt.Errorf("email: %w", err)
	}
	get, err := c.Resolve(GetAction)
	if err != nil {
		return nil, fmt.Errorf("email: %w", err)
	}
	return &ThreadReader{runner: deps.Runner, creds: deps.Credentials, thread: thread, get: get}, nil
}

// GetThread implements gtm.Threads: threadID through connectionID ("" the
// actor's default), read-only.
func (r *ThreadReader) GetThread(ctx context.Context, actor gtm.Actor, connectionID, threadID string) (gtm.GmailThread, error) {
	params := map[string]any{"id": threadID, "format": "full", "max_body_chars": gtm.MaxThreadBodyChars, "max_total_chars": maxThreadChars}
	data, err := r.run(ctx, r.thread, actor, connectionID, threadID, params)
	if err != nil {
		return gtm.GmailThread{}, err
	}
	out := gtm.GmailThread{ID: str(data["id"])}
	list, _ := data["messages"].([]any)
	for _, e := range list {
		m, _ := e.(map[string]any)
		if m == nil {
			continue
		}
		out.Messages = append(out.Messages, threadMessage(m))
	}
	return out, nil
}

// MessageThreadID implements gtm.Threads: messageID's thread, from its
// metadata.
func (r *ThreadReader) MessageThreadID(ctx context.Context, actor gtm.Actor, connectionID, messageID string) (string, error) {
	data, err := r.run(ctx, r.get, actor, connectionID, messageID, map[string]any{"id": messageID, "format": "metadata"})
	if err != nil {
		return "", err
	}
	return str(data["thread_id"]), nil
}

// MessageRFC822ID implements gtm.Threads: messageID's Message-ID header,
// from its metadata.
func (r *ThreadReader) MessageRFC822ID(ctx context.Context, actor gtm.Actor, connectionID, messageID string) (string, error) {
	data, err := r.run(ctx, r.get, actor, connectionID, messageID, map[string]any{"id": messageID, "format": "metadata"})
	if err != nil {
		return "", err
	}
	return str(data["message_id"]), nil
}

// run runs action through actor's connection and returns its data. A
// credential that is not usable is ErrNoGmailAccount.
func (r *ThreadReader) run(ctx context.Context, action *catalog.Action, actor gtm.Actor, connectionID, id string, params map[string]any) (map[string]any, error) {
	if actor.UserID == "" {
		return nil, ErrNoGmailAccount
	}
	if strings.TrimSpace(id) == "" {
		return nil, svcerr.InvalidArgument("a Gmail id is required")
	}
	if connectionID != "" {
		params[httpaction.ConnectionParam] = connectionID
	}
	res, err := r.runner.RunAuthenticated(ctx, action.Manifest, action.Spec, params, r.creds(actor.UserID, actor.OrgID), httpaction.CallSite{})
	if err != nil {
		var ce *httpaction.CredentialError
		if errors.As(err, &ce) {
			switch ce.Code {
			case httpaction.CodeFailedPrecondition, httpaction.CodeNeedsReauth, httpaction.CodeNotFound, httpaction.CodeInvalidArgument:
				return nil, svcerr.WithCause(ErrNoGmailAccount, err)
			}
		}
		return nil, svcerr.WithCause(svcerr.Unavailable("could not read the email thread from Gmail; try again"), err)
	}
	if res == nil || res.IsError {
		content := ""
		if res != nil {
			content = clip(res.Content, maxErrorContent)
		}
		return nil, svcerr.WithCause(svcerr.Unavailable("Gmail did not return the email thread; try again"), fmt.Errorf("gmail %s: %s", action.Spec.GetId(), content))
	}
	return res.Data, nil
}

// threadMessage is one of thread.get's flattened messages.
func threadMessage(m map[string]any) gtm.GmailThreadMessage {
	out := gtm.GmailThreadMessage{
		ID: str(m["id"]), ThreadID: str(m["thread_id"]), LabelIDs: strs(m["label_ids"]),
		From: str(m["from"]), To: addrList(str(m["to"])), Cc: addrList(str(m["cc"])),
		Subject: str(m["subject"]), Snippet: str(m["snippet"]), RFC822MessageID: str(m["message_id"]),
		AutoSubmitted: str(m["auto_submitted"]), Precedence: str(m["precedence"]),
	}
	out.BodyTruncated, _ = m["truncated"].(bool)
	if text := str(m["text"]); text != "" {
		out.Body = text
	} else if h := str(m["html"]); h != "" {
		out.Body = htmlText(h)
	}
	if at, err := time.Parse(time.RFC3339, str(m["internal_date"])); err == nil {
		out.ReceivedAt = at
	}
	return out
}

// addrList is a To or Cc header's bare addresses, lower-cased; a header
// net/mail cannot parse is split on commas as it is.
func addrList(h string) []string {
	if strings.TrimSpace(h) == "" {
		return nil
	}
	if list, err := mail.ParseAddressList(h); err == nil {
		out := make([]string, 0, len(list))
		for _, a := range list {
			out = append(out, strings.ToLower(a.Address))
		}
		return out
	}
	var out []string
	for _, part := range strings.Split(h, ",") {
		if part = strings.TrimSpace(part); part != "" {
			out = append(out, part)
		}
	}
	return out
}

// htmlText is an HTML-only message's text: its text nodes as HTML renders
// them (every run of white space, &nbsp; included, is one space, kept
// across inline tags so "do <b>not</b> send" stays three words), a line
// break at each <br> and between block elements, scripts and styles left
// out.
func htmlText(src string) string {
	z := html.NewTokenizer(strings.NewReader(src))
	var b strings.Builder
	// space is a white-space run waiting for the next word on the line.
	space := false
	text := func(s string) {
		for _, r := range s {
			if unicode.IsSpace(r) {
				space = true
				continue
			}
			if space && b.Len() > 0 && !strings.HasSuffix(b.String(), "\n") {
				b.WriteByte(' ')
			}
			space = false
			b.WriteRune(r)
		}
	}
	// lineBreak is a <br>; block starts or ends a block element, once:
	// adjacent blocks are one line break, not a blank line.
	lineBreak := func() {
		b.WriteByte('\n')
		space = false
	}
	block := func() {
		if b.Len() > 0 && !strings.HasSuffix(b.String(), "\n") {
			b.WriteByte('\n')
		}
		space = false
	}
	skip := 0
	for {
		switch z.Next() {
		case html.ErrorToken:
			return strings.TrimSpace(collapseBlankLines(b.String()))
		case html.TextToken:
			if skip == 0 {
				text(string(z.Text()))
			}
		case html.StartTagToken, html.SelfClosingTagToken:
			name, _ := z.TagName()
			switch string(name) {
			case "script", "style", "head":
				skip++
			case "br":
				lineBreak()
			case "p", "div", "li", "tr", "h1", "h2", "h3", "h4", "h5", "h6", "blockquote", "ul", "ol", "table", "hr", "pre":
				block()
			}
		case html.EndTagToken:
			name, _ := z.TagName()
			switch string(name) {
			case "script", "style", "head":
				if skip > 0 {
					skip--
				}
			case "p", "div", "li", "tr", "h1", "h2", "h3", "h4", "h5", "h6", "blockquote", "ul", "ol", "table", "pre":
				block()
			}
		}
	}
}

func collapseBlankLines(s string) string {
	lines := strings.Split(s, "\n")
	out := lines[:0]
	blank := false
	for _, l := range lines {
		l = strings.TrimSpace(l)
		if l == "" {
			if blank {
				continue
			}
			blank = true
		} else {
			blank = false
		}
		out = append(out, l)
	}
	return strings.Join(out, "\n")
}

func str(v any) string {
	s, _ := v.(string)
	return s
}

func strs(v any) []string {
	list, _ := v.([]any)
	out := make([]string, 0, len(list))
	for _, e := range list {
		if s, ok := e.(string); ok {
			out = append(out, s)
		}
	}
	return out
}
