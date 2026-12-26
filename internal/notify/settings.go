// Copyright (c) 2026 Reliant Labs

package notify

import (
	"errors"
	"time"

	"github.com/reliant-labs/reliant/internal/db/core"
)

// DefaultSettings are userID's settings for a channel they never saved: off, and
// what is suggested once it is on. Their time zone is not known here.
func DefaultSettings(userID string, channel ChannelName) *core.NotificationChannel {
	return &core.NotificationChannel{
		UserID: userID, Channel: string(channel),
		Blocked: core.NotificationNow, NeedsYou: core.NotificationDigest,
		Automations: core.NotificationDigest, Notices: core.NotificationOff,
		QuietEnabled: true, QuietStart: 22 * 60, QuietEnd: 8 * 60, DigestMinute: 9 * 60,
	}
}

// CheckTimeZone refuses a time zone that this server does not know.
func CheckTimeZone(name string) error {
	// Go reads "" as UTC and "Local" as the server's own.
	if name == "" || name == "Local" {
		return errors.New("a time zone is required, for example Europe/Berlin")
	}
	if _, err := time.LoadLocation(name); err != nil {
		return errors.New("not a known time zone")
	}
	return nil
}
