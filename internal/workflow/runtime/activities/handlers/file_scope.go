// Copyright (c) 2026 Reliant Labs

package handlers

import (
	"context"
	"encoding/json"

	"github.com/reliant-labs/reliant/internal/daemonpolicy"
	"github.com/reliant-labs/reliant/internal/llm/tools"
	"github.com/reliant-labs/reliant/internal/llm/tools/names"
	"github.com/reliant-labs/reliant/internal/toolbindings"
)

// fileScope is the limit on the file tools of an agent whose shell is bound to
// `credentials: none`, from the turn's recorded bindings: nil for every other
// agent. It is on every call of the turn, so a tool that touches files needs
// no entry anywhere to be limited.
//
// The run owner's global setting binds the shell too and is recorded by name,
// so its value is read here. One that cannot be read, or that has gone since
// the turn was offered its tools, counts as `none`: the shell refuses its call
// in the same case (boundToolInput), and the next turn is resolved afresh.
func (a *ExecuteToolsActivity) fileScope(ctx context.Context, caps *tools.Capabilities, tec *toolExecutionContext) *daemonpolicy.FileScope {
	if caps == nil {
		return nil
	}
	bound := caps.BoundParams[names.ToolShell]
	credentials, ok := bound["credentials"]
	if !ok {
		return nil
	}
	checkouts := bound["writable_checkouts"]
	if credentials.Global || checkouts.Global {
		byTool, err := toolbindings.LoadGlobal(ctx, a.repo, tec.chat.UserID)
		if err != nil {
			bindingLogger(ctx).Warn("[ExecuteTools] Global tool bindings could not be read",
				"tool", names.ToolShell, "userID", tec.chat.UserID, "error", err)
		}
		global := byTool[names.ToolShell]
		if credentials.Global {
			value, ok := global["credentials"]
			if !ok {
				value = tools.LiteralBinding(daemonpolicy.CredentialsNone)
			}
			credentials.Value = value
		}
		if checkouts.Global {
			checkouts.Value = global["writable_checkouts"]
		}
	}
	if !bindsCredentialsNone(credentials.Value) {
		return nil
	}
	scope := &daemonpolicy.FileScope{ChatID: tec.chat.ID}
	// As the shell decodes it; anything but a list of strings names nothing.
	if raw, err := json.Marshal(checkouts.Value.Literal); err == nil {
		_ = json.Unmarshal(raw, &scope.WritableCheckouts)
	}
	return scope
}

// bindsCredentialsNone reports whether b leaves a shell call nothing but
// `credentials: none`. A value that does not say what it is does too.
func bindsCredentialsNone(b tools.BoundValue) bool {
	values := []any{b.Literal}
	if b.IsConstraint() {
		values = b.OneOf
	}
	for _, v := range values {
		s, ok := v.(string)
		if !ok {
			continue
		}
		if c, err := daemonpolicy.ParseCredentials(s); err == nil && c != daemonpolicy.CredentialsNone {
			return false
		}
	}
	return true
}
