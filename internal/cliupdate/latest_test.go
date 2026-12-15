// Copyright (c) 2026 Reliant Labs
package cliupdate

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/forge/pkg/selfupdate"
)

// fakeClock is a settable clock for the cache's freshness rules.
type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

// latestSource answers each read with the next of its answers (the last one
// repeats), and counts the reads.
type latestSource struct {
	mu      sync.Mutex
	answers []func() (selfupdate.Release, error)
	reads   atomic.Int32
}

func (s *latestSource) Latest(_ context.Context, channel string) (selfupdate.Release, error) {
	s.reads.Add(1)
	if channel != ChannelLatest {
		return selfupdate.Release{}, errors.New("unexpected channel " + channel)
	}
	s.mu.Lock()
	answer := s.answers[0]
	if len(s.answers) > 1 {
		s.answers = s.answers[1:]
	}
	s.mu.Unlock()
	return answer()
}

func release(v string, at time.Time) func() (selfupdate.Release, error) {
	return func() (selfupdate.Release, error) { return selfupdate.Release{Version: v, CommitTime: at}, nil }
}

func newTestLatest(src selfupdate.Source, clock *fakeClock) *LatestCache {
	return NewLatestCache(LatestOptions{
		Source: src,
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
		Now:    clock.Now,
	})
}

// waitIdle waits for the cache's running refresh to end.
func waitIdle(t *testing.T, c *LatestCache) {
	t.Helper()
	c.mu.Lock()
	done := c.inflight
	c.mu.Unlock()
	if done == nil {
		return
	}
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the refresh did not end")
	}
}

func TestLatestCacheReadsOnFirstAskNotAtConstruction(t *testing.T) {
	commit := time.Unix(1764720000, 0)
	src := &latestSource{answers: []func() (selfupdate.Release, error){release("v1.52.2", commit)}}
	clock := &fakeClock{t: time.Unix(1764800000, 0)}
	c := newTestLatest(src, clock)
	assert.Zero(t, src.reads.Load(), "constructing the cache reaches no network")

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	got, ok := c.Latest(ctx)
	require.True(t, ok, "Latest waits for the first read")
	assert.Equal(t, LatestRelease{Version: "1.52.2", CommitTimeUnix: commit.Unix()}, got, "the leading v is dropped")
	assert.EqualValues(t, 1, src.reads.Load())

	// Fresh: answered from the cache.
	clock.Advance(latestFreshFor - time.Second)
	got, ok = c.Cached()
	require.True(t, ok)
	assert.Equal(t, "1.52.2", got.Version)
	assert.EqualValues(t, 1, src.reads.Load())
}

func TestLatestCacheServesStaleWhileRefreshing(t *testing.T) {
	src := &latestSource{answers: []func() (selfupdate.Release, error){
		release("1.52.2", time.Time{}),
		release("1.53.0", time.Time{}),
	}}
	clock := &fakeClock{t: time.Unix(1764800000, 0)}
	c := newTestLatest(src, clock)
	_, ok := c.Latest(context.Background())
	require.True(t, ok)

	clock.Advance(latestFreshFor + time.Second)
	got, ok := c.Cached()
	require.True(t, ok)
	assert.Equal(t, "1.52.2", got.Version, "a stale value is served, not waited on")
	waitIdle(t, c)
	got, _ = c.Cached()
	assert.Equal(t, "1.53.0", got.Version, "the background refresh replaced it")
	assert.Zero(t, got.CommitTimeUnix, "no commit time in the manifest is 0")
}

func TestLatestCacheKeepsTheLastAnswerAndBacksOffOnFailure(t *testing.T) {
	src := &latestSource{answers: []func() (selfupdate.Release, error){
		release("1.52.2", time.Time{}),
		func() (selfupdate.Release, error) {
			return selfupdate.Release{}, errors.New("dial tcp: no route to host")
		},
	}}
	clock := &fakeClock{t: time.Unix(1764800000, 0)}
	c := newTestLatest(src, clock)
	_, ok := c.Latest(context.Background())
	require.True(t, ok)

	clock.Advance(latestFreshFor + time.Second)
	_, _ = c.Cached()
	waitIdle(t, c)
	got, ok := c.Cached()
	require.True(t, ok, "a failed refresh keeps the last answer")
	assert.Equal(t, "1.52.2", got.Version)
	reads := src.reads.Load()

	// Within the retry window nothing is read again.
	clock.Advance(latestRetryAfter / 2)
	_, _ = c.Cached()
	waitIdle(t, c)
	assert.Equal(t, reads, src.reads.Load(), "a failing manifest is not read on every request")

	clock.Advance(latestRetryAfter)
	_, _ = c.Cached()
	waitIdle(t, c)
	assert.Equal(t, reads+1, src.reads.Load())
}

func TestLatestCacheUnreachableIsUnknown(t *testing.T) {
	src := &latestSource{answers: []func() (selfupdate.Release, error){
		func() (selfupdate.Release, error) { return selfupdate.Release{}, errors.New("offline") },
	}}
	clock := &fakeClock{t: time.Unix(1764800000, 0)}
	c := newTestLatest(src, clock)
	_, ok := c.Latest(context.Background())
	assert.False(t, ok, "a server that cannot read the manifest knows no latest release")

	empty := &latestSource{answers: []func() (selfupdate.Release, error){release("", time.Time{})}}
	_, ok = newTestLatest(empty, clock).Latest(context.Background())
	assert.False(t, ok, "a manifest entry with no version is no latest release")
}

func TestLatestCacheLatestHonoursTheCallersDeadline(t *testing.T) {
	block := make(chan struct{})
	defer close(block)
	src := &latestSource{answers: []func() (selfupdate.Release, error){
		func() (selfupdate.Release, error) { <-block; return selfupdate.Release{Version: "1.0.0"}, nil },
	}}
	c := newTestLatest(src, &fakeClock{t: time.Unix(1764800000, 0)})
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	_, ok := c.Latest(ctx)
	assert.False(t, ok, "a caller's deadline ends the wait, not the read")
}
