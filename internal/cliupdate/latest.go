// Copyright (c) 2026 Reliant Labs
package cliupdate

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"golang.org/x/mod/semver"

	"github.com/reliant-labs/forge/pkg/observe"
	"github.com/reliant-labs/forge/pkg/selfupdate"

	"github.com/reliant-labs/reliant/internal/desktopfeed"
)

// LatestRelease is the newest reliant release on the latest channel, as the
// server learned it from the channel manifest: the release `reliant update`
// and the installers move a machine to. LatestFor holds it back to what a
// platform's desktop app can update to, and that is what a machine's build is
// held against to say "Outdated: v1.9.0, latest v1.52.2".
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
// production manifest and desktop update feeds.
type LatestOptions struct {
	// Source replaces the production manifest (tests).
	Source selfupdate.Source
	// Feeds replaces the production desktop update feeds (tests). With a
	// Source and no Feeds, no feed is read and LatestFor is the manifest's
	// latest release.
	Feeds FeedSource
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
	source  selfupdate.Source
	feedSrc FeedSource // nil: no feed is read
	logger  *slog.Logger
	now     func() time.Time

	mu          sync.Mutex
	release     LatestRelease
	known       bool
	feeds       map[string]string // feed file -> the version it last offered
	fetchedAt   time.Time
	attemptedAt time.Time
	failing     bool
	feedFailing bool
	inflight    chan struct{} // closed when the running refresh ends; nil when none runs
}

// NewLatestCache returns a cache that has read nothing yet: the first read
// starts when something first asks, so constructing one (a test building the
// server's graph) reaches no network.
func NewLatestCache(o LatestOptions) *LatestCache {
	source, feeds := o.Source, o.Feeds
	if source == nil {
		client := o.HTTPClient
		if client == nil {
			client = observe.NewHTTPClient(observe.HTTPClientOptions{Timeout: latestFetchBudget})
		}
		source = NewSource(ManifestURL, client)
		if feeds == nil {
			feeds = desktopfeed.NewInstrumented(desktopfeed.Deps{BaseURL: FeedBaseURL, HTTPClient: client})
		}
	}
	logger := o.Logger
	if logger == nil {
		logger = slog.Default()
	}
	now := o.Now
	if now == nil {
		now = time.Now
	}
	return &LatestCache{source: source, feedSrc: feeds, logger: logger, now: now, feeds: map[string]string{}}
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

// LatestFor is the newest release a machine on platform (a daemon's GOOS, or
// GOOS/GOARCH) can actually move to: the manifest's latest release, held
// back to the version its platform's desktop update feed offers when that
// is older (FeedsFor). A release is the latest for a platform only once the
// app's own "Check for Updates…" would find it, so nothing tells a person to
// update to a release their update path says does not exist yet. Waits as
// Latest does; ok is false when the manifest, or a feed the platform needs,
// has never been read.
func (c *LatestCache) LatestFor(ctx context.Context, platform string) (LatestRelease, bool) {
	latest, ok := c.Latest(ctx)
	if !ok {
		return LatestRelease{}, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.feedSrc == nil {
		return latest, true
	}
	for _, feed := range FeedsFor(platform) {
		v, known := c.feeds[feed]
		if !known {
			return LatestRelease{}, false
		}
		older, valid := versionOlder(v, latest.Version)
		if !valid {
			return LatestRelease{}, false
		}
		if older {
			// The feed's release carries no commit time: it is ordered by
			// its version.
			latest = LatestRelease{Version: v}
		}
	}
	return latest, true
}

// versionOlder reports whether version a is older than b; valid is false
// when either is not a version.
func versionOlder(a, b string) (older, valid bool) {
	va, vb := "v"+strings.TrimPrefix(a, "v"), "v"+strings.TrimPrefix(b, "v")
	if !semver.IsValid(va) || !semver.IsValid(vb) {
		return false, false
	}
	return semver.Compare(va, vb) < 0, true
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

// refresh reads the manifest and the desktop update feeds once. Detached
// from any request: a caller that gave up does not cancel the read the next
// caller wants.
func (c *LatestCache) refresh(done chan struct{}) {
	ctx, cancel := context.WithTimeout(context.Background(), latestFetchBudget)
	defer cancel()
	feedsRead := make(chan feedVersions, 1)
	go func() { feedsRead <- c.readFeeds(ctx) }()
	rel, err := c.source.Latest(ctx, ChannelLatest)
	feeds := <-feedsRead

	c.mu.Lock()
	defer func() {
		c.inflight = nil
		c.mu.Unlock()
		close(done)
	}()
	c.storeFeedsLocked(feeds)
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

// feedVersions is one read of the desktop update feeds: the version each
// feed that answered offers, and why the others did not.
type feedVersions struct {
	versions map[string]string
	err      error
}

// readFeeds reads every feed at once.
func (c *LatestCache) readFeeds(ctx context.Context) feedVersions {
	out := feedVersions{versions: map[string]string{}}
	if c.feedSrc == nil {
		return out
	}
	var (
		mu   sync.Mutex
		wg   sync.WaitGroup
		errs []error
	)
	for _, feed := range allFeeds {
		wg.Add(1)
		go func() {
			defer wg.Done()
			v, err := c.feedSrc.Version(ctx, feed)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				errs = append(errs, err)
				return
			}
			out.versions[feed] = v
		}()
	}
	wg.Wait()
	out.err = errors.Join(errs...)
	return out
}

// storeFeedsLocked keeps each feed's newest answer; a feed that did not
// answer keeps the version it last offered.
func (c *LatestCache) storeFeedsLocked(read feedVersions) {
	for feed, v := range read.versions {
		c.feeds[feed] = v
	}
	if read.err != nil {
		// One warning per failing streak, as for the manifest.
		if !c.feedFailing {
			c.logger.Warn("could not read a desktop update feed; machines on its platform are compared with the last version it offered, or not at all",
				"feeds", FeedBaseURL, "error", read.err)
		}
		c.feedFailing = true
		return
	}
	c.feedFailing = false
}

type latestError string

func (e latestError) Error() string { return string(e) }

// errNoVersion is a manifest entry that names no version: nothing a machine
// could be told to update to.
const errNoVersion = latestError("the manifest's latest release names no version")
