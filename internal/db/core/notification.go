package core

import "time"

// NotificationDelivery is when a group of Inbox items is sent to a channel.
type NotificationDelivery string

const (
	NotificationOff    NotificationDelivery = "off"
	NotificationNow    NotificationDelivery = "now"
	NotificationDigest NotificationDelivery = "digest"
)

// NotificationChannel is one person's settings for one channel outside the app
// (notification_channels). The minutes are after midnight in TimeZone.
type NotificationChannel struct {
	UserID  string
	Channel string
	Enabled bool

	// ConnectionID is the saved connection to send with, and ConnectionOrgID
	// the org that owns it, "" for the person's own.
	ConnectionID    string
	ConnectionOrgID string
	Address         string

	Blocked     NotificationDelivery
	NeedsYou    NotificationDelivery
	Automations NotificationDelivery
	Notices     NotificationDelivery

	TimeZone          string
	QuietEnabled      bool
	QuietStart        int
	QuietEnd          int
	QuietAllowBlocked bool
	DigestMinute      int
	IncludeTitles     bool

	EnabledAt  *time.Time
	BaselineAt *time.Time
	Problem    string
	ProblemAt  *time.Time
	// UpdatedAt is when the person last changed the settings.
	UpdatedAt time.Time
}

// NotificationItemState is where one Inbox item stands for one channel.
type NotificationItemState string

const (
	NotificationItemWaiting   NotificationItemState = "waiting"
	NotificationItemSending   NotificationItemState = "sending"
	NotificationItemSent      NotificationItemState = "sent"
	NotificationItemUncertain NotificationItemState = "uncertain"
	NotificationItemSkipped   NotificationItemState = "skipped"
)

// NotificationItem is what one channel told a person about one Inbox item
// (notification_items). Mentions counts the messages naming it that were, or
// may have been, sent.
type NotificationItem struct {
	ItemID      string
	State       NotificationItemState
	Mentions    int
	FirstSeenAt time.Time
	StateAt     time.Time
}

// NotificationSighting is an open Inbox item as a pass records it. Skip is an
// item this channel must not send.
type NotificationSighting struct {
	ItemID string
	Skip   bool
}

// NotificationMessage is one message handed to a channel
// (notification_messages). DigestDay ("2026-12-24") is set for a daily summary.
type NotificationMessage struct {
	ID        string
	UserID    string
	Channel   string
	OrgID     string
	Reason    string
	DigestDay string
	CreatedAt time.Time
}

// NotificationHistory is what a channel last sent a person about one org.
type NotificationHistory struct {
	LastMessageAt time.Time
	LastDigestDay string
	// RefusedAt is when the org's policy last did not allow the channel.
	RefusedAt time.Time
}

// NotificationOutcome is how a message ended.
type NotificationOutcome string

const (
	NotificationSent      NotificationOutcome = "sent"
	NotificationUncertain NotificationOutcome = "uncertain"
	NotificationNotSent   NotificationOutcome = "not_sent"
)
