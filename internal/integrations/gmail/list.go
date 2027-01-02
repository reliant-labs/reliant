// Copyright (c) 2025 Reliant Labs

package gmail

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"sync"

	"golang.org/x/sync/errgroup"

	"github.com/reliant-labs/reliant/internal/integrations/httpaction"
	"github.com/reliant-labs/reliant/internal/integrations/ownmail"
)

// message.list returns ids alone, so which of them are Reliant's own sign-in
// mails is looked up, and the answer is made the same as for a mailbox
// without them.

const (
	// listPages is how many pages of page_size messages one call returns.
	listPages = 5
	// listSpare is how many messages past those are read, so that leaving
	// some out neither shortens the answer nor changes its truncated.
	listSpare = 200
	// maxListPage is the most messages.list returns in one page.
	maxListPage = 500
	// lookups is how many messages are looked up at once.
	lookups = 8
)

type listedMessage struct {
	ID       string `json:"id"`
	ThreadID string `json:"threadId"`
}

// list is message.list: the ids matching q and the labels, newest first.
func list(ctx context.Context, call httpaction.ExecutorCall) (*httpaction.Result, error) {
	c, err := newAPI(call.Manifest.GetConnection().GetBaseUrl(), call.Runner.Client(), call.Credential)
	if err != nil {
		return nil, err
	}
	spam, _ := call.Params["include_spam_trash"].(bool)
	q := url.Values{"includeSpamTrash": {strconv.FormatBool(spam)}}
	if s, _ := call.Params["q"].(string); s != "" {
		q.Set("q", s)
	}
	if labels := strings2(call.Params["label_ids"]); len(labels) > 0 {
		q["labelIds"] = labels
	}
	want := intParam(call.Params["page_size"], 100) * listPages
	found, more, err := c.messageIDs(ctx, q, want+listSpare)
	if err != nil {
		return asResult(err)
	}
	// After the search, so that a mail it found is there to be looked up.
	own, err := c.ownMailIn(ctx, found)
	if err != nil {
		return asResult(err)
	}
	items := make([]any, 0, min(len(found), want))
	for _, m := range found {
		if own[m.ID] {
			continue
		}
		if len(items) == want {
			more = true
			break
		}
		items = append(items, map[string]any{"id": m.ID, "thread_id": m.ThreadID})
	}
	return &httpaction.Result{StatusCode: 200, Truncated: more, Data: map[string]any{"items": items, "truncated": more}}, nil
}

// messageIDs walks messages.list for at most limit messages, and reports
// whether there are more.
func (c *api) messageIDs(ctx context.Context, q url.Values, limit int) ([]listedMessage, bool, error) {
	var out []listedMessage
	for {
		q.Set("maxResults", strconv.Itoa(min(limit-len(out), maxListPage)))
		var page struct {
			Messages      []listedMessage `json:"messages"`
			NextPageToken string          `json:"nextPageToken"`
		}
		if err := c.do(ctx, "GET", "/messages", q, nil, &page); err != nil {
			return nil, false, err
		}
		out = append(out, page.Messages...)
		if page.NextPageToken == "" || len(out) >= limit {
			return out, page.NextPageToken != "", nil
		}
		q.Set("pageToken", page.NextPageToken)
	}
}

// ownMailIn is the ids in found that are Reliant's own sign-in mails. At most
// ownmail.MaxRecent (200) are looked up, so that a mailbox with hundreds of
// Reliant's notices costs a bounded number of calls. A message deleted since
// the search is left out like one.
func (c *api) ownMailIn(ctx context.Context, found []listedMessage) (map[string]bool, error) {
	if len(found) == 0 {
		return nil, nil
	}
	recent, _, err := c.messageIDs(ctx, url.Values{"q": {ownmail.Query}, "includeSpamTrash": {"true"}}, ownmail.MaxRecent)
	if err != nil {
		return nil, err
	}
	candidate := make(map[string]bool, len(recent))
	for _, m := range recent {
		candidate[m.ID] = true
	}
	var mu sync.Mutex
	own := map[string]bool{}
	g, ctx := errgroup.WithContext(ctx)
	g.SetLimit(lookups)
	for _, f := range found {
		if !candidate[f.ID] {
			continue
		}
		// Its own copy: a call may replace its client's credential.
		client := *c
		g.Go(func() error {
			var m apiMessage
			q := url.Values{"format": {"metadata"}, "metadataHeaders": {"From", "Subject"}}
			err := client.do(ctx, "GET", "/messages/"+url.PathEscape(f.ID), q, nil, &m)
			var ae *apiError
			gone := errors.As(err, &ae) && ae.Status == http.StatusNotFound
			if err != nil && !gone {
				return err
			}
			mu.Lock()
			defer mu.Unlock()
			own[f.ID] = gone || withheld(&m)
			return nil
		})
	}
	return own, g.Wait()
}
