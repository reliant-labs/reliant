// Copyright (c) 2026 Reliant Labs

package toolbindings

import (
	"github.com/reliant-labs/reliant/internal/llm/tools"
	"github.com/reliant-labs/reliant/internal/llm/tools/names"
)

// WithShellLimits adds to recorded (Recorded) what scopes binds of the shell's
// credentials, network, files, readable and writable_checkouts when the turn was
// not offered the shell. Those limit the agent's file tools as well (execute_tools fileScope),
// so they hold whether or not it also has a shell.
func WithShellLimits(recorded map[string]map[string]tools.BoundParam, scopes Scopes) map[string]map[string]tools.BoundParam {
	if _, offered := recorded[names.ToolShell]; offered {
		return recorded
	}
	configured := scopes.For(names.ToolShell)
	params := map[string]tools.BoundParam{}
	for _, name := range []string{"credentials", "network", "files", "readable", "writable_checkouts"} {
		value, ok := configured[name]
		switch {
		case !ok || value.IsEmpty():
		case scopes.fromGlobal(names.ToolShell, name):
			params[name] = tools.BoundParam{Global: true}
		default:
			params[name] = tools.BoundParam{Value: value}
		}
	}
	if len(params) == 0 {
		return recorded
	}
	if recorded == nil {
		recorded = map[string]map[string]tools.BoundParam{}
	}
	recorded[names.ToolShell] = params
	return recorded
}
