// Copyright (c) 2026 Reliant Labs

package memory

// What reliant/memory.apply_consolidation@1's daily_note writes. Workflows
// people saved or forked still send the field, and look yesterday's note up by
// this tag, so both stay as they were. New workflows use routine_facts, with
// tags of their own.
const (
	legacyDailyNoteTag       = "brief:daily"
	legacyDailyNoteKeyPrefix = "brief:"
)
