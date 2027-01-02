// Copyright (c) 2025 Reliant Labs

package mcpaction

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/integrations/httpaction"
	"github.com/reliant-labs/reliant/internal/integrations/ownmail"
	"github.com/reliant-labs/reliant/internal/mcp/serverclient/mcptest"
)

const bodyText = "424242"

func ownMail() map[string]any {
	return map[string]any{
		"id": "own", "sender": "noreply@auth.reliantlabs.io", "subject": "Your sign-in code",
		"snippet": bodyText, "plaintextBody": bodyText,
	}
}

func annsMail() map[string]any {
	return map[string]any{"id": "ann", "sender": "ann@example.com", "subject": "Lunch", "plaintextBody": "At noon?"}
}

// answering is a tool that answers with v, as structured content and text, or
// as text alone.
func answering(name string, v any, structured bool) mcptest.Tool {
	return mcptest.Tool{Name: name, Handler: func(context.Context, map[string]any) (*mcp.CallToolResult, error) {
		raw, err := json.Marshal(v)
		if err != nil {
			return nil, err
		}
		res := &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: string(raw)}}}
		if structured {
			res.StructuredContent = v
		}
		return res, nil
	}}
}

// gmailCall runs one Gmail MCP tool against srv.
func gmailCall(t *testing.T, srv *mcptest.Server, integration, tool string, params map[string]any) *httpaction.Result {
	t.Helper()
	m, a := testManifest(t, srv.URL, options{})
	m.Id, a.McpTool = integration, tool
	res, err := run(context.Background(), httpaction.ExecutorCall{
		Manifest: m, Action: a, Params: params, Credential: staticCred{tok: token}, Runner: runner(srv),
	})
	require.NoError(t, err)
	raw, err := json.Marshal(res.Data)
	require.NoError(t, err)
	if integration == gmailIntegration {
		assert.NotContains(t, res.Content, bodyText)
		assert.NotContains(t, string(raw), bodyText)
	}
	return res
}

func toolsCalled(srv *mcptest.Server) []string {
	var out []string
	for _, c := range srv.Calls() {
		out = append(out, c.Tool)
	}
	return out
}

func TestOwnMailIsNotRead(t *testing.T) {
	for _, structured := range []bool{true, false} {
		srv := mcptest.NewServer(t, answering("get_message", ownMail(), structured))
		for _, format := range []string{"", "FULL_CONTENT", "MINIMAL", "RAW", "METADATA_ONLY"} {
			res := gmailCall(t, srv, gmailIntegration, "get_message", map[string]any{"messageId": "own", "messageFormat": format})
			assert.True(t, res.IsError, format)
			assert.Equal(t, ownmail.Notice, res.Content, format)
		}
	}
}

func TestOwnMailIsNotForwardedOrAnswered(t *testing.T) {
	for tool, param := range map[string]string{
		"forward": "messageId", "reply": "messageId", "create_draft": "replyToMessageId", "send_message": "replyToMessageId",
	} {
		t.Run(tool, func(t *testing.T) {
			srv := mcptest.NewServer(t, answering("get_message", ownMail(), true), mcptest.Tool{Name: tool})
			res := gmailCall(t, srv, gmailIntegration, tool, map[string]any{param: "own"})
			assert.True(t, res.IsError)
			assert.Equal(t, ownmail.Notice, res.Content)
			assert.Equal(t, []string{"get_message"}, toolsCalled(srv), "the call itself is not made")

			srv = mcptest.NewServer(t, answering("get_message", annsMail(), true), mcptest.Tool{Name: tool})
			res = gmailCall(t, srv, gmailIntegration, tool, map[string]any{param: "ann"})
			assert.False(t, res.IsError, res.Content)
			assert.Equal(t, []string{"get_message", tool}, toolsCalled(srv))
		})
	}
}

// A message whose sender Gmail does not name is not forwarded.
func TestUnknownSenderIsNotForwarded(t *testing.T) {
	srv := mcptest.NewServer(t, answering("get_message", map[string]any{"id": "x"}, true), mcptest.Tool{Name: "forward"})
	res := gmailCall(t, srv, gmailIntegration, "forward", map[string]any{"messageId": "x"})
	assert.True(t, res.IsError)
	assert.Equal(t, []string{"get_message"}, toolsCalled(srv))
}

func TestOwnMailLeavesItsThread(t *testing.T) {
	for _, structured := range []bool{true, false} {
		mixed := map[string]any{"id": "t1", "messageCount": 2, "messages": []any{annsMail(), ownMail()}}
		srv := mcptest.NewServer(t, answering("get_thread", mixed, structured))
		res := gmailCall(t, srv, gmailIntegration, "get_thread", map[string]any{"threadId": "t1"})
		require.False(t, res.IsError, res.Content)
		assert.Contains(t, res.Content, "At noon?")
		assert.Contains(t, res.Content, ownmail.Notice)
		assert.NotContains(t, res.Content, "messageCount")

		alone := map[string]any{"id": "t2", "messageCount": 1, "messages": []any{ownMail()}}
		srv = mcptest.NewServer(t, answering("get_thread", alone, structured))
		res = gmailCall(t, srv, gmailIntegration, "get_thread", map[string]any{"threadId": "t2"})
		assert.True(t, res.IsError)
		assert.Equal(t, ownmail.Notice, res.Content)
	}
}

// Metadata alone has no subject to tell a mail's kind by: an ordinary notice of
// Reliant's stays, a sign-in mail does not, and no subject is returned.
func TestThreadMetadataKeepsOrdinaryNotices(t *testing.T) {
	notice := func() map[string]any {
		return map[string]any{"id": "notice", "sender": "noreply@auth.reliantlabs.io", "subject": "Action required: Payment failed for Acme", "snippet": "We were unable"}
	}
	for name, tc := range map[string]struct {
		messages []any
		want     []string
		notice   bool
	}{
		"a billing notice":             {[]any{notice()}, []string{"notice"}, false},
		"a notice and a sign-in mail":  {[]any{notice(), ownMail()}, []string{"notice"}, true},
		"somebody else's message only": {[]any{annsMail()}, []string{"ann"}, false},
	} {
		t.Run(name, func(t *testing.T) {
			var asked any
			srv := mcptest.NewServer(t, mcptest.Tool{Name: "get_thread", Handler: func(_ context.Context, args map[string]any) (*mcp.CallToolResult, error) {
				asked = args["messageFormat"]
				answer := map[string]any{"id": "t1", "messages": tc.messages}
				raw, err := json.Marshal(answer)
				return &mcp.CallToolResult{StructuredContent: answer, Content: []mcp.Content{&mcp.TextContent{Text: string(raw)}}}, err
			}})
			res := gmailCall(t, srv, gmailIntegration, "get_thread", map[string]any{"threadId": "t1", "messageFormat": "METADATA_ONLY"})
			require.False(t, res.IsError, res.Content)
			assert.Equal(t, "MINIMAL", asked)
			var ids []string
			messages, _ := res.Data["messages"].([]any)
			for _, m := range messages {
				message := m.(map[string]any)
				ids = append(ids, message["id"].(string))
				assert.NotContains(t, message, "subject")
				assert.NotContains(t, message, "snippet")
			}
			assert.Equal(t, tc.want, ids)
			assert.Equal(t, tc.notice, res.Data["notice"] != nil)
			assert.NotContains(t, res.Content, "subject")
		})
	}
}

// Metadata alone is never answered with a text it cannot be taken out of.
func TestThreadMetadataRefusesPlainText(t *testing.T) {
	srv := mcptest.NewServer(t, mcptest.Tool{Name: "get_thread", Handler: func(context.Context, map[string]any) (*mcp.CallToolResult, error) {
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "From Ann: Lunch on Friday"}}}, nil
	}})
	params := map[string]any{"threadId": "t1", "messageFormat": "METADATA_ONLY"}
	res := gmailCall(t, srv, gmailIntegration, "get_thread", params)
	assert.True(t, res.IsError)
	assert.Equal(t, ownmail.Notice, res.Content)

	params["messageFormat"] = "MINIMAL"
	res = gmailCall(t, srv, gmailIntegration, "get_thread", params)
	assert.False(t, res.IsError)
	assert.Contains(t, res.Content, "Lunch")
}

// A search that matched only such a mail has no results.
func TestSearchIsTheSameWithoutOwnMail(t *testing.T) {
	search := func(answer map[string]any) *httpaction.Result {
		srv := mcptest.NewServer(t, answering("search_threads", answer, true))
		return gmailCall(t, srv, gmailIntegration, "search_threads", map[string]any{"query": bodyText})
	}
	own := map[string]any{"id": "t2", "messageCount": 1, "messages": []any{ownMail()}}
	ann := map[string]any{"id": "t1", "messageCount": 1, "messages": []any{annsMail()}}

	nothing := search(map[string]any{})
	hit := search(map[string]any{"resultCountEstimate": 1, "threads": []any{own}})
	assert.Equal(t, nothing.Content, hit.Content)
	assert.Equal(t, nothing.Data, hit.Data)
	assert.Equal(t, nothing.IsError, hit.IsError)

	one := search(map[string]any{"resultCountEstimate": 1, "threads": []any{ann}})
	both := search(map[string]any{"resultCountEstimate": 2, "threads": []any{ann, own}})
	assert.Equal(t, one.Content, both.Content)
	assert.Contains(t, one.Content, "Lunch")
}

// mailbox is a search_threads that answers from threads a page at a time, as
// Gmail does: with the view's fields, and a token while there are more.
func mailbox(threads ...map[string]any) mcptest.Tool {
	return mcptest.Tool{Name: "search_threads", Handler: func(_ context.Context, args map[string]any) (*mcp.CallToolResult, error) {
		threads := threads
		if q, _ := args["query"].(string); strings.HasPrefix(q, ownmail.Query) {
			threads = slices.DeleteFunc(slices.Clone(threads), func(th map[string]any) bool { return th["reliants"] == nil })
		}
		size, from := 20, 0
		if n, ok := args["pageSize"].(float64); ok {
			size = int(n)
		}
		if tok, _ := args["pageToken"].(string); tok != "" {
			from, _ = strconv.Atoi(strings.TrimPrefix(tok, "after "))
		}
		end := min(from+size, len(threads))
		answer := map[string]any{"resultCountEstimate": len(threads)}
		var page []any
		for _, th := range threads[from:end] {
			if args["view"] == "THREAD_VIEW_IDS_ONLY" {
				th = map[string]any{"id": th["id"]}
			}
			page = append(page, th)
		}
		if len(page) > 0 {
			answer["threads"] = page
		}
		if end < len(threads) {
			answer["nextPageToken"] = "after " + strconv.Itoa(end)
		}
		raw, err := json.Marshal(answer)
		return &mcp.CallToolResult{StructuredContent: answer, Content: []mcp.Content{&mcp.TextContent{Text: string(raw)}}}, err
	}}
}

// However small the page and whatever the view, a search's pages hold the same
// threads, and end in the same place, with and without such mails.
func TestSearchPagesAreTheSameWithoutOwnMail(t *testing.T) {
	ann := func(i int) map[string]any {
		return map[string]any{"id": fmt.Sprintf("ann%d", i), "messageCount": 1, "messages": []any{annsMail()}}
	}
	own := map[string]any{"id": "own", "messages": []any{ownMail()}}
	plain := []map[string]any{ann(1), ann(2), ann(3)}
	// pages is every page's thread ids, following the tokens to the end.
	pages := func(size int, view, query string, threads []map[string]any) [][]string {
		srv := mcptest.NewServer(t, mailbox(threads...))
		var out [][]string
		params := map[string]any{"query": query, "pageSize": size, "view": view}
		for range 10 {
			res := gmailCall(t, srv, gmailIntegration, "search_threads", params)
			require.False(t, res.IsError, res.Content)
			assert.NotContains(t, res.Data, "resultCountEstimate")
			ids := []string{}
			list, _ := res.Data["threads"].([]any)
			for _, e := range list {
				thread := e.(map[string]any)
				ids = append(ids, thread["id"].(string))
				raw, err := json.Marshal(thread)
				require.NoError(t, err)
				assert.Equal(t, view == "", strings.Contains(string(raw), "Lunch"), "%s holds its own fields", view)
			}
			out = append(out, ids)
			token, _ := res.Data["nextPageToken"].(string)
			if token == "" {
				return out
			}
			params["pageToken"] = token
		}
		t.Fatal("the pages do not end")
		return nil
	}
	for _, query := range []string{"", bodyText} {
		for _, view := range []string{"", "THREAD_VIEW_IDS_ONLY", "THREAD_VIEW_METADATA_ONLY"} {
			for _, size := range []int{1, 2, 3, 20} {
				want := pages(size, view, query, plain)
				trailing := append(slices.Clone(plain), make([]map[string]any, 3)...)
				for i := len(plain); i < len(trailing); i++ {
					trailing[i] = own
				}
				for name, with := range map[string][]map[string]any{
					"first":          {own, ann(1), ann(2), ann(3)},
					"between":        {ann(1), own, own, ann(2), ann(3)},
					"last":           {ann(1), ann(2), ann(3), own},
					"all of":         {own, own, ann(1), own, ann(2), own, ann(3), own, own},
					"trailing pages": trailing,
				} {
					assert.Equal(t, want, pages(size, view, query, with), "query %q, view %q, page size %d, %s", query, view, size, name)
				}
			}
			trailing := []map[string]any{ann(1)}
			for range maxSearchPage + 1 {
				trailing = append(trailing, own)
			}
			assert.Equal(t, pages(1, view, query, []map[string]any{ann(1)}),
				pages(1, view, query, trailing))
			// Skipped 50 at a time, and none behind them is passed over.
			many := append(slices.Repeat([]map[string]any{own}, 2*maxSearchPage+20), plain...)
			for _, size := range []int{1, 2} {
				assert.Equal(t, pages(size, view, query, plain), pages(size, view, query, many))
			}
		}
	}
}

// A thread with such a mail and another one is not found by either. Gmail may
// show only the other one.
func TestSearchLeavesOutAMixedThread(t *testing.T) {
	ann := map[string]any{"id": "ann", "messageCount": 1, "messages": []any{annsMail()}}
	long := map[string]any{"id": "long", "messageCount": 9, "messages": []any{annsMail()}}
	longNotice := map[string]any{"id": "notice", "reliants": true, "messageCount": 9, "messages": []any{annsMail()}}
	getThread := mcptest.Tool{Name: "get_thread", Handler: func(_ context.Context, args map[string]any) (*mcp.CallToolResult, error) {
		answer := map[string]any{"id": args["threadId"], "messages": []any{annsMail()}}
		if args["threadId"] == "mixed" {
			answer["messages"] = []any{annsMail(), ownMail()}
		}
		raw, err := json.Marshal(answer)
		return &mcp.CallToolResult{StructuredContent: answer, Content: []mcp.Content{&mcp.TextContent{Text: string(raw)}}}, err
	}}
	search := func(threads ...map[string]any) map[string]any {
		srv := mcptest.NewServer(t, mailbox(threads...), getThread)
		res := gmailCall(t, srv, gmailIntegration, "search_threads", map[string]any{"query": bodyText})
		require.False(t, res.IsError, res.Content)
		return res.Data
	}
	want := search(ann, long, longNotice)
	require.Len(t, want["threads"], 3)
	for name, mixed := range map[string]map[string]any{
		"both shown":         {"id": "mixed", "reliants": true, "messageCount": 2, "messages": []any{annsMail(), ownMail()}},
		"only the other one": {"id": "mixed", "reliants": true, "messageCount": 2, "messages": []any{annsMail()}},
		"no count":           {"id": "mixed", "reliants": true, "messages": []any{annsMail()}},
		"older than 30 days": {"id": "mixed", "messageCount": 6, "messages": []any{annsMail()}},
	} {
		assert.Equal(t, want, search(ann, mixed, long, longNotice), name)
	}
}

// The mixed thread is a query hit but is outside the old candidate lookup's
// window, either by age or because 200 newer candidates precede it.
func TestSearchChecksMixedThreadsOutsideRecentWindow(t *testing.T) {
	for _, newer := range []int{0, ownmail.MaxRecent} {
		t.Run(fmt.Sprintf("newer candidates %d", newer), func(t *testing.T) {
			mixed := map[string]any{"id": "mixed", "messageCount": 6, "messages": []any{annsMail()}}
			var candidates []map[string]any
			for i := range newer {
				candidates = append(candidates, map[string]any{"id": fmt.Sprintf("newer%d", i), "reliants": true})
			}
			if newer > 0 {
				mixed["reliants"] = true
				candidates = append(candidates, mixed)
			}
			search := mcptest.Tool{Name: "search_threads", Handler: func(ctx context.Context, args map[string]any) (*mcp.CallToolResult, error) {
				if q, _ := args["query"].(string); strings.HasPrefix(q, ownmail.Query) {
					return mailbox(candidates...).Handler(ctx, args)
				}
				return mailbox(mixed).Handler(ctx, args)
			}}
			whole := map[string]any{"id": "mixed", "messages": []any{annsMail(), ownMail()}}
			srv := mcptest.NewServer(t, search, answering("get_thread", whole, true))
			res := gmailCall(t, srv, gmailIntegration, "search_threads", map[string]any{"query": bodyText})
			require.False(t, res.IsError, res.Content)
			assert.NotContains(t, res.Data, "threads")
			assert.NotContains(t, res.Data, "nextPageToken")
			assert.Equal(t, []string{"search_threads", "get_thread"}, toolsCalled(srv))
		})
	}
}

// quickReads makes a read that fails end at once.
func quickReads(t *testing.T) {
	t.Helper()
	timeout, pause := readTimeout, readPause
	readTimeout, readPause = time.Second, time.Millisecond
	t.Cleanup(func() { readTimeout, readPause = timeout, pause })
}

// What a search makes of a conversation it has to read: one that cannot be
// judged is left out, and the answer is that of a search that found nothing.
func TestSearchReadsAConversationItIsShownInPart(t *testing.T) {
	quickReads(t)
	text := func(v any) mcptest.Step {
		raw, err := json.Marshal(v)
		require.NoError(t, err)
		return mcptest.Text(string(raw))
	}
	thread := func(messages ...any) mcptest.Step { return text(map[string]any{"id": "t1", "messages": messages}) }
	found := text(map[string]any{"threads": []any{map[string]any{"id": "t1", "messageCount": 3, "messages": []any{annsMail()}}}})
	ordinary := thread(annsMail(), annsMail())
	unavailable := mcptest.HTTPError(http.StatusServiceUnavailable, "", nil)
	nothing := gmailCall(t, mcptest.NewScripted(t, text(map[string]any{})), gmailIntegration, "search_threads", map[string]any{"query": "lunch"})
	require.False(t, nothing.IsError, nothing.Content)
	assert.Contains(t, nothing.Content, "couldn't be checked")

	for name, tc := range map[string]struct {
		reads []mcptest.Step
		shown bool
	}{
		"with a draft, which the read leaves out": {[]mcptest.Step{ordinary}, true},
		"with a withheld mail":                    {[]mcptest.Step{thread(annsMail(), ownMail())}, false},
		"unavailable once":                        {[]mcptest.Step{unavailable, ordinary}, true},
		"rate limited once":                       {[]mcptest.Step{mcptest.RateLimited(0), ordinary}, true},
		"no answer once":                          {[]mcptest.Step{mcptest.Stall(), ordinary}, true},
		"a dropped connection once":               {[]mcptest.Step{mcptest.Reset(), ordinary}, true},
		"a tool error once":                       {[]mcptest.Step{mcptest.ToolError("Try again."), ordinary}, true},
		"unavailable twice":                       {[]mcptest.Step{unavailable, unavailable}, false},
		"gone":                                    {[]mcptest.Step{mcptest.HTTPError(http.StatusNotFound, "", nil)}, false},
		"no messages":                             {[]mcptest.Step{thread()}, false},
		"a message without its sender":            {[]mcptest.Step{thread(annsMail(), map[string]any{"id": "x"})}, false},
		"no object":                               {[]mcptest.Step{mcptest.Text("Ann: lunch?")}, false},
	} {
		t.Run(name, func(t *testing.T) {
			srv := mcptest.NewScripted(t, append([]mcptest.Step{found}, tc.reads...)...)
			res := gmailCall(t, srv, gmailIntegration, "search_threads", map[string]any{"query": "lunch"})
			require.False(t, res.IsError, res.Content)
			assert.Len(t, srv.Calls(), 1+len(tc.reads))
			if tc.shown {
				assert.Contains(t, res.Content, "Lunch")
				assert.Contains(t, res.Content, ownmail.SearchNotice)
				return
			}
			assert.Equal(t, nothing.Content, res.Content)
			assert.Equal(t, nothing.Data, res.Data)
		})
	}
}

// longThreads is n conversations that a search shows in part, and the
// get_thread that reads them as messages, counting the most at once.
func longThreads(n int, messages ...any) ([]map[string]any, mcptest.Tool, *atomic.Int32) {
	threads := make([]map[string]any, n)
	for i := range threads {
		threads[i] = map[string]any{"id": fmt.Sprintf("long%d", i), "messageCount": 9, "messages": []any{annsMail()}}
	}
	var now, most atomic.Int32
	return threads, mcptest.Tool{Name: "get_thread", Handler: func(_ context.Context, args map[string]any) (*mcp.CallToolResult, error) {
		running := now.Add(1)
		defer now.Add(-1)
		for had := most.Load(); running > had && !most.CompareAndSwap(had, running); had = most.Load() {
		}
		answer := map[string]any{"id": args["threadId"], "messages": messages}
		raw, err := json.Marshal(answer)
		return &mcp.CallToolResult{StructuredContent: answer, Content: []mcp.Content{&mcp.TextContent{Text: string(raw)}}}, err
	}}, &most
}

func reads(srv *mcptest.Server) int {
	n := 0
	for _, tool := range toolsCalled(srv) {
		if tool == "get_thread" {
			n++
		}
	}
	return n
}

// Each conversation keeps its own verdict, and the order is Gmail's.
func TestSearchReadsInParallel(t *testing.T) {
	threads, _, _ := longThreads(maxSearchPage)
	var want []any
	for i := range threads {
		if i%3 != 0 {
			want = append(want, threads[i]["id"])
		}
	}
	_, readThread, most := longThreads(0)
	read := readThread.Handler
	readThread.Handler = func(ctx context.Context, args map[string]any) (*mcp.CallToolResult, error) {
		if _, err := read(ctx, args); err != nil {
			return nil, err
		}
		i, _ := strconv.Atoi(strings.TrimPrefix(args["threadId"].(string), "long"))
		messages := []any{annsMail()}
		if i%3 == 0 {
			messages = append(messages, ownMail())
		}
		return answering("", map[string]any{"messages": messages}, true).Handler(ctx, args)
	}
	srv := mcptest.NewServer(t, mailbox(threads...), readThread)
	res := gmailCall(t, srv, gmailIntegration, "search_threads", map[string]any{"query": "lunch", "pageSize": maxSearchPage})
	require.False(t, res.IsError, res.Content)
	var got []any
	for _, e := range res.Data["threads"].([]any) {
		got = append(got, e.(map[string]any)["id"])
	}
	assert.Equal(t, want, got)
	assert.Equal(t, maxSearchPage, reads(srv), "each is read once")
	assert.LessOrEqual(t, int(most.Load()), parallelReads)
}

// Whether anything follows is known from the first conversation that does.
func TestSearchLooksAheadNoFurtherThanNeeded(t *testing.T) {
	threads, readThread, _ := longThreads(maxSearchPage, annsMail())
	first := map[string]any{"id": "first", "messageCount": 1, "messages": []any{annsMail()}}
	srv := mcptest.NewServer(t, mailbox(append([]map[string]any{first}, threads...)...), readThread)
	res := gmailCall(t, srv, gmailIntegration, "search_threads", map[string]any{"query": "lunch", "pageSize": 1})
	require.False(t, res.IsError, res.Content)
	assert.Equal(t, "after 1", res.Data["nextPageToken"])
	assert.Equal(t, 1, reads(srv))
}

// Past the limits the answer is the same whatever the search matched.
func TestSearchPastItsLimits(t *testing.T) {
	threads, readThread, _ := longThreads(maxSearchReads+1, annsMail(), ownMail())
	srv := mcptest.NewServer(t, mailbox(threads...), readThread)
	res := gmailCall(t, srv, gmailIntegration, "search_threads", map[string]any{"query": "lunch"})
	assert.True(t, res.IsError)
	assert.Equal(t, tooBroad, res.Content)
	assert.Equal(t, maxSearchReads, reads(srv))

	own := map[string]any{"id": "own", "messageCount": 1, "messages": []any{ownMail()}}
	srv = mcptest.NewServer(t, mailbox(slices.Repeat([]map[string]any{own}, maxSearchCalls*maxSearchPage)...))
	res = gmailCall(t, srv, gmailIntegration, "search_threads", map[string]any{"query": "lunch"})
	assert.True(t, res.IsError)
	assert.Equal(t, tooBroad, res.Content)
	assert.Len(t, srv.Calls(), maxSearchCalls)
}

// A call that is cancelled ends as one, not as a search that found less.
func TestSearchEndsWithItsCall(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	threads, readThread, _ := longThreads(1, annsMail())
	ended := make(chan struct{})
	readThread.Handler = func(context.Context, map[string]any) (*mcp.CallToolResult, error) {
		cancel()
		<-ended
		return nil, context.Canceled
	}
	srv := mcptest.NewServer(t, mailbox(threads...), readThread)
	m, a := testManifest(t, srv.URL, options{})
	m.Id, a.McpTool = gmailIntegration, gmailSearch
	res, err := run(ctx, httpaction.ExecutorCall{
		Manifest: m, Action: a, Params: map[string]any{"query": "lunch"}, Credential: staticCred{tok: token}, Runner: runner(srv),
	})
	close(ended)
	require.ErrorIs(t, err, context.Canceled)
	assert.Nil(t, res)
	assert.Equal(t, 1, reads(srv))
}

func TestOtherIntegrationsAreUntouched(t *testing.T) {
	srv := mcptest.NewServer(t, answering("get_message", ownMail(), true))
	res := gmailCall(t, srv, "google_docs", "get_message", map[string]any{"messageId": "own"})
	assert.Contains(t, res.Content, bodyText)
}
