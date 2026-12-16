package store

// A wait's watches are written with the wait (InsertWait) and read through
// ListWaitWatches and NudgeWaitsByWatch in wait_repo_ext.go; they are
// deleted with it (ON DELETE CASCADE).

// WaitWatchExtra carries fields on WaitWatch that are NOT columns. Every
// field MUST carry the `bun:"-"` tag.
type WaitWatchExtra struct{}
