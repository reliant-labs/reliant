// Copyright (c) 2025 Reliant Labs

package gmail

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/reliant-labs/reliant/internal/triggers"
)

// The new-email trigger, polled from users.history.list. The cursor is a
// Gmail historyId (a uint64 as a decimal string), which Google documents as
// "returns history records after the specified startHistoryId":
//
//   - Baseline (empty cursor): users.getProfile's historyId — the mailbox's
//     current position — and no items, so enabling a trigger never fires on
//     mail that was already there.
//   - Poll: history.list from the cursor, historyTypes=messageAdded,
//     labelId=INBOX, following nextPageToken. The new cursor is the
//     response's top-level historyId, taken only after every page succeeded.
//   - Each new message (deduped across records, SENT/DRAFT skipped) is read
//     with messages.get?format=metadata for headers and the snippet. Bodies
//     are never fetched here: message.get reads one when a run needs it.
//   - Stale cursor: history.list answers 404 when startHistoryId is older
//     than Gmail keeps ("typically valid for at least a week, but in some
//     rare circumstances ... only a few hours"). Google's prescription is a
//     full sync; a trigger has no use for replaying a week of mail, so the
//     poll re-baselines from getProfile, fires NOTHING for the gap, and
//     reports it (PollResult.Gap), which trigger health shows.
//   - A poll reads and delivers at most MaxItemsPerPoll messages. Past that
//     it stops at the next message, even inside a history record that adds
//     several, and the cursor says where (parseCursor): the next poll carries
//     on from that message, so a burst is delivered over several polls and
//     never dropped.

// ID is the integration id.
const ID = "gmail"

// EventMessageReceived is the one event type the poller emits; it is the
// manifest trigger's (gmail/message.received@1) only event.
const EventMessageReceived = "message.received"

// MaxItemsPerPoll bounds one poll's messages.get calls (5 quota units each).
const MaxItemsPerPoll = 100

// historyPageSize is history.list's maxResults: history records, not
// messages (a record can add several). The cap on messages read is
// MaxItemsPerPoll, enforced per message; a page this size is about one
// poll's worth when records add one message each.
const historyPageSize = MaxItemsPerPoll

// maxHistoryPages bounds one poll's history.list pages.
const maxHistoryPages = 20

// poller is the Service.
type poller struct {
	baseURL string
	runner  HTTPRunner
	now     func() time.Time
}

// New builds the poller over deps.BaseURL and the guarded runner whose client
// every call goes through.
func New(deps Deps) (Service, error) {
	if deps.Runner == nil {
		return nil, fmt.Errorf("gmail: poller needs a runner")
	}
	return &poller{baseURL: deps.BaseURL, runner: deps.Runner, now: time.Now}, nil
}

type profile struct {
	EmailAddress string `json:"emailAddress"`
	HistoryID    string `json:"historyId"`
}

type historyList struct {
	History []struct {
		ID            string `json:"id"`
		MessagesAdded []struct {
			Message struct {
				ID       string   `json:"id"`
				ThreadID string   `json:"threadId"`
				LabelIDs []string `json:"labelIds"`
			} `json:"message"`
		} `json:"messagesAdded"`
	} `json:"history"`
	NextPageToken string `json:"nextPageToken"`
	HistoryID     string `json:"historyId"`
}

// CursorPerConnection implements Service: a history id is one mailbox's.
func (p *poller) CursorPerConnection() bool { return true }

// ResumesFromPresent implements Service: a resumed trigger skips the mail of
// its pause (the owner's decision, 2026-12-23).
func (p *poller) ResumesFromPresent() bool { return true }

// Poll implements Service.
func (p *poller) Poll(ctx context.Context, req triggers.PollRequest) (*triggers.PollResult, error) {
	c, err := newAPI(p.baseURL, p.runner.Client(), req.Credential)
	if err != nil {
		return nil, err
	}
	if req.Cursor == "" {
		pos, err := p.position(ctx, c)
		if err != nil {
			return nil, err
		}
		return &triggers.PollResult{Cursor: pos}, nil
	}
	from, after, ok := parseCursor(req.Cursor)
	if !ok {
		// Not a history id (a corrupted or foreign cursor): start over from
		// now rather than fail every poll forever.
		return p.rebaseline(ctx, c, "the stored cursor "+strconv.Quote(truncate(req.Cursor, 40))+" is not a Gmail history id")
	}

	var (
		pending []pendingMessage
		seen    = map[string]bool{}
		token   string
		// done is the last history record every message of which is
		// delivered (from, until one is), and resume where the next poll
		// starts: done, or a message inside the record after it.
		done   = from
		resume = req.Cursor
		first  = true // the next record is the first after from
		full   bool
	)
	for page := 0; !full; page++ {
		if page >= maxHistoryPages {
			// More history than one poll reads: resume after what was read.
			break
		}
		q := url.Values{
			"startHistoryId": {from},
			"historyTypes":   {"messageAdded"},
			"labelId":        {"INBOX"},
			"maxResults":     {strconv.Itoa(historyPageSize)},
		}
		if token != "" {
			q.Set("pageToken", token)
		}
		var h historyList
		if err := c.do(ctx, http.MethodGet, "/history", q, nil, &h); err != nil {
			var ae *apiError
			if errors.As(err, &ae) && ae.Status == http.StatusNotFound {
				return p.rebaseline(ctx, c, "Gmail no longer had history from "+from+
					" (history ids expire after about a week, sometimes sooner); mail that arrived in the gap did not fire")
			}
			return nil, err
		}
		for _, rec := range h.History {
			i := 0
			if first {
				// Resuming inside this record: its messages up to after
				// were delivered by an earlier poll. Not there (deleted
				// since, with or without its record), nothing is skipped:
				// what is read again dedupes.
				for j := range rec.MessagesAdded {
					if after != "" && rec.MessagesAdded[j].Message.ID == after {
						i = j + 1
						break
					}
				}
				first = false
			}
			last := "" // the last message of this record this poll reads
			for ; i < len(rec.MessagesAdded); i++ {
				m := rec.MessagesAdded[i].Message
				if m.ID == "" || seen[m.ID] || hasLabel(m.LabelIDs, "SENT", "DRAFT") {
					continue
				}
				if len(pending) >= MaxItemsPerPoll {
					// Full: the next poll starts after the last message
					// read of this record, if any.
					resume, full = formatCursor(done, last), true
					break
				}
				seen[m.ID], last = true, m.ID
				pending = append(pending, pendingMessage{id: m.ID, threadID: m.ThreadID, labels: m.LabelIDs})
			}
			if full {
				break
			}
			if rec.ID != "" {
				done, resume = rec.ID, rec.ID
			}
		}
		if full {
			break
		}
		if h.NextPageToken == "" {
			// Every page read: the mailbox's position now. An empty answer
			// (no `history` key) still carries it.
			if h.HistoryID != "" {
				resume = h.HistoryID
			}
			break
		}
		token = h.NextPageToken
	}
	// At most MaxItemsPerPoll messages are read, however the history groups
	// them into records and pages; the rest is the next poll's.
	items := make([]triggers.PollItem, 0, len(pending))
	for _, pm := range pending {
		item, ok, err := p.item(ctx, c, pm)
		if err != nil {
			// Do not advance past messages that were never delivered: the
			// next poll re-reads this window, and what was recorded dedupes.
			return nil, err
		}
		if ok {
			items = append(items, item)
		}
	}
	return &triggers.PollResult{Cursor: resume, Items: items}, nil
}

type pendingMessage struct {
	id, threadID string
	labels       []string
}

// item reads one new message's metadata. A message deleted between the
// history record and this read (404) is skipped: there is nothing to fire on.
func (p *poller) item(ctx context.Context, c *api, pm pendingMessage) (triggers.PollItem, bool, error) {
	q := url.Values{"format": {"metadata"}, "metadataHeaders": pollHeaders}
	var m apiMessage
	if err := c.do(ctx, http.MethodGet, "/messages/"+url.PathEscape(pm.id), q, nil, &m); err != nil {
		var ae *apiError
		if errors.As(err, &ae) && ae.Status == http.StatusNotFound {
			return triggers.PollItem{}, false, nil
		}
		return triggers.PollItem{}, false, err
	}
	if m.ID == "" {
		m.ID = pm.id
	}
	if m.ThreadID == "" {
		m.ThreadID = pm.threadID
	}
	if len(m.LabelIDs) == 0 {
		m.LabelIDs = pm.labels
	}
	if hasLabel(m.LabelIDs, "SENT", "DRAFT") || withheld(&m) {
		return triggers.PollItem{}, false, nil
	}
	f := flatten(&m)
	var headers []apiHeader
	if m.Payload != nil {
		headers = m.Payload.Headers
	}
	occurred := p.now().UTC()
	if t, err := time.Parse(time.RFC3339, str(f["internal_date"])); err == nil {
		occurred = t
	}
	data := map[string]any{
		"message_id": m.ID, "thread_id": m.ThreadID, "label_ids": anyStrings(m.LabelIDs), "snippet": m.Snippet,
		"from": f["from"], "to": f["to"], "cc": f["cc"], "subject": f["subject"], "date": f["date"],
		"rfc822_message_id": f["message_id"], "internal_date": f["internal_date"],
	}
	return triggers.PollItem{
		ID:         m.ID,
		Type:       EventMessageReceived,
		OccurredAt: occurred,
		Attributes: map[string]string{
			"from": str(f["from"]), "to": str(f["to"]), "subject": str(f["subject"]),
			"label_ids": strings.Join(m.LabelIDs, ","), "thread_id": m.ThreadID,
		},
		Data:   data,
		Sender: emailSender(headers),
	}, true, nil
}

// pollHeaders are the metadata headers a new message is read with: the
// flattened ones, plus Gmail's Authentication-Results, which decides whether
// its From is a verified sender (emailSender).
var pollHeaders = append(append([]string(nil), metadataHeaders...), authResultsHeader)

// position is the mailbox's current history id.
func (p *poller) position(ctx context.Context, c *api) (string, error) {
	var prof profile
	if err := c.do(ctx, http.MethodGet, "/profile", nil, nil, &prof); err != nil {
		return "", err
	}
	if _, err := strconv.ParseUint(prof.HistoryID, 10, 64); err != nil {
		return "", fmt.Errorf("gmail: users.getProfile returned no history id")
	}
	return prof.HistoryID, nil
}

// rebaseline restarts from the mailbox's current position, firing nothing,
// and reports the gap.
func (p *poller) rebaseline(ctx context.Context, c *api, why string) (*triggers.PollResult, error) {
	pos, err := p.position(ctx, c)
	if err != nil {
		return nil, err
	}
	return &triggers.PollResult{Cursor: pos, Gap: why}, nil
}

// A cursor is a history id, after which the next poll reads. A poll that
// fills up inside a history record (one record can add many messages) stores
// "<history id>:<message id>": read after that history id, and in the first
// record there after that message, which was delivered. It names the message,
// not a count, because a delivered message can leave the record before the
// next poll. Every release before this one stored a bare history id.
func parseCursor(cursor string) (from, after string, ok bool) {
	from, after, inside := strings.Cut(cursor, ":")
	if _, err := strconv.ParseUint(from, 10, 64); err != nil || (inside && after == "") {
		return "", "", false
	}
	return from, after, true
}

func formatCursor(from, after string) string {
	if after == "" {
		return from
	}
	return from + ":" + after
}

func hasLabel(labels []string, any ...string) bool {
	for _, l := range labels {
		for _, want := range any {
			if l == want {
				return true
			}
		}
	}
	return false
}
