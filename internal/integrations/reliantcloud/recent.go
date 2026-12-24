// Copyright (c) 2025 Reliant Labs

package reliantcloud

import (
	"context"
	"errors"
	"fmt"
	"strconv"

	"connectrpc.com/connect"

	pev1 "github.com/reliant-labs/reliant/gen/controlplane/services/platform_events/v1"
	"github.com/reliant-labs/reliant/gen/controlplane/services/platform_events/v1/controlplanev1connect"
	"github.com/reliant-labs/reliant/internal/integrations/httpaction"
	"github.com/reliant-labs/reliant/internal/triggers"
)

// The recent read: the newest platform events of a trigger's types, the
// sample a match preview judges (triggers.RecentEventsReader).
//
//   - Only the types narrow it, server-side as a poll's do. Project,
//     environment and workload are the preview's routing to judge, so it can
//     say "environment is staging, not prod" rather than show nothing.
//   - ListPlatformEvents reads forward from a cursor only. The newest events
//     are read back from the head in widening windows: a cursor is the org's
//     event number (control-plane's platformevents.EncodeCursor), so
//     head - k resumes k numbers back. Each window is read forward to the
//     head; the first holding the limit, or starting at the log's beginning,
//     is the answer.
//   - The cursor is opaque by contract, so that is a shortcut, never a
//     dependency: a head that is not a number, or a window cursor the control
//     plane refuses, falls back to reading the log forward from its oldest
//     event, keeping the newest.
//   - Every read is bounded (maxRecentPages pages): a window too dense to
//     read to the head keeps the narrower one before it, and the fallback
//     that cannot reach the head says so (RecentEventsResult.Note).

const (
	// MaxRecentEvents bounds one recent read.
	MaxRecentEvents = 200
	// recentPageSize is the recent reads' page_size: the rpc's maximum.
	recentPageSize = 500
	// maxRecentPages bounds the pages of one window, or of the fallback.
	maxRecentPages = 20
	// maxRecentWindows bounds how many times a window widens.
	maxRecentWindows = 6
)

// RecentEvents reads the newest platform events of req.Config's types, at most
// req.Limit (MaxRecentEvents), oldest first. A trigger that follows no
// platform type (vulnerability.found alone: its feed is read per project from
// a cursor, with no history to sample) is triggers.ErrRecentEventsUnsupported.
func (p *poller) RecentEvents(ctx context.Context, req triggers.RecentEventsRequest) (*triggers.RecentEventsResult, error) {
	if req.Credential == nil {
		return nil, &httpaction.CredentialError{Code: httpaction.CodeFailedPrecondition, Message: "Reliant Cloud needs a connection"}
	}
	q, follows := platformQueryFor(req.Config)
	if !follows {
		return nil, fmt.Errorf("%w (Reliant Cloud keeps a readable history of its platform events, not of vulnerability.found)", triggers.ErrRecentEventsUnsupported)
	}
	limit := req.Limit
	if limit <= 0 || limit > MaxRecentEvents {
		limit = MaxRecentEvents
	}
	client := controlplanev1connect.NewPlatformEventsServiceClient(p.httpClient(req.Credential), p.baseURL)
	events, complete, note, err := p.platformRecent(ctx, client, platformQuery{types: q.types}, limit)
	if err != nil {
		return nil, err
	}
	return &triggers.RecentEventsResult{Items: PlatformItems(events), Complete: complete, Note: note}, nil
}

// platformRecent is q's newest limit events, oldest first; whether they are
// every event q selects; and a note when the read could not reach the head.
func (p *poller) platformRecent(ctx context.Context, client controlplanev1connect.PlatformEventsServiceClient, q platformQuery, limit int) ([]*pev1.PlatformEvent, bool, string, error) {
	head, err := p.platformHead(ctx, client, q)
	if err != nil {
		return nil, false, "", err
	}
	h, perr := strconv.ParseInt(head, 10, 64)
	if perr != nil || h < 0 {
		return p.platformRecentScan(ctx, client, q, limit)
	}
	if h == 0 {
		return nil, true, "", nil
	}
	var (
		kept []*pev1.PlatformEvent
		span = int64(limit) * 4
	)
	for range maxRecentWindows {
		from := max(h-span, 0)
		cursor := ""
		if from > 0 {
			cursor = strconv.FormatInt(from, 10)
		}
		got, total, reachedHead, err := p.platformTail(ctx, client, q, cursor, limit)
		var ce *connect.Error
		if errors.As(err, &ce) && ce.Code() == connect.CodeInvalidArgument {
			return p.platformRecentScan(ctx, client, q, limit)
		}
		if err != nil {
			return nil, false, "", err
		}
		if !reachedHead {
			// Too dense to read to the head in one window: the narrower
			// window before it holds the newest events.
			return kept, false, "", nil
		}
		kept = got
		if total >= limit {
			return kept, false, "", nil
		}
		if from == 0 {
			return kept, true, "", nil
		}
		span *= 8
	}
	return kept, false, "", nil
}

// platformRecentScan reads q's whole log forward, keeping the newest limit:
// the fallback when the cursor cannot be stepped back.
func (p *poller) platformRecentScan(ctx context.Context, client controlplanev1connect.PlatformEventsServiceClient, q platformQuery, limit int) ([]*pev1.PlatformEvent, bool, string, error) {
	got, total, reachedHead, err := p.platformTail(ctx, client, q, "", limit)
	if err != nil {
		return nil, false, "", err
	}
	if !reachedHead {
		return got, false, fmt.Sprintf("Reliant Cloud's event log holds more than %d events of these types; these are not its newest", maxRecentPages*recentPageSize), nil
	}
	return got, total <= limit, "", nil
}

// platformTail reads q forward from cursor for at most maxRecentPages pages,
// keeping the last limit events: those, how many it read, and whether it read
// to the head (the last page said has_more false).
func (p *poller) platformTail(ctx context.Context, client controlplanev1connect.PlatformEventsServiceClient, q platformQuery, cursor string, limit int) ([]*pev1.PlatformEvent, int, bool, error) {
	var (
		tail  []*pev1.PlatformEvent
		total int
	)
	for range maxRecentPages {
		resp, err := p.listPlatform(ctx, client, q.request(cursor, recentPageSize))
		if err != nil {
			return nil, 0, false, err
		}
		total += len(resp.GetEvents())
		tail = append(tail, resp.GetEvents()...)
		if len(tail) > limit {
			tail = append([]*pev1.PlatformEvent(nil), tail[len(tail)-limit:]...)
		}
		if !resp.GetHasMore() {
			return tail, total, true, nil
		}
		if next := resp.GetNextCursor(); next != "" && next != cursor {
			cursor = next
		} else {
			// A page that says there is more but does not move is the
			// control plane's bug; stop rather than spin.
			return tail, total, false, nil
		}
	}
	return tail, total, false, nil
}
