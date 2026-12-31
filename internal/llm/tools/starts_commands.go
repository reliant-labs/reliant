// Copyright (c) 2026 Reliant Labs

package tools

// StartsCommands reports whether the tool name starts commands by itself, on
// the machine it runs on and outside the shell: a search, a language server.
// Each goes through credsandbox.WrapForFileScope, so it is held to what the
// agent's shell is bound to.
func StartsCommands(name string) bool { return name == ToolCodeContext }
