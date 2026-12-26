// Copyright (c) 2025 Reliant Labs
package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const (
	braveSearchURL = "https://api.search.brave.com/res/v1/web/search"
	// braveMaxBody bounds the answer read into memory; 20 results are far less.
	braveMaxBody = 4 << 20
	// braveRateLimited is the error code of Brave's per-second limit, the one
	// refusal worth retrying. The monthly quota (QUOTA_LIMITED) is a 429 too.
	braveRateLimited = "RATE_LIMITED"
)

// braveSearchTimeout bounds Brave with its retry, so the fallback still has
// time inside the shortest caller's budget (light_tool's 12s).
var braveSearchTimeout = 6 * time.Second

// braveRetryDelay is how long the one retry waits: Brave's limit is per second.
var braveRetryDelay = time.Second

// braveSearch is a client of the Brave Search API.
type braveSearch struct {
	client *http.Client
	apiKey string
}

// newBraveSearch is a client over base's guarded transport, nil without a key.
func newBraveSearch(base *http.Client, apiKey string) *braveSearch {
	if apiKey == "" {
		return nil
	}
	client := *base
	// The key is in a header net/http would carry to another host.
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &braveSearch{client: &client, apiKey: apiKey}
}

// search returns Brave's web results. errSearchBlocked means Brave refused us
// for our rate or quota.
func (b *braveSearch) search(ctx context.Context, query string, count int) ([]searchResult, error) {
	ctx, cancel := context.WithTimeout(ctx, braveSearchTimeout)
	defer cancel()

	results, retry, err := b.request(ctx, query, count)
	if !retry {
		return results, err
	}
	select {
	case <-ctx.Done():
		return nil, err
	case <-time.After(braveRetryDelay):
	}
	results, _, err = b.request(ctx, query, count)
	return results, err
}

// request makes one call. retry reports that Brave's per-second limit refused it.
func (b *braveSearch) request(ctx context.Context, query string, count int) (results []searchResult, retry bool, err error) {
	params := url.Values{
		"q":                {query},
		"count":            {strconv.Itoa(count)},
		"result_filter":    {"web"},
		"text_decorations": {"false"},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, braveSearchURL+"?"+params.Encode(), nil)
	if err != nil {
		return nil, false, fmt.Errorf("failed to create request: %w", err)
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("X-Subscription-Token", b.apiKey)

	resp, err := b.client.Do(req)
	if err != nil {
		return nil, false, fmt.Errorf("failed to execute search: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	var answer struct {
		Web struct {
			Results []struct {
				Title       string `json:"title"`
				URL         string `json:"url"`
				Description string `json:"description"`
			} `json:"results"`
		} `json:"web"`
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	decodeErr := json.NewDecoder(io.LimitReader(resp.Body, braveMaxBody)).Decode(&answer)

	switch {
	case resp.StatusCode == http.StatusTooManyRequests, resp.StatusCode == http.StatusPaymentRequired:
		return nil, answer.Error.Code == braveRateLimited, fmt.Errorf("%w: status %d %s", errSearchBlocked, resp.StatusCode, answer.Error.Code)
	case resp.StatusCode != http.StatusOK:
		return nil, false, fmt.Errorf("search failed with status %d %s", resp.StatusCode, answer.Error.Code)
	case decodeErr != nil:
		return nil, false, fmt.Errorf("failed to parse response: %w", decodeErr)
	}

	for _, r := range answer.Web.Results {
		if r.Title == "" || r.URL == "" {
			continue
		}
		results = append(results, searchResult{
			Title:       strings.TrimSpace(html.UnescapeString(r.Title)),
			URL:         r.URL,
			Description: strings.TrimSpace(html.UnescapeString(r.Description)),
		})
	}
	return results, false, nil
}
