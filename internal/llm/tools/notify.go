// Copyright (c) 2026 Reliant Labs
package tools

import (
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/llm/tools/names"
	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/rctx"
)

// notify puts a read-only notice in the Inbox of the run's owner
// (inbox_notices; research/gtm/phase4/design-repo-free-gtm.md §2.6): a weekly
// digest, a run's result. It is how a workflow tells a person something
// without a Slack connection or an email account: as an invoke_tool node with
// no model (`type: invoke_tool, tool: notify`), or as an agent's call. The
// person reads it in the Inbox and dismisses it; it expires on its own.
//
// It sends only to the run's owner, in the run's org: nothing leaves Reliant
// and nobody else is told, so it needs no approval. A run may send at most
// notifyPerRun notices, and a dedupe_key makes a repeat (a retried node, a
// rerun of the same week) return the notice already sent.

const ToolNotify = names.ToolNotify

const (
	// notifyPerRun is how many notices one run may send. A digest workflow
	// sends one; more is a loop.
	notifyPerRun = 20
	// Bounds, as the inbox_notices table holds them.
	maxNoticeTitleRunes = 200
	maxNoticeBodyRunes  = 40000
	maxNoticeLinkBytes  = 2048
	maxNoticeKeyRunes   = 200
	// A notice expires after defaultNoticeDays unless the caller says
	// otherwise, and never later than maxNoticeDays.
	defaultNoticeDays = 30
	maxNoticeDays     = 90
)

// noticeTruncated ends a body cut to maxNoticeBodyRunes.
const noticeTruncated = "\n\n…(cut: the notice was longer than 40,000 characters)"

const notifyDescription = `Put a notice in the Inbox of the person who owns this run: a digest, a summary or a result they should read. It is read-only for them (they read it and dismiss it) and expires on its own (30 days unless expires_in_days says otherwise, 90 at most). Nothing leaves Reliant and nobody else is told.

title is one line (200 characters at most). body is Markdown (40,000 characters at most; a longer one is cut and says so); write it as text for a person, with no raw HTML. link, optional, is an https URL or a path in the app starting with "/". dedupe_key, optional, names the notice: a second call with the same key returns the notice already sent instead of sending another (use one per period, e.g. "founder-digest:2026-12-14"). A run may send at most 20 notices.

In a workflow, call it as a node with no model: type: invoke_tool, tool: notify, params: {title, body}.`

// NotifyParams is notify's input.
type NotifyParams struct {
	Title         string `json:"title" jsonschema:"required,description=One line naming the notice (200 characters at most)."`
	Body          string `json:"body,omitempty" jsonschema:"description=The notice in Markdown (40000 characters at most; a longer one is cut). No raw HTML."`
	Link          string `json:"link,omitempty" jsonschema:"description=An optional link: an https URL or a path in the app starting with /."`
	DedupeKey     string `json:"dedupe_key,omitempty" jsonschema:"description=Names the notice: a second call with the same key returns the notice already sent instead of sending another."`
	ExpiresInDays int    `json:"expires_in_days,omitempty" jsonschema:"minimum=1,maximum=90,description=Days until it leaves the Inbox on its own (default 30)."`
}

// NotifyOutput is notify's structured result: what a workflow's next node
// routes on (nodes.<id>.data.<field>).
type NotifyOutput struct {
	// NoticeID is the notice in the owner's Inbox: this call's, or the one
	// an earlier call with the same dedupe_key sent.
	NoticeID string `json:"notice_id"`
	// Created is false when the dedupe_key named a notice already sent.
	Created bool `json:"created"`
	// Truncated: the body was longer than the limit and was cut.
	Truncated bool `json:"truncated,omitempty"`
}

type notifyTool struct {
	repo    runCallerStore
	notices InboxNoticeWriter
	refetch Refetcher
	now     func() time.Time
}

// NewNotifyTool builds notify. notices nil (the daemon runtime) reports the
// tool unavailable here.
func NewNotifyTool(repo runCallerStore, notices InboxNoticeWriter, refetch Refetcher) Tool {
	return NewToolWrapper[NotifyParams, ToolResponse](&notifyTool{repo: repo, notices: notices, refetch: refetch, now: time.Now})
}

func (f *ToolsFactory) Notify() Tool {
	return NewNotifyTool(f.store(), f.inboxNotices(), f.refetch())
}

func (t *notifyTool) Name() string        { return ToolNotify }
func (t *notifyTool) Description() string { return notifyDescription }

// RequiresPermission is false: the notice goes only to the run's owner, in
// Reliant.
func (t *notifyTool) RequiresPermission(NotifyParams) (bool, error) { return false, nil }

func (t *notifyTool) Execute(tc *rctx.ToolContext, p NotifyParams) (ToolResponse, error) {
	if t.notices == nil {
		return NewTextErrorResponse("notify is not available here: it needs the Reliant server."), nil
	}
	caller, failure := resolveRunCaller(tc, t.repo)
	if failure != nil {
		return *failure, nil
	}
	n, truncated, problem := p.notice(t.now().UTC())
	if problem != "" {
		return NewTextErrorResponse(problem), nil
	}
	chat := caller.chat
	n.ID = uuid.NewString()
	n.UserID, n.SenderUserID, n.OrgID = caller.userID, caller.userID, chat.OrgID
	n.ChatID, n.ProjectID = chat.ID, chat.ProjectID
	n.RunID = chat.ID
	if chat.WorkflowID != nil && *chat.WorkflowID != "" {
		n.RunID = *chat.WorkflowID
	}
	if chat.WorkflowName != nil {
		n.WorkflowName = *chat.WorkflowName
	}

	if sent, err := t.notices.CountRunInboxNotices(tc.Context, n.RunID); err != nil {
		return NewTextErrorResponse("Could not send the notice: " + err.Error()), nil
	} else if sent >= notifyPerRun {
		return NewTextErrorResponse(fmt.Sprintf("Not sent: this run already sent %d notices, the most one run may send.", notifyPerRun)), nil
	}
	id, created, err := t.notices.InsertInboxNotice(tc.Context, n)
	if err != nil {
		return NewTextErrorResponse("Could not send the notice: " + err.Error()), nil
	}
	if created {
		if err := emitUserRefetch(t.refetch, tc.Context, caller.userID, core.RefetchInbox, core.RefetchOpts{ChatID: &chat.ID}); err != nil {
			// The notice is stored; the Inbox shows it on its next read.
			logging.WarnContext(tc.Context, "notify: failed to announce the new inbox notice", "chat_id", chat.ID, "error", err)
		}
	}
	out := NotifyOutput{NoticeID: id, Created: created, Truncated: truncated}
	text := "Sent to your Inbox."
	if !created {
		text = "Already sent: a notice with this dedupe_key is in the Inbox; nothing new was sent."
	} else if truncated {
		text = "Sent to your Inbox; the body was cut to 40,000 characters."
	}
	return WithResponseMetadata(NewTextResponse(text), out), nil
}

// notice validates p and returns the notice it describes (recipient and run
// not yet set), whether the body was cut, or why it was refused: every
// problem at once, so one retry is enough.
func (p NotifyParams) notice(now time.Time) (*core.InboxNotice, bool, string) {
	var problems []string
	title := strings.Join(strings.Fields(p.Title), " ")
	switch {
	case title == "":
		problems = append(problems, "title is empty")
	case utf8.RuneCountInString(title) > maxNoticeTitleRunes:
		problems = append(problems, fmt.Sprintf("title is longer than %d characters", maxNoticeTitleRunes))
	}
	body := strings.TrimSpace(p.Body)
	truncated := false
	if utf8.RuneCountInString(body) > maxNoticeBodyRunes {
		keep := maxNoticeBodyRunes - utf8.RuneCountInString(noticeTruncated)
		body = strings.TrimSpace(string([]rune(body)[:keep])) + noticeTruncated
		truncated = true
	}
	link := strings.TrimSpace(p.Link)
	if link != "" && !validNoticeLink(link) {
		problems = append(problems, `link must be an https URL or a path in the app starting with "/"`)
	}
	key := strings.TrimSpace(p.DedupeKey)
	if utf8.RuneCountInString(key) > maxNoticeKeyRunes {
		problems = append(problems, fmt.Sprintf("dedupe_key is longer than %d characters", maxNoticeKeyRunes))
	}
	days := p.ExpiresInDays
	switch {
	case days == 0:
		days = defaultNoticeDays
	case days < 1 || days > maxNoticeDays:
		problems = append(problems, fmt.Sprintf("expires_in_days must be from 1 to %d", maxNoticeDays))
	}
	if len(problems) > 0 {
		return nil, false, "Notice not sent (" + strings.Join(problems, "; ") + "). Fix these and call notify again."
	}
	return &core.InboxNotice{
		Title: title, BodyMD: body, Link: link, DedupeKey: key,
		CreatedAt: now, ExpiresAt: now.AddDate(0, 0, days),
	}, truncated, ""
}

// validNoticeLink: an https URL, or an app path ("/gtm/…", never "//host").
// The client renders it as a link, so no other scheme reaches it.
func validNoticeLink(link string) bool {
	if len(link) > maxNoticeLinkBytes || strings.ContainsAny(link, " \t\r\n") {
		return false
	}
	if strings.HasPrefix(link, "https://") {
		return len(link) > len("https://")
	}
	return len(link) > 1 && strings.HasPrefix(link, "/") && !strings.HasPrefix(link, "//") && !strings.HasPrefix(link, "/\\")
}
