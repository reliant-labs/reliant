// Copyright (c) 2026 Reliant Labs

package testcgroup

import "testing"

func TestParent(t *testing.T) {
	for own, want := range map[string]string{
		"/d/commands/cmd-1-2":                              "/d/commands",
		"/d/commands/batch/cmd-1-2":                        "/d/commands/batch",
		"/d/commands/cmd-1-2/heavy-3-caller":               "/d/commands",
		"/d/commands/cmd-1-2/heavy-3-command":              "/d/commands",
		"/d/commands/cmd-1-2/heavy-3-command/cmd-4-5/deep": "/d/commands",
		"/d/cmd-tool/self":                                 "/d/cmd-tool",
		"/user.slice/session-1.scope":                      "/user.slice",
		"/init.scope":                                      "/",
		"/":                                                "/",
	} {
		if got := parent(own); got != want {
			t.Errorf("parent(%q) = %q, want %q", own, got, want)
		}
	}
}
