// Copyright (c) 2025 Reliant Labs
package tools

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/netguard"
	"github.com/reliant-labs/reliant/internal/rctx"
)

// redirectingSearch redirects the first request to location and answers any
// later one with a result. It records the hosts it was asked for.
type redirectingSearch struct {
	location string
	hosts    []string
}

func (s *redirectingSearch) RoundTrip(r *http.Request) (*http.Response, error) {
	s.hosts = append(s.hosts, r.URL.Host)
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": {"text/html"}},
		Body:       io.NopCloser(strings.NewReader(ddgResultQuotingChallenge)),
		Request:    r,
	}
	if len(s.hosts) == 1 {
		resp.StatusCode = http.StatusFound
		resp.Header.Set("Location", s.location)
	}
	return resp, nil
}

func TestWebSearch_NeverLeavesTheProvider(t *testing.T) {
	t.Parallel()

	const provider = "html.duckduckgo.com"
	tests := []struct {
		name     string
		location string
		followed string // the second host asked, "" when refused
	}{
		{name: "another site", location: "https://en.wikipedia.org/wiki/Special:Search?search=secret"},
		{name: "a lookalike host", location: "https://duckduckgo.com.example.com/?q=secret"},
		{name: "a suffix without the dot", location: "https://notduckduckgo.com/?q=secret"},
		{name: "plain http to the provider", location: "http://duckduckgo.com/html/?q=secret"},
		{name: "the provider's own site", location: "https://duckduckgo.com/html/?q=x", followed: "duckduckgo.com"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			search := &redirectingSearch{location: tt.location}
			tool := &webSearchTool{client: &http.Client{Transport: search, CheckRedirect: webSearchCheckRedirect}}

			resp, err := tool.Execute(&rctx.ToolContext{Context: context.Background()}, WebSearchParams{Query: "!w secret"})
			require.NoError(t, err)

			if tt.followed != "" {
				assert.False(t, resp.IsError)
				assert.Equal(t, []string{provider, tt.followed}, search.hosts)
				return
			}
			assert.True(t, resp.IsError)
			assert.Equal(t, webSearchRedirectMessage, resp.Content)
			assert.Equal(t, []string{provider}, search.hosts, "the other site is never asked")
		})
	}
}

// The tool as built, not only a client a test configured, refuses the redirect.
func TestNewWebSearchTool_ChecksRedirects(t *testing.T) {
	t.Parallel()
	wrapper, ok := NewWebSearchTool(netguard.Policy{}).(*ToolWrapper[WebSearchParams, ToolResponse])
	require.True(t, ok)
	tool, ok := wrapper.tool.(*webSearchTool)
	require.True(t, ok)

	req, err := http.NewRequest(http.MethodGet, "https://en.wikipedia.org/", nil)
	require.NoError(t, err)
	require.NotNil(t, tool.client.CheckRedirect)
	assert.ErrorIs(t, tool.client.CheckRedirect(req, nil), errSearchRedirect)
}
