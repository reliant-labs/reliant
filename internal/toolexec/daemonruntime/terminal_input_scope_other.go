// Copyright (c) 2026 Reliant Labs
//go:build !linux

package daemonruntime

// sessionCwds is unknown off Linux: terminal input stays admitted with an
// unknown scope there.
func sessionCwds(int) ([]string, bool) { return nil, false }
