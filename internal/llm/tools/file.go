// Copyright (c) 2025 Reliant Labs
package tools

import (
	"context"
	"path/filepath"
	"sync"
	"time"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/rctx"
)

// FileHistory is the durable record of the files a thread's calls read and
// wrote; store.ToolCallExtStore satisfies it.
type FileHistory interface {
	ListFileTouches(ctx context.Context, chatID, threadID string) ([]core.FileTouch, error)
}

// fileAwarenessKey combines chat ID, thread path and file path for chat+thread-scoped tracking
type fileAwarenessKey struct {
	chatID   string
	thread   string
	filePath string
}

var (
	// Track when AI last became "aware" of file contents (via read or write)
	fileAwarenessTime      = make(map[fileAwarenessKey]time.Time)
	fileAwarenessTimeMutex sync.RWMutex
)

// recordFileAwareness records that the AI is now aware of the file's current contents
// This happens when the AI reads the file (View tool) or writes to it (Edit tool)
func recordFileAwareness(chatID, thread, filePath string) {
	fileAwarenessTimeMutex.Lock()
	defer fileAwarenessTimeMutex.Unlock()

	key := fileAwarenessKey{
		chatID:   chatID,
		thread:   thread,
		filePath: filePath,
	}
	fileAwarenessTime[key] = time.Now()
	logging.Debug("recordFileAwareness", "chatID", chatID, "thread", thread, "filePath", filePath)
}

// getLastAwarenessTime returns the last time the AI was aware of the file's contents
func getLastAwarenessTime(chatID, thread, filePath string) time.Time {
	fileAwarenessTimeMutex.RLock()
	defer fileAwarenessTimeMutex.RUnlock()

	key := fileAwarenessKey{
		chatID:   chatID,
		thread:   thread,
		filePath: filePath,
	}
	result := fileAwarenessTime[key] // Returns zero time if not found
	logging.Debug("getLastAwarenessTime", "chatID", chatID, "thread", thread, "filePath", filePath, "found", !result.IsZero(), "timestamp", result.Format(time.RFC3339))
	return result
}

// lastAwareness is the last time the thread was aware of the contents of
// filePath, a file last modified at modTime; zero when it never was.
//
// The times above are this process's only. A thread's calls are spread over
// the workers, so another one may have answered the view that followed a
// change, or the only read there was. When this process knows of nothing as
// new as the file, history decides; nil, or one that cannot be read, leaves
// what this process knows.
func lastAwareness(tc *rctx.ToolContext, history FileHistory, thread, filePath string, modTime time.Time) time.Time {
	last := getLastAwarenessTime(tc.ChatID, thread, filePath)
	if history == nil || tc.Thread == "" || (!last.IsZero() && !modTime.After(last)) {
		return last
	}
	touches, err := history.ListFileTouches(tc.Context, tc.ChatID, tc.Thread)
	if err != nil {
		logging.WarnContext(tc.Context, "could not read which files the thread's calls read; using this process's own record",
			"chat_id", tc.ChatID, "thread", tc.Thread, "error", err)
		return last
	}
	for _, touch := range touches {
		path := touch.Path
		if !filepath.IsAbs(path) {
			if touch.SeveralProjects {
				continue
			}
			base, err := ResolveRepoPath(tc, touch.Repo)
			if err != nil {
				continue
			}
			path = filepath.Join(base, path)
		}
		if filepath.Clean(path) == filepath.Clean(filePath) && touch.At.After(last) {
			last = touch.At
		}
	}
	return last
}

// ClearFileRecordsForThread clears all file records for a specific chat+thread (for testing)
func ClearFileRecordsForThread(chatID, thread string) {
	fileAwarenessTimeMutex.Lock()
	defer fileAwarenessTimeMutex.Unlock()

	for key := range fileAwarenessTime {
		if key.chatID == chatID && key.thread == thread {
			delete(fileAwarenessTime, key)
		}
	}
}
