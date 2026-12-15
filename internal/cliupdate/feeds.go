// Copyright (c) 2026 Reliant Labs
package cliupdate

import (
	"context"
	"strings"
)

// The desktop app's update feeds: what electron-updater reads to answer the
// app's "Check for Updates…" (electron/src/main.js setFeedURL, the `latest`
// channel), and what the Homebrew cask's livecheck follows. Each release
// writes them from its platform's desktop build, so a release whose desktop
// build failed, or has not finished publishing, leaves its platform's feed on
// the previous release while the channel manifest already names the new one
// (v1.53.11: the macOS build failed, latest-mac.yml stayed at 1.53.10).
const (
	// FeedBaseURL is where the feeds live, beside the manifest
	// (internal/desktopfeed reads them).
	FeedBaseURL = "https://downloads.reliantlabs.io/"

	FeedMac        = "latest-mac.yml"
	FeedWindows    = "latest.yml"
	FeedLinux      = "latest-linux.yml"
	FeedLinuxArm64 = "latest-linux-arm64.yml"
)

// allFeeds is every feed a release writes.
var allFeeds = []string{FeedMac, FeedWindows, FeedLinux, FeedLinuxArm64}

// FeedsFor names the desktop update feeds that serve a machine on platform,
// as a daemon reports it: its GOOS ("darwin"), or GOOS/GOARCH ("linux/arm64").
// macOS and Windows have one feed for every arch; Linux has one per arch, so
// a Linux machine of unknown arch is served by both. An unknown platform is
// served by any of them.
func FeedsFor(platform string) []string {
	goos, arch, _ := strings.Cut(platform, "/")
	switch goos {
	case "darwin":
		return []string{FeedMac}
	case "windows":
		return []string{FeedWindows}
	case "linux":
		switch arch {
		case "amd64":
			return []string{FeedLinux}
		case "arm64":
			return []string{FeedLinuxArm64}
		}
		return []string{FeedLinux, FeedLinuxArm64}
	}
	return allFeeds
}

// FeedSource reads the version a desktop update feed offers
// (desktopfeed.Service).
type FeedSource interface {
	Version(ctx context.Context, feed string) (string, error)
}
