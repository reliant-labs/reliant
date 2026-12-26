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
	// ChatID is the calling chat. What it started is always its own.
	ChatID string `json:"chat_id"`
	// ThreadID is the calling agent's thread of ChatID; see OwnOnly.
	ThreadID string `json:"thread_id,omitempty"`
	// Dirs are the directories of the chat's workspace. Chats that work in
	// one workspace share the processes that run in it.
	Dirs []string `json:"dirs,omitempty"`
	// OwnOnly leaves the call the processes its own thread started with
	// `credentials: none`: an agent whose shell is bound to that, which the
	// other processes of its chat and workspace may not be.
	OwnOnly bool `json:"own_only,omitempty"`
}

// ProcessOwner is what a background process is judged by: who started it,
// with what, and where. It is fixed at the start.
type ProcessOwner struct {
	ChatID, ThreadID string
	// Credentials is the mode it was started with: CredentialsNone, or "" for
	// the daemon's own, and for one an older daemon recorded.
	Credentials string
	// Dir is the directory it runs in, "" if not known.
	Dir string
}

// Allows reports whether the process of o is in s. One with no known directory
// is its own chat's alone.
func (s *ProcessScope) Allows(o ProcessOwner) bool {
	if s == nil {
		return true
	}
	mine := s.ChatID != "" && o.ChatID == s.ChatID
	if s.OwnOnly {
		return mine && s.ThreadID != "" && o.ThreadID == s.ThreadID && o.Credentials == CredentialsNone
	}
	if mine {
		return true
	}
	if o.Dir == "" {
		return false
	}
	for _, d := range s.Dirs {
		if DirWithin(d, o.Dir) {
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
