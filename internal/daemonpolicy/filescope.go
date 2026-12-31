// Copyright (c) 2026 Reliant Labs

package daemonpolicy

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
)

// FileScopeKey carries a FileScope from the server to a machine: at the top of
// a daemon command's payload, and in a daemon-bound tool request's context map
// (toolexec.ToolRequest.toolContextMap).
const FileScopeKey = "file_scope"

// FileScopeAppliedKey is what a daemon that honoured a FileScope adds to its
// reply. A daemon older than the scope ignores it and adds nothing, which is
// how the server tells the two apart.
const FileScopeAppliedKey = "file_scope_applied"

// CapabilityScopeNoNetwork is what a daemon that honours FileScope.NoNetwork
// lists in its registration. An older one would ignore the field and start the
// command with a network, so the server sends it no such call.
const CapabilityScopeNoNetwork = "file_scope.no_network"

// FileScope limits the file tools of an agent whose shell its workflow bound
// to `credentials: none` to what that shell may do. The server decides that an
// agent has one, from the turn's recorded bindings, and says only where the
// call works. What the call may then read and write is the daemon's to decide
// (credsandbox.FileRulesFor), which alone sees the disk and its symlinks.
//
// No scope means today's behaviour exactly.
type FileScope struct {
	// Dir is where a shell command of the same call would start.
	Dir string `json:"dir,omitempty"`
	// WritableCheckouts is the shell's bound writable_checkouts.
	WritableCheckouts []string `json:"writable_checkouts,omitempty"`
	// NoNetwork is the shell's bound `network: none`: a command a tool starts by
	// itself has no network either (CapabilityScopeNoNetwork).
	NoNetwork bool `json:"no_network,omitempty"`
	// ChatID names the chat's scratch directory.
	ChatID string `json:"chat_id,omitempty"`

	// Machine names the machine the call runs on, for the server's own log.
	Machine string `json:"-"`
}

// ContextValue is s as a context-map value, nil for no scope. Dir is left out:
// the executor that runs the tool sets it, from the call's own directory.
func (s *FileScope) ContextValue() map[string]interface{} {
	if s == nil {
		return nil
	}
	m := map[string]interface{}{"chat_id": s.ChatID}
	if len(s.WritableCheckouts) > 0 {
		m["writable_checkouts"] = append([]string(nil), s.WritableCheckouts...)
	}
	if s.NoNetwork {
		m["no_network"] = true
	}
	return m
}

// FileScopeFrom reads the scope from a request's context map, nil when it
// carries none. One that does not decode is still a scope, with nothing in it:
// the server asked for the limit.
func FileScopeFrom(contextMap map[string]interface{}) *FileScope {
	v, ok := contextMap[FileScopeKey]
	if !ok || v == nil {
		return nil
	}
	s := &FileScope{}
	if raw, err := json.Marshal(v); err != nil || json.Unmarshal(raw, s) != nil {
		return &FileScope{}
	}
	return s
}

// PayloadFileScope reads the scope from a daemon command's payload, nil when
// it carries none. One that does not decode is an error: the command must not
// run without the limit it was sent with.
func PayloadFileScope(payload []byte) (*FileScope, error) {
	// Most payloads carry none, and one can be megabytes of file content. A
	// quote inside a JSON string is escaped, so content never matches this.
	if !bytes.Contains(payload, []byte(`"`+FileScopeKey+`"`)) {
		return nil, nil
	}
	var req struct {
		Scope *FileScope `json:"file_scope"`
	}
	if err := json.Unmarshal(payload, &req); err != nil {
		return nil, fmt.Errorf("invalid payload: %w", err)
	}
	return req.Scope, nil
}

// WithJSONKey is the JSON object obj with key set to value in front of its own
// members.
func WithJSONKey(obj []byte, key string, value any) ([]byte, error) {
	obj = bytes.TrimSpace(obj)
	if len(obj) < 2 || obj[0] != '{' {
		return nil, fmt.Errorf("adding %s: not a JSON object", key)
	}
	member, err := json.Marshal(map[string]any{key: value})
	if err != nil {
		return nil, fmt.Errorf("adding %s: %w", key, err)
	}
	rest := bytes.TrimSpace(obj[1:])
	out := make([]byte, 0, len(member)+len(rest)+1)
	out = append(out, member[:len(member)-1]...)
	if rest[0] != '}' {
		out = append(out, ',')
	}
	return append(out, rest...), nil
}

type fileScopeKey struct{}

// WithFileScope returns ctx carrying s, for a tool that reaches the disk
// without the daemon client.
func WithFileScope(ctx context.Context, s *FileScope) context.Context {
	if s == nil {
		return ctx
	}
	return context.WithValue(ctx, fileScopeKey{}, s)
}

// FileScopeFromContext is the scope WithFileScope put on ctx, else nil.
func FileScopeFromContext(ctx context.Context) *FileScope {
	if ctx == nil {
		return nil
	}
	s, _ := ctx.Value(fileScopeKey{}).(*FileScope)
	return s
}
