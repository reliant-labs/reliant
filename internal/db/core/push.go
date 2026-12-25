// Copyright (c) 2026 Reliant Labs
package core

import "time"

// PushDevice is one browser a person gets push notifications in
// (push_subscriptions). Endpoint, P256dh and Auth are secrets: they are what a
// server needs to send that browser a message, and are never returned.
type PushDevice struct {
	ID     string
	UserID string
	// SessionIDHash is the sign-in session it was registered from
	// (auth_sessions.id_hash); nil for a sign-in the server keeps no session
	// of. The device goes when that session does.
	SessionIDHash []byte
	Endpoint      string
	P256dh        string
	Auth          string
	// VAPIDPublicKey is the server key it subscribed with, the only one its
	// push service accepts messages from.
	VAPIDPublicKey string
	Label          string
	CreatedAt      time.Time
	LastSentAt     *time.Time
}
