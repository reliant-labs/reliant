// Copyright (c) 2026 Reliant Labs

package handlers

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/reliant-labs/reliant/internal/daemonpolicy"
	"github.com/reliant-labs/reliant/internal/gitpublish"
	"github.com/reliant-labs/reliant/internal/llm/tools"
	"github.com/reliant-labs/reliant/internal/llm/tools/names"
	"github.com/reliant-labs/reliant/internal/toolbindings"
)

// fileScope is the limit on the file tools of an agent whose shell is bound to
// `credentials: none` or `files: own`, from the turn's recorded bindings: nil for every other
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
	credentials, hasCredentials := bound["credentials"]
	files, hasFiles := bound["files"]
	if !hasCredentials && !hasFiles {
		return nil
	}
	network, hasNetwork := bound["network"]
	checkouts, readable := bound["writable_checkouts"], bound["readable"]
	if credentials.Global || files.Global || network.Global || checkouts.Global || readable.Global {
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
		if network.Global {
			value, ok := global["network"]
			if !ok {
				value = tools.LiteralBinding(daemonpolicy.NetworkNone)
			}
			network.Value = value
		}
		if files.Global {
			value, ok := global["files"]
			if !ok {
				value = tools.LiteralBinding(daemonpolicy.FilesOwn)
			}
			files.Value = value
		}
		if checkouts.Global {
			checkouts.Value = global["writable_checkouts"]
		}
		if readable.Global {
			readable.Value = global["readable"]
		}
	}
	// `files: own` limits the file tools even where the shell keeps its
	// credentials, and so refuses every command.
	own := hasFiles && bindsLimit(files.Value, daemonpolicy.ParseFiles)
	if !own && (!hasCredentials || !bindsLimit(credentials.Value, daemonpolicy.ParseCredentials)) {
		return nil
	}
	scope := &daemonpolicy.FileScope{
		ChatID:    tec.chat.ID,
		NoNetwork: hasNetwork && bindsLimit(network.Value, daemonpolicy.ParseNetwork),
	}
	// As the shell decodes it; anything but a list of strings names nothing.
	if raw, err := json.Marshal(checkouts.Value.Literal); err == nil {
		_ = json.Unmarshal(raw, &scope.WritableCheckouts)
	}
	if own {
		scope.OwnFiles, scope.ThreadID = true, tec.thread
		if raw, err := json.Marshal(readable.Value.Literal); err == nil {
			_ = json.Unmarshal(raw, &scope.Readable)
		}
	}
	return scope
}

// bindsLimit reports whether b leaves a shell call nothing but the limit (`none`,
// `own`) for a setting parse reads. A value that does not say what it is does too.
func bindsLimit(b tools.BoundValue, parse func(string) (string, error)) bool {
	values := []any{b.Literal}
	if b.IsConstraint() {
		values = b.OneOf
	}
	for _, v := range values {
		s, ok := v.(string)
		if !ok {
			continue
		}
		if mode, err := parse(s); err == nil && mode == "" {
			return false
		}
	}
	return true
}

// commandNeedsNewerMachine refuses a call of a tool that starts commands by
// itself (credsandbox.WrapForFileScope) for an agent whose shell has no
// network, on a machine that would start them with one; and every call that
// touches the machine for an agent with `files: own`, on one that would show it
// all of the user's files. "" lets it run.
func (a *ExecuteToolsActivity) commandNeedsNewerMachine(ctx context.Context, tec *toolExecutionContext) string {
	if tec.fileScope == nil {
		return ""
	}
	if tec.fileScope.OwnFiles && tec.toolName == tools.ToolRunWithSecrets {
		// Its command runs outside the sandbox that limits the files.
		return "This agent sees only its own files (files: own), so " + tec.toolName + ", whose command would see all of them, is not available to it."
	}
	if tec.fileScope.OwnFiles && strings.HasPrefix(tec.toolName, tools.MCPToolPrefix) {
		// The server is the daemon's own process, or one the user started.
		return "This agent sees only its own files (files: own), so " + tec.toolName + " is not available to it: an MCP server on the machine sees all of them."
	}
	ownFiles := tec.fileScope.OwnFiles && tools.NeedsMachine(tec.toolName) && tec.toolName != tools.ToolWaitForMachine
	noNetwork := tec.fileScope.NoNetwork && tools.StartsCommands(tec.toolName)
	if !ownFiles && !noNetwork {
		return ""
	}
	has := func(string) bool { return false }
	if id := configMachine(ctx, a.machines, tec.actingUserID(), tec.daemonSelector); id != "" {
		if d, err := a.rows.GetDaemon(ctx, id); err == nil && d != nil {
			has = func(capability string) bool { return gitpublish.HasCapability(d.Capabilities, capability) }
		}
	}
	if ownFiles && !has(daemonpolicy.CapabilityScopeOwnFiles) {
		return "This agent sees only its own files (files: own), which this machine's Reliant is too old to apply, so the call was not run. " +
			"No tool that uses the machine works here until Reliant is updated on it."
	}
	if !noNetwork || has(daemonpolicy.CapabilityScopeNoNetwork) {
		return ""
	}
	return "This agent's commands run without a network (network: none), which this machine's Reliant is too old to apply to " +
		tec.toolName + ", so the call was not run. Search with the shell instead, or update Reliant on the machine."
}
