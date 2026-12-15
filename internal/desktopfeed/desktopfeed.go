// Copyright (c) 2026 Reliant Labs
package desktopfeed

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/reliant-labs/forge/pkg/observe"
)

// maxFeedBytes bounds a feed read: a feed is a few hundred bytes.
const maxFeedBytes = 1 << 16

// reader is the Service: every read goes through one *http.Client.
type reader struct {
	base   string
	client *http.Client
}

// New returns the feed adapter.
//
// forge:constructor
func New(deps Deps) Service {
	client := deps.HTTPClient
	if client == nil {
		// No client timeout: every read bounds itself with its own context.
		client = observe.NewHTTPClient(observe.HTTPClientOptions{Timeout: -1})
	}
	return &reader{base: strings.TrimSuffix(deps.BaseURL, "/") + "/", client: client}
}

// Version reads one feed's version.
func (r *reader) Version(ctx context.Context, feed string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, r.base+feed, nil)
	if err != nil {
		return "", err
	}
	resp, err := r.client.Do(req)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("%s: HTTP %d", feed, resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxFeedBytes))
	if err != nil {
		return "", fmt.Errorf("%s: %w", feed, err)
	}
	return ParseVersion(feed, body)
}

// ParseVersion is the top-level `version` of an electron-builder feed named
// feed, without a leading v.
func ParseVersion(feed string, body []byte) (string, error) {
	var doc struct {
		Version string `yaml:"version"`
	}
	if err := yaml.Unmarshal(body, &doc); err != nil {
		return "", fmt.Errorf("%s: %w", feed, err)
	}
	v := strings.TrimPrefix(strings.TrimSpace(doc.Version), "v")
	if v == "" {
		return "", fmt.Errorf("%s names no version", feed)
	}
	return v, nil
}
