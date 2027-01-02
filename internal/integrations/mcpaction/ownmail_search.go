// Copyright (c) 2025 Reliant Labs

package mcpaction

import (
	"context"
	"encoding/json"
	"errors"
	"maps"

	"github.com/reliant-labs/reliant/internal/integrations/httpaction"
	"github.com/reliant-labs/reliant/internal/integrations/ownmail"
	"github.com/reliant-labs/reliant/internal/mcp/serverclient"
)

const (
	// The page sizes search_threads documents.
	defaultSearchPage = 20
	maxSearchPage     = 50
	// maxSearchCalls bounds the calls one search makes.
	maxSearchCalls = 10
)

// The views whose answer does not hold a message's kind: they leave out its
// subject, or all but the thread's id. Such a search is made with viewMinimal
// and its answer reduced after.
const (
	viewIDsOnly      = "THREAD_VIEW_IDS_ONLY"
	viewMetadataOnly = "THREAD_VIEW_METADATA_ONLY"
	viewMinimal      = "THREAD_VIEW_MINIMAL"
)

// searchMail runs search_threads and answers what Gmail would for a mailbox
// without the threads that hold a withheld mail: the page is filled from the
// next ones, and a next page is named only when it holds something else. A
// thread that also holds other mails is left out too, whichever of them
// matched: Gmail does not say which did. get_thread still reads its other
// mails.
func (x *execution) searchMail(ctx context.Context, args map[string]any) (*httpaction.Result, error) {
	view, _ := args["view"].(string)
	req := maps.Clone(args)
	if req == nil {
		req = map[string]any{}
	}
	if view == viewIDsOnly || view == viewMetadataOnly {
		req["view"] = viewMinimal
	}
	want := searchPage(args["pageSize"])

	var first *serverclient.Result
	var out map[string]any
	var kept []any
	var recent map[string]bool
	token, more := "", false
	for calls := 0; ; calls++ {
		if calls == maxSearchCalls {
			return x.toolError("This search matches too many of Reliant's own sign-in mails, which aren't shown to agents. Narrow it."), nil
		}
		res, err := x.call(ctx, x.creds[len(x.creds)-1], serverclient.CallRequest{Tool: gmailSearch, Arguments: req})
		if err != nil {
			return x.classify(ctx, err)
		}
		if res.IsError {
			return x.success(res), nil
		}
		page := x.answer(res)
		if page == nil {
			return x.dropOwnMail(res, false, false), nil
		}
		if first == nil {
			first, out = res, maps.Clone(page)
		}
		threads, _ := page["threads"].([]any)
		if threads, err = x.withoutOwnThreads(ctx, threads, &recent); err != nil {
			return x.classify(ctx, err)
		}
		if len(kept) == want {
			// This call only asked whether anything follows.
			more = len(threads) > 0
		} else {
			kept = append(kept, threads...)
			token, _ = page["nextPageToken"].(string)
		}
		next, _ := page["nextPageToken"].(string)
		if more || next == "" {
			break
		}
		req["pageToken"] = next
		req["pageSize"] = want - len(kept)
		if len(kept) >= want {
			if query, _ := args["query"].(string); query == "" {
				// Without a query there is no need to look ahead.
				more = true
				break
			}
			req["pageSize"] = maxSearchPage
		}
	}

	delete(out, "threads")
	delete(out, "nextPageToken")
	// Gmail's estimate counts the mails left out, on every page.
	delete(out, "resultCountEstimate")
	if len(kept) > 0 {
		reduceThreads(kept, view)
		out["threads"] = kept
	}
	if more {
		out["nextPageToken"] = token
	}
	out["notice"] = ownmail.Notice
	return x.saying(first, out), nil
}

// withoutOwnThreads is threads without those that hold a withheld mail.
// Gmail may show only some of a thread's messages; one it does not show whole
// is read when it is among the recent threads with a mail of Reliant's, which
// are listed once per search, into recent.
func (x *execution) withoutOwnThreads(ctx context.Context, threads []any, recent *map[string]bool) ([]any, error) {
	kept := make([]any, 0, len(threads))
	for _, e := range threads {
		if _, holds := withoutOwnMail(e); holds {
			continue
		}
		thread, _ := e.(map[string]any)
		id, _ := thread["id"].(string)
		messages, _ := thread["messages"].([]any)
		if count, ok := thread["messageCount"].(float64); !ok || int(count) != len(messages) {
			if *recent == nil {
				var err error
				if *recent, err = x.recentOwnThreads(ctx); err != nil {
					return nil, err
				}
			}
			if (*recent)[id] {
				res, err := x.call(ctx, x.creds[len(x.creds)-1], serverclient.CallRequest{
					Tool: gmailThread, Arguments: map[string]any{"threadId": id, "messageFormat": formatMinimal},
				})
				if err != nil {
					return nil, err
				}
				whole := x.answer(res)
				if _, holds := withoutOwnMail(whole); holds || res.IsError || whole == nil {
					continue
				}
			}
		}
		kept = append(kept, e)
	}
	return kept, nil
}

// recentOwnThreads is the ids of the recent threads with a mail of Reliant's
// that may be a withheld one.
func (x *execution) recentOwnThreads(ctx context.Context) (map[string]bool, error) {
	ids := map[string]bool{}
	args := map[string]any{"query": ownmail.Query + " in:anywhere", "view": viewIDsOnly, "pageSize": maxSearchPage}
	for range ownmail.MaxRecent / maxSearchPage {
		res, err := x.call(ctx, x.creds[len(x.creds)-1], serverclient.CallRequest{Tool: gmailSearch, Arguments: args})
		if err != nil {
			return nil, err
		}
		page := x.answer(res)
		if res.IsError || page == nil {
			return nil, errors.New("the search could not be checked for Reliant's own mails")
		}
		threads, _ := page["threads"].([]any)
		for _, e := range threads {
			thread, _ := e.(map[string]any)
			if id, _ := thread["id"].(string); id != "" {
				ids[id] = true
			}
		}
		next, _ := page["nextPageToken"].(string)
		if next == "" {
			break
		}
		args["pageToken"] = next
	}
	return ids, nil
}

// searchPage is the page size a search asks for.
func searchPage(v any) int {
	n := 0
	switch t := v.(type) {
	case float64:
		n = int(t)
	case int:
		n = t
	case int64:
		n = int(t)
	case json.Number:
		i, _ := t.Int64()
		n = int(i)
	}
	if n <= 0 {
		return defaultSearchPage
	}
	return min(n, maxSearchPage)
}

// reduceThreads takes out of threads what view leaves out.
func reduceThreads(threads []any, view string) {
	for i, e := range threads {
		thread, _ := e.(map[string]any)
		switch view {
		case viewIDsOnly:
			threads[i] = map[string]any{"id": thread["id"]}
		case viewMetadataOnly:
			dropSubjects(thread)
		}
	}
}
