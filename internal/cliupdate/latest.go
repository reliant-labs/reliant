// Copyright (c) 2026 Reliant Labs
package cliupdate

import (
	"context"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/reliant-labs/forge/pkg/observe"
	"github.com/reliant-labs/forge/pkg/selfupdate"
)

// LatestRelease is the newest reliant release on the latest channel, as the
// server learned it from the channel manifest: the same release `reliant
// update`, the installers and the desktop app move a machine to. It is what a
// machine's build is held against to say "Outdated: v1.9.0, latest v1.52.2".
type LatestRelease struct {
	// Version is the release's version, without a leading v.
	Version string
	// CommitTimeUnix is the release commit's time in unix seconds, 0 when
	// the manifest carries none.
	CommitTimeUnix int64
}

// The cache's timings: the manifest changes a few times a day, so a read
// every ten minutes is current enough to name the latest release, and a
// failed read is retried after a minute rather than on every request.
const (
	latestFreshFor    = 10 * time.Minute
	latestRetryAfter  = time.Minute
	latestFetchBudget = 10 * time.Second
)

// LatestOptions configures a LatestCache; the zero value reads the
// production manifest.
type LatestOptions struct {
	// Source replaces the production manifest (tests).
	Source selfupdate.Source
	// HTTPClient fetches the manifest; nil is a traced client with a short
	// timeout.
	HTTPClient *http.Client
	Logger     *slog.Logger
	// Now replaces the clock (tests).
	Now func() time.Time
}

// LatestCache is the server's view of the latest release. It never makes a
// caller wait on the network beyond the caller's own context: a read returns
// what is cached and, when that is stale, starts one refresh in the
// background. It holds no goroutine between refreshes, so it needs no
// lifecycle: a refresh is bounded by latestFetchBudget and ends on its own.
//
// A server that cannot reach the manifest (offline, self-hosted behind a
// firewall) simply never knows the latest release, and every surface that
// reads it then says nothing rather than something wrong.
type LatestCache struct {
	source selfupdate.Source
	logger *slog.Logger
	now    func() time.Time

	mu          sync.Mutex
	release     LatestRelease
	known       bool
	fetchedAt   time.Time
	attemptedAt time.Time
	failing     bool
	inflight    chan struct{} // closed when the running refresh ends; nil when none runs
}

// NewLatestCache returns a cache that has read nothing yet: the first read
// starts when something first asks, so constructing one (a test building the
// server's graph) reaches no network.
func NewLatestCache(o LatestOptions) *LatestCache {
	source := o.Source
	if source == nil {
		client := o.HTTPClient
		if client == nil {
			client = observe.NewHTTPClient(observe.HTTPClientOptions{Timeout: latestFetchBudget})
		}
		source = NewSource(ManifestURL, client)
	}
	logger := o.Logger
	if logger == nil {
		logger = slog.Default()
	}
	now := o.Now
	if now == nil {
		now = time.Now
	}
	return &LatestCache{source: source, logger: logger, now: now}
}

// Cached is the latest release as last read, without waiting; ok is false
// when it has never been read. A stale value starts a refresh.
func (c *LatestCache) Cached() (LatestRelease, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.refreshIfDueLocked()
	return c.release, c.known
}

// Latest is Cached, except that when nothing has been read yet it waits for
// the running read until ctx ends. A caller bounds the wait with its context.
func (c *LatestCache) Latest(ctx context.Context) (LatestRelease, bool) {
	c.mu.Lock()
	c.refreshIfDueLocked()
	if c.known || c.inflight == nil {
		defer c.mu.Unlock()
		return c.release, c.known
	}
	done := c.inflight
	c.mu.Unlock()
	select {
	case <-done:
	case <-ctx.Done():
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.release, c.known
}

// refreshIfDueLocked starts a refresh when the value is stale (or absent) and
// the last attempt is old enough to try again.
func (c *LatestCache) refreshIfDueLocked() {
	now := c.now()
	if c.known && now.Sub(c.fetchedAt) < latestFreshFor {
		return
	}
	if !c.attemptedAt.IsZero() && now.Sub(c.attemptedAt) < latestRetryAfter {
		return
	}
	c.startRefreshLocked()
}

func (c *LatestCache) startRefreshLocked() {
	if c.inflight != nil {
		return
	}
	done := make(chan struct{})
	c.inflight = done
	c.attemptedAt = c.now()
	go c.refresh(done)
}

// refresh reads the manifest once. Detached from any request: a caller that
// gave up does not cancel the read the next caller wants.
func (c *LatestCache) refresh(done chan struct{}) {
	ctx, cancel := context.WithTimeout(context.Background(), latestFetchBudget)
	defer cancel()
	rel, err := c.source.Latest(ctx, ChannelLatest)

	c.mu.Lock()
	defer func() {
		c.inflight = nil
		c.mu.Unlock()
		close(done)
	}()
	if err == nil && rel.Version == "" {
		err = errNoVersion
	}
	if err != nil {
		// One warning per failing streak: a server that cannot reach the
		// manifest would otherwise say so every minute.
		if !c.failing {
			c.logger.Warn("could not read the latest reliant release; machines are not compared with it until a read succeeds",
				"manifest", ManifestURL, "error", err)
		}
		c.failing = true
		return
	}
	if c.failing {
		c.logger.Info("read the latest reliant release again", "version", rel.Version)
	}
	c.failing = false
	c.release = LatestRelease{Version: strings.TrimPrefix(rel.Version, "v")}
	if !rel.CommitTime.IsZero() {
		c.release.CommitTimeUnix = rel.CommitTime.Unix()
	}
	c.known = true
	c.fetchedAt = c.now()
}

type latestError string

func (e latestError) Error() string { return string(e) }

// errNoVersion is a manifest entry that names no version: nothing a machine
// could be told to update to.
const errNoVersion = latestError("the manifest's latest release names no version")
