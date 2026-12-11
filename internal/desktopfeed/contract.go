// Copyright (c) 2026 Reliant Labs
//
// Package desktopfeed reads the desktop app's update feeds: the
// electron-builder files (latest-mac.yml, latest.yml, latest-linux*.yml)
// electron-updater reads to answer the app's "Check for Updates…", beside the
// release channel manifest on downloads.reliantlabs.io.
//
// forge:outbound-io
//
// Service.Version is the adapter's one outbound operation, and it owns the
// feed's wire format. Which feed serves which platform is the caller's
// (cliupdate.FeedsFor).
//
//forge:not-a-component: built by the server's latest-release cache (internal/cliupdate LatestCache) — never a node of the composition graph
package desktopfeed

import (
	"context"
	"net/http"
)

// Service reads update feeds.
type Service interface {
	// Version is the version the feed named feed (a file name under the
	// base URL, "latest-mac.yml") offers, without a leading v. A feed that
	// does not answer, or names no version, is an error.
	Version(ctx context.Context, feed string) (string, error)
}

// Deps configures the adapter.
type Deps struct {
	// BaseURL is where the feeds live; a trailing slash is optional.
	BaseURL string
	// HTTPClient carries every request. Nil means a traced client bounded by
	// each read's context.
	HTTPClient *http.Client
}
