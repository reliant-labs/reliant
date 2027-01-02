// Copyright (c) 2026 Reliant Labs
package callmachine

import "testing"

// The texts are literal: servers and daemons of other releases send and
// compare them.
func TestUserStop(t *testing.T) {
	for reason, want := range map[string]bool{
		"user cancelled tool call":   true,
		"user interrupted the agent": true,
		"user paused the agent":      true,
		"the chat is on hold":        true,

		"":                            false,
		"tool execution abandoned":    false,
		"run step cancelled":          false,
		"context canceled":            false,
		"User paused the agent":       false,
		"something of a newer server": false,
		NotConnectedMessage:           false,
	} {
		if got := UserStop(reason); got != want {
			t.Errorf("UserStop(%q) = %v, want %v", reason, got, want)
		}
	}
}
