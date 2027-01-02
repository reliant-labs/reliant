// Copyright (c) 2025 Reliant Labs

package mcpaction

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"slices"
	"time"

	"golang.org/x/sync/errgroup"

	"github.com/reliant-labs/reliant/internal/integrations/httpaction"
	"github.com/reliant-labs/reliant/internal/integrations/ownmail"
	"github.com/reliant-labs/reliant/internal/mcp/serverclient"
)

const (
	// The page sizes search_threads documents.
	defaultSearchPage = 20
	maxSearchPage     = 50
	// maxSearchCalls and maxSearchReads bound the pages and the threads one
	// search asks for, parallelReads the threads it asks for at once.
	maxSearchCalls = 10
	maxSearchReads = 100
	parallelReads  = 8
	// maxReadPause bounds the wait before a read is tried again.
	maxReadPause = 5 * time.Second
)

// readTimeout bounds one read of a thread, and readPause is the wait before it
// is tried again when Gmail names none. Vars so tests can shrink them.
var (
	readTimeout = 15 * time.Second
	readPause   = time.Second
)

// tooBroad is the answer past the limits, whatever the search matched.
const tooBroad = "This search is too broad. Narrow it."

var errTooBroad = errors.New("the search is past its limits")

// The views whose answer does not hold a message's kind: they leave out its
// subject, or all but the thread's id. Such a search is made with viewMinimal
// and its answer reduced after.
const (
	viewIDsOnly      = "THREAD_VIEW_IDS_ONLY"
	viewMetadataOnly = "THREAD_VIEW_METADATA_ONLY"
	viewMinimal      = "THREAD_VIEW_MINIMAL"
)

// mailSearch is one search_threads in flight.
type mailSearch struct {
	x     *execution
	args  map[string]any
	calls int // pages asked for
	reads int // threads read
}

// searchMail runs search_threads and answers what Gmail would for a mailbox
// without the threads that hold a withheld mail: the page is filled from the
// next ones, and a next page is named only when it holds something else. A
// thread that also holds other mails is left out too, whichever of them
// matched: Gmail does not say which did. get_thread still reads its other
// mails.
func (x *execution) searchMail(ctx context.Context, args map[string]any) (*httpaction.Result, error) {
	view, _ := args["view"].(string)
	s := &mailSearch{x: x, args: maps.Clone(args)}
	if s.args == nil {
		s.args = map[string]any{}
	}
	if view == viewIDsOnly || view == viewMetadataOnly {
		s.args["view"] = viewMinimal
	}
	want := searchPage(args["pageSize"])

	var first *serverclient.Result
	var out map[string]any
	var kept []any
	token := ""
	// Gmail's page being looked at: where it starts, and its size.
	at, _ := args["pageToken"].(string)
	size := want
	for {
		res, page, err := s.page(ctx, at, size)
		if err != nil {
			return s.failed(ctx, err)
		}
		if page == nil {
			return x.dropOwnMail(res, false, false), nil
		}
		if first == nil {
			first, out = res, maps.Clone(page)
		}
		threads, _ := page["threads"].([]any)
		missing := want - len(kept)
		// One more than is missing tells whether anything follows.
		visible, err := s.visible(ctx, threads, missing+1)
		if err != nil {
			return s.failed(ctx, err)
		}
		for _, i := range visible[:min(missing, len(visible))] {
			kept = append(kept, threads[i])
		}
		if len(visible) > missing {
			token = at
			if missing > 0 {
				// This page's own token is behind threads that are not
				// returned. Asked for no more than the last one returned,
				// Gmail names the one right behind it.
				res, page, err := s.page(ctx, at, visible[missing-1]+1)
				if err != nil {
					return s.failed(ctx, err)
				}
				if page == nil {
					return x.dropOwnMail(res, false, false), nil
				}
				token, _ = page["nextPageToken"].(string)
			}
			break
		}
		next, _ := page["nextPageToken"].(string)
		if next == "" {
			break
		}
		at, size = next, maxSearchPage
	}

	delete(out, "threads")
	delete(out, "nextPageToken")
	// Gmail's estimate counts the mails left out, on every page.
	delete(out, "resultCountEstimate")
	if len(kept) > 0 {
		reduceThreads(kept, view)
		out["threads"] = kept
	}
	if token != "" {
		out["nextPageToken"] = token
	}
	// On every search, whether or not it left something out.
	out["notice"] = ownmail.SearchNotice
	return x.saying(first, out), nil
}

// failed is the answer to a search that ended with err.
func (s *mailSearch) failed(ctx context.Context, err error) (*httpaction.Result, error) {
	if errors.Is(err, errTooBroad) {
		return s.x.toolError(tooBroad), nil
	}
	return s.x.classify(ctx, err)
}

// page asks Gmail for the size threads at a token, "" for the first ones. Its
// map is nil for an answer with no threads to look at: a tool error or a text.
func (s *mailSearch) page(ctx context.Context, at string, size int) (*serverclient.Result, map[string]any, error) {
	if s.calls == maxSearchCalls {
		return nil, nil, errTooBroad
	}
	s.calls++
	args := maps.Clone(s.args)
	args["pageSize"] = size
	delete(args, "pageToken")
	if at != "" {
		args["pageToken"] = at
	}
	res, err := s.x.call(ctx, s.x.creds[len(s.x.creds)-1], serverclient.CallRequest{Tool: gmailSearch, Arguments: args})
	if err != nil || res.IsError {
		return res, nil, err
	}
	return res, s.x.answer(res), nil
}

// visible is the places in threads of the first need ones that hold no
// withheld mail. Gmail may show only some of a thread's messages: one not shown
// whole is read, parallelReads at once, and is left out when it cannot be.
func (s *mailSearch) visible(ctx context.Context, threads []any, need int) ([]int, error) {
	var found []int
	// The first reads are no more than may be needed: to know whether anything
	// follows, one is usually enough.
	batch := min(need, parallelReads)
	for next := 0; next < len(threads) && len(found) < need; batch = parallelReads {
		from, sure := next, len(found)
		shown := make([]bool, len(threads))
		var readers []*execution
		g, gctx := errgroup.WithContext(ctx)
		for ; next < len(threads) && len(readers) < batch && sure < need; next++ {
			switch shownThread(threads[next]) {
			case threadVisible:
				shown[next] = true
				sure++
			case threadUnclear:
				if s.reads == maxSearchReads {
					_ = g.Wait()
					return nil, errTooBroad
				}
				s.reads++
				// Its own copy: a call may replace its credential.
				reader := *s.x
				reader.creds = slices.Clone(s.x.creds)
				reader.ep.Timeout = readTimeout
				readers = append(readers, &reader)
				thread, _ := threads[next].(map[string]any)
				id, _ := thread["id"].(string)
				place := next
				g.Go(func() (err error) {
					shown[place], err = reader.threadIsVisible(gctx, id)
					return err
				})
			}
		}
		err := g.Wait()
		had := len(s.x.creds)
		for _, reader := range readers {
			s.x.creds = append(s.x.creds, reader.creds[had:]...)
		}
		if err != nil {
			return nil, err
		}
		for i := from; i < next; i++ {
			if shown[i] {
				found = append(found, i)
			}
		}
	}
	return found[:min(need, len(found))], nil
}

// threadIsVisible reads a thread and reports whether it holds no withheld mail;
// false when that cannot be told. A read that fails is tried once more, unless
// Gmail refused it. Only the end of ctx or of the connection is an error.
func (x *execution) threadIsVisible(ctx context.Context, id string) (bool, error) {
	if id == "" {
		return false, nil
	}
	req := serverclient.CallRequest{Tool: gmailThread, Arguments: map[string]any{"threadId": id, "messageFormat": formatMinimal}}
	for again := false; ; again = true {
		res, err := x.call(ctx, x.creds[len(x.creds)-1], req)
		if err == nil && !res.IsError {
			return threadKind(x.answer(res)) == threadVisible, nil
		}
		var ce *httpaction.CredentialError
		if err != nil && (ctx.Err() != nil || errors.As(err, &ce)) {
			return false, err
		}
		pause := readPause
		var se *serverclient.Error
		if errors.As(err, &se) {
			if se.Status >= 400 && se.Status < 500 && se.Status != http.StatusTooManyRequests {
				return false, nil
			}
			pause = min(max(pause, se.RetryAfter), maxReadPause)
		}
		if again {
			return false, nil
		}
		select {
		case <-ctx.Done(): // the next call says so
		case <-time.After(pause):
		}
	}
}

// What a thread's messages say of it.
type threadVerdict int

const (
	threadUnclear threadVerdict = iota
	threadVisible
	threadWithheld
)

// threadKind judges a thread by the messages it holds. It is unclear when it
// holds none, or one without its sender. Fewer messages than messageCount say
// nothing after get_thread, which leaves out drafts, and only drafts.
func threadKind(thread map[string]any) threadVerdict {
	if _, holds := withoutOwnMail(thread); holds {
		return threadWithheld
	}
	messages, _ := thread["messages"].([]any)
	for _, e := range messages {
		message, _ := e.(map[string]any)
		if sender, _ := message["sender"].(string); sender == "" {
			return threadUnclear
		}
	}
	if len(messages) == 0 {
		return threadUnclear
	}
	return threadVisible
}

// shownThread is threadKind for a thread as a search shows it, which is also
// unclear when it is not shown whole.
func shownThread(e any) threadVerdict {
	thread, _ := e.(map[string]any)
	kind := threadKind(thread)
	messages, _ := thread["messages"].([]any)
	if count, ok := thread["messageCount"].(float64); kind == threadVisible && (!ok || count != float64(len(messages))) {
		return threadUnclear
	}
	return kind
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
