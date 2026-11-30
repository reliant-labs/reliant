// Copyright (c) 2026 Reliant Labs

package assetstore

// SetMaxSweepRows lowers the per-pass cap of s, so a test reaches it with
// few rows.
func SetMaxSweepRows(s *Sweeper, n int) { s.maxRows = n }
