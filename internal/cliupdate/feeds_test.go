// Copyright (c) 2026 Reliant Labs
package cliupdate

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/forge/pkg/selfupdate"
)

func TestFeedsFor(t *testing.T) {
	for platform, want := range map[string][]string{
		"darwin":        {FeedMac},
		"darwin/arm64":  {FeedMac},
		"windows":       {FeedWindows},
		"windows/arm64": {FeedWindows},
		"linux/amd64":   {FeedLinux},
		"linux/arm64":   {FeedLinuxArm64},
		"linux":         {FeedLinux, FeedLinuxArm64},
		"":              allFeeds,
		"freebsd":       allFeeds,
	} {
		assert.Equal(t, want, FeedsFor(platform), platform)
	}
}

// fixedFeeds answers each feed with its version, or an error for a feed it
// does not hold.
type fixedFeeds struct {
	mu       sync.Mutex
	versions map[string]string
}

func (f *fixedFeeds) set(feed, v string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.versions[feed] = v
}

func (f *fixedFeeds) Version(_ context.Context, feed string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	v, ok := f.versions[feed]
	if !ok {
		return "", errors.New(feed + ": HTTP 404")
	}
	return v, nil
}

func newFeedLatest(manifest string, commit time.Time, feeds *fixedFeeds, clock *fakeClock) *LatestCache {
	return NewLatestCache(LatestOptions{
		Source: &latestSource{answers: []func() (selfupdate.Release, error){release(manifest, commit)}},
		Feeds:  feeds,
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
		Now:    clock.Now,
	})
}

// v1.53.11's macOS build failed: the manifest named 1.53.11 while
// latest-mac.yml stayed at 1.53.10, so a Mac on 1.53.10 was called outdated
// and told to use Check for Updates, which said it was up to date.
func TestLatestForHoldsBackToThePlatformsDesktopFeed(t *testing.T) {
	commit := time.Unix(1764874931, 0)
	feeds := &fixedFeeds{versions: map[string]string{
		FeedMac:        "1.53.10",
		FeedWindows:    "1.53.11",
		FeedLinux:      "1.53.11",
		FeedLinuxArm64: "1.53.11",
	}}
	clock := &fakeClock{t: time.Unix(1764880000, 0)}
	c := newFeedLatest("1.53.11", commit, feeds, clock)
	ctx := context.Background()

	got, ok := c.LatestFor(ctx, "darwin")
	require.True(t, ok)
	assert.Equal(t, LatestRelease{Version: "1.53.10"}, got,
		"a Mac's latest is what its desktop feed offers, ordered by version")

	got, ok = c.LatestFor(ctx, "linux/arm64")
	require.True(t, ok)
	assert.Equal(t, LatestRelease{Version: "1.53.11", CommitTimeUnix: commit.Unix()}, got,
		"a platform whose feed carries the release keeps the manifest's release")

	got, ok = c.LatestFor(ctx, "")
	require.True(t, ok)
	assert.Equal(t, "1.53.10", got.Version, "an unknown platform is held to the oldest feed")

	latest, ok := c.Cached()
	require.True(t, ok)
	assert.Equal(t, "1.53.11", latest.Version, "the manifest's latest release itself is unchanged")
}

func TestLatestForNeverClaimsWithoutThePlatformsFeed(t *testing.T) {
	feeds := &fixedFeeds{versions: map[string]string{FeedMac: "1.53.11"}}
	clock := &fakeClock{t: time.Unix(1764880000, 0)}
	c := newFeedLatest("1.53.11", time.Time{}, feeds, clock)
	ctx := context.Background()

	_, ok := c.LatestFor(ctx, "windows")
	assert.False(t, ok, "a feed never read is no latest release for its platform")
	got, ok := c.LatestFor(ctx, "darwin")
	require.True(t, ok)
	assert.Equal(t, "1.53.11", got.Version)

	// The Windows feed publishes later; a later refresh learns it, and a
	// feed that stops answering keeps the version it last offered.
	feeds.set(FeedWindows, "1.53.11")
	feeds.mu.Lock()
	delete(feeds.versions, FeedMac)
	feeds.mu.Unlock()
	clock.Advance(latestFreshFor + time.Second)
	_, _ = c.Cached()
	waitIdle(t, c)
	_, ok = c.LatestFor(ctx, "windows")
	assert.True(t, ok)
	got, ok = c.LatestFor(ctx, "darwin")
	require.True(t, ok)
	assert.Equal(t, "1.53.11", got.Version)

	bad := &fixedFeeds{versions: map[string]string{FeedMac: "not-a-version"}}
	_, ok = newFeedLatest("1.53.11", time.Time{}, bad, clock).LatestFor(ctx, "darwin")
	assert.False(t, ok, "a feed that names no version is not compared")
}

func TestLatestForWithoutFeedsIsTheManifest(t *testing.T) {
	clock := &fakeClock{t: time.Unix(1764880000, 0)}
	c := newTestLatest(&latestSource{answers: []func() (selfupdate.Release, error){release("1.53.11", time.Time{})}}, clock)
	got, ok := c.LatestFor(context.Background(), "darwin")
	require.True(t, ok)
	assert.Equal(t, "1.53.11", got.Version)
}
