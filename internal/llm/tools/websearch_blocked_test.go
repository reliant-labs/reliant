// Copyright (c) 2025 Reliant Labs
package tools

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/observability"
	"github.com/reliant-labs/reliant/internal/rctx"
)

// ddgChallengePage is the part of DuckDuckGo's bot challenge that identifies
// it, trimmed from a page html.duckduckgo.com served with status 202.
const ddgChallengePage = `<html><body>
<form id="challenge-form" action="//duckduckgo.com/anomaly.js?sv=html&cc=botnet" method="POST">
<div class="anomaly-modal__title">Unfortunately, bots use DuckDuckGo too.</div>
<div class="anomaly-modal__description">Please complete the following challenge to confirm this search was made by a human.</div>
</form></body></html>`

// ddgResultQuotingChallenge is a genuine result whose text quotes the challenge.
const ddgResultQuotingChallenge = `<html><body><div class="result">
<a class="result__a" href="https://example.com/ddg">Unfortunately, bots use DuckDuckGo too</a>
<div class="result__snippet">Please complete the following challenge: anomaly.js explained</div>
</div></body></html>`

// cannedSearch answers every request with one response and counts them.
type cannedSearch struct {
	status int
	body   string
	calls  int
}

func (c *cannedSearch) RoundTrip(r *http.Request) (*http.Response, error) {
	c.calls++
	return &http.Response{
		StatusCode: c.status,
		Header:     http.Header{"Content-Type": {"text/html"}},
		Body:       io.NopCloser(strings.NewReader(c.body)),
		Request:    r,
	}, nil
}

// Not parallel, nor are its subtests: they read deltas of a process-wide counter.
func TestWebSearch_ProviderOutcomes(t *testing.T) {
	tests := []struct {
		name        string
		status      int
		body        string
		outcome     string
		wantErr     bool // Execute returns a Go error
		wantBlocked bool
		wantContent string
	}{
		{name: "challenge served as 202", status: http.StatusAccepted, body: ddgChallengePage, outcome: webSearchOutcomeBlocked, wantBlocked: true},
		{name: "challenge served as 200", status: http.StatusOK, body: ddgChallengePage, outcome: webSearchOutcomeBlocked, wantBlocked: true},
		{name: "rate limited", status: http.StatusTooManyRequests, outcome: webSearchOutcomeBlocked, wantBlocked: true},
		{name: "forbidden", status: http.StatusForbidden, outcome: webSearchOutcomeBlocked, wantBlocked: true},
		{name: "provider failure is not a block", status: http.StatusBadGateway, body: "bad gateway", outcome: webSearchOutcomeError, wantErr: true},
		{name: "no results is not a block", status: http.StatusOK, body: "<html><body></body></html>", outcome: webSearchOutcomeEmpty, wantContent: "No results found"},
		{name: "a result quoting the challenge is a result", status: http.StatusOK, body: ddgResultQuotingChallenge, outcome: webSearchOutcomeOK, wantContent: "https://example.com/ddg"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			provider := &cannedSearch{status: tt.status, body: tt.body}
			tool := &webSearchTool{client: &http.Client{Transport: provider}}
			counter := observability.WebSearchRequestsTotal.WithLabelValues(webSearchProviderDDG, tt.outcome)
			before := testutil.ToFloat64(counter)

			resp, err := tool.Execute(&rctx.ToolContext{Context: context.Background()}, WebSearchParams{Query: "golang testing"})

			assert.Equal(t, 1, provider.calls)
			assert.Equal(t, before+1, testutil.ToFloat64(counter), "counted once as %s", tt.outcome)
			if tt.wantErr {
				require.Error(t, err)
				assert.NotErrorIs(t, err, errSearchBlocked)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.wantBlocked, resp.IsError)
			if tt.wantBlocked {
				assert.Equal(t, webSearchBlockedMessage, resp.Content)
				return
			}
			assert.Contains(t, resp.Content, tt.wantContent)
		})
	}
}
