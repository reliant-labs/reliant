// Copyright (c) 2026 Reliant Labs
//go:build !linux

package daemonruntime

import "testing"

// requireSecretContainment: secret exec runs only in Linux namespaces
// (secret_snapshot_other.go refuses everywhere else).
func requireSecretContainment(t *testing.T) {
	t.Helper()
	t.Skip("secret exec needs Linux PID namespace containment")
}
