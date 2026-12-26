// Copyright (c) 2025 Reliant Labs
package tools

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/netguard"
	"github.com/reliant-labs/reliant/internal/observability"
	"github.com/reliant-labs/reliant/internal/rctx"
)

const (
	braveHost = "api.search.brave.com"
	ddgHost   = "html.duckduckgo.com"

	braveResults = `{"type":"search","web":{"results":[
		{"title":"Go &amp; contexts","url":"https://go.dev/blog/context","description":"Deadlines &#x27;n cancellation"},
		{"title":"","url":"https://untitled.example"}]}}`
	braveRateLimitedBody  = `{"type":"ErrorResponse","error":{"code":"RATE_LIMITED","status":429}}`
	braveQuotaLimitedBody = `{"type":"ErrorResponse","error":{"code":"QUOTA_LIMITED","status":429}}`
)

type cannedAnswer struct {
	status   int
	body     string
	location string
}

// twoProviders answers DuckDuckGo with one result and Brave with its canned
// answers in order, the last one repeating. It records the requests.
type twoProviders struct {
	brave    []cannedAnswer
	requests []*http.Request
}

func (p *twoProviders) RoundTrip(r *http.Request) (*http.Response, error) {
	p.requests = append(p.requests, r)
	answer := cannedAnswer{status: http.StatusOK, body: ddgResultQuotingChallenge}
	if r.URL.Host == braveHost {
		answer = p.brave[0]
		if len(p.brave) > 1 {
			p.brave = p.brave[1:]
		}
	}
	resp := &http.Response{StatusCode: answer.status, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(answer.body)), Request: r}
	if answer.location != "" {
		resp.Header.Set("Location", answer.location)
	}
	return resp, nil
}

func (p *twoProviders) hosts() []string {
	var hosts []string
	for _, r := range p.requests {
		hosts = append(hosts, r.URL.Host)
	}
	return hosts
}

// newKeyedWebSearch is the tool as the constructor builds it, over transport.
func newKeyedWebSearch(t *testing.T, transport http.RoundTripper, key string) *webSearchTool {
	t.Helper()
	prev := webToolTransport
	webToolTransport = func(netguard.Policy) http.RoundTripper { return transport }
	t.Cleanup(func() { webToolTransport = prev })
	wrapper, ok := NewWebSearchToolWithBrave(netguard.Policy{}, key).(*ToolWrapper[WebSearchParams, ToolResponse])
	require.True(t, ok)
	tool, ok := wrapper.tool.(*webSearchTool)
	require.True(t, ok)
	return tool
}

// Not parallel, nor are its subtests: they replace package variables and read
// deltas of a process-wide counter.
func TestWebSearch_BraveThenDuckDuckGo(t *testing.T) {
	prev := braveRetryDelay
	braveRetryDelay = time.Millisecond
	t.Cleanup(func() { braveRetryDelay = prev })

	tests := []struct {
		name    string
		key     string
		brave   []cannedAnswer
		hosts   []string
		outcome string // Brave's, "" when it is not asked
		content string
	}{
		{name: "no key", hosts: []string{ddgHost}, content: "Source: DuckDuckGo"},
		{name: "brave answers", key: "k", brave: []cannedAnswer{{status: 200, body: braveResults}}, hosts: []string{braveHost}, outcome: webSearchOutcomeOK, content: "Source: Brave\nResults: 1\n"},
		{name: "an empty answer is an answer", key: "k", brave: []cannedAnswer{{status: 200, body: `{"type":"search"}`}}, hosts: []string{braveHost}, outcome: webSearchOutcomeEmpty, content: "No results found"},
		{name: "rate limited once", key: "k", brave: []cannedAnswer{{status: 429, body: braveRateLimitedBody}, {status: 200, body: braveResults}}, hosts: []string{braveHost, braveHost}, outcome: webSearchOutcomeOK, content: "Source: Brave"},
		{name: "rate limited twice", key: "k", brave: []cannedAnswer{{status: 429, body: braveRateLimitedBody}}, hosts: []string{braveHost, braveHost, ddgHost}, outcome: webSearchOutcomeBlocked, content: "Source: DuckDuckGo"},
		{name: "quota spent is not retried", key: "k", brave: []cannedAnswer{{status: 429, body: braveQuotaLimitedBody}}, hosts: []string{braveHost, ddgHost}, outcome: webSearchOutcomeBlocked, content: "Source: DuckDuckGo"},
		{name: "refused key", key: "k", brave: []cannedAnswer{{status: 422, body: `{"error":{"code":"SUBSCRIPTION_TOKEN_INVALID"}}`}}, hosts: []string{braveHost, ddgHost}, outcome: webSearchOutcomeError, content: "Source: DuckDuckGo"},
		{name: "not JSON", key: "k", brave: []cannedAnswer{{status: 200, body: `<html>`}}, hosts: []string{braveHost, ddgHost}, outcome: webSearchOutcomeError, content: "Source: DuckDuckGo"},
		{name: "a redirect is not followed", key: "k", brave: []cannedAnswer{{status: 302, location: "https://duckduckgo.com/"}}, hosts: []string{braveHost, ddgHost}, outcome: webSearchOutcomeError, content: "Source: DuckDuckGo"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			providers := &twoProviders{brave: tt.brave}
			tool := newKeyedWebSearch(t, providers, tt.key)
			var before float64
			if tt.outcome != "" {
				before = testutil.ToFloat64(observability.WebSearchRequestsTotal.WithLabelValues(webSearchProviderBrave, tt.outcome))
			}

			resp, err := tool.Execute(&rctx.ToolContext{Context: context.Background()}, WebSearchParams{Query: "go context", Count: 7})
			require.NoError(t, err)

			assert.False(t, resp.IsError)
			assert.Contains(t, resp.Content, tt.content)
			assert.Equal(t, tt.hosts, providers.hosts())
			if tt.outcome != "" {
				after := testutil.ToFloat64(observability.WebSearchRequestsTotal.WithLabelValues(webSearchProviderBrave, tt.outcome))
				assert.Equal(t, before+1, after, "counted once as %s", tt.outcome)
			}
			for _, r := range providers.requests {
				if r.URL.Host != braveHost {
					assert.Empty(t, r.Header.Get("X-Subscription-Token"), "the key goes to Brave only")
					continue
				}
				assert.Equal(t, tt.key, r.Header.Get("X-Subscription-Token"))
				assert.Equal(t, "go context", r.URL.Query().Get("q"))
				assert.Equal(t, "7", r.URL.Query().Get("count"))
			}
		})
	}
}

func TestWebSearch_BraveTextIsUnescaped(t *testing.T) {
	tool := newKeyedWebSearch(t, &twoProviders{brave: []cannedAnswer{{status: 200, body: braveResults}}}, "k")
	resp, err := tool.Execute(&rctx.ToolContext{Context: context.Background()}, WebSearchParams{Query: "a OR b"})
	require.NoError(t, err)
	assert.Contains(t, resp.Content, "Go & contexts")
	assert.Contains(t, resp.Content, "Deadlines 'n cancellation")
	assert.NotContains(t, resp.Content, "QUERY WARNINGS", "the warnings are about DuckDuckGo's syntax")
}

// hangingBrave never answers for Brave until the request's context ends.
type hangingBrave struct{ twoProviders }

func (p *hangingBrave) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.Host == braveHost {
		<-r.Context().Done()
		return nil, r.Context().Err()
	}
	return p.twoProviders.RoundTrip(r)
}

func TestWebSearch_SlowBraveLeavesTimeForTheFallback(t *testing.T) {
	prev := braveSearchTimeout
	braveSearchTimeout = 10 * time.Millisecond
	t.Cleanup(func() { braveSearchTimeout = prev })

	tool := newKeyedWebSearch(t, &hangingBrave{}, "k")
	resp, err := tool.Execute(&rctx.ToolContext{Context: context.Background()}, WebSearchParams{Query: "go"})
	require.NoError(t, err)
	assert.Contains(t, resp.Content, "Source: DuckDuckGo")
}

func TestWebSearch_CancelledSearchDoesNotFallBack(t *testing.T) {
	providers := &hangingBrave{}
	tool := newKeyedWebSearch(t, providers, "k")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := tool.Execute(&rctx.ToolContext{Context: ctx}, WebSearchParams{Query: "go"})
	require.ErrorIs(t, err, context.Canceled)
	assert.Empty(t, providers.requests)
}
