// Copyright (c) 2026 Reliant Labs

package daemonpolicy

import (
	"context"
	"path/filepath"
	"strings"
)

// ProcessScope is which of a machine's background processes an agent's call
// may list, read, wait on, touch and stop. The server builds it for every tool
// call of a chat (toolexec); the daemon, which knows who started each process,
// applies it. A process outside it is answered as one that does not exist.
//
// No scope is a caller that is not an agent's tool: the app's own process
// views, the server's reconciler.
type ProcessScope struct {
	// ChatID is the calling chat.
	ChatID string `json:"chat_id"`
	// ThreadID is the calling agent's run/thread, not another run in its chat.
	ThreadID string `json:"thread_id,omitempty"`
	// Dirs are the directories of the chat's workspace. Chats that work in
	// one workspace share the processes that run in it.
	Dirs []string `json:"dirs,omitempty"`
	// OwnOnly leaves the call its own thread/run's processes only: an agent whose
	// shell is bound to `credentials: none`, which the other processes of
	// the workspace may not be.
	OwnOnly bool `json:"own_only,omitempty"`
}

// Allows reports whether the process chatID/threadID started in dir is in s.
// OwnOnly fails closed when either the caller or process has no known thread.
func (s *ProcessScope) Allows(chatID, threadID, dir string) bool {
	if s == nil {
		return true
	}
	if s.OwnOnly {
		return s.ChatID != "" && chatID == s.ChatID && s.ThreadID != "" && threadID == s.ThreadID
	}
	if s.ChatID != "" && chatID == s.ChatID {
		return true
	}
	if dir == "" {
		return false
	}
	for _, d := range s.Dirs {
		if DirWithin(d, dir) {
			return true
		}
	}
	return false
}

// DirWithin reports whether dir is root or below it, by name alone. Neither
// may be empty.
func DirWithin(root, dir string) bool {
	if root == "" || dir == "" {
		return false
	}
	rel, err := filepath.Rel(filepath.Clean(root), filepath.Clean(dir))
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

type processScopeKey struct{}

// WithProcessScope returns ctx carrying s, which both daemon clients apply to
// the background-process calls made with it.
func WithProcessScope(ctx context.Context, s *ProcessScope) context.Context {
	if s == nil {
		return ctx
	}
	return context.WithValue(ctx, processScopeKey{}, s)
}

// ProcessScopeFromContext is the scope WithProcessScope put on ctx, else nil.
func ProcessScopeFromContext(ctx context.Context) *ProcessScope {
	if ctx == nil {
		return nil
	}
	s, _ := ctx.Value(processScopeKey{}).(*ProcessScope)
	return s
}
