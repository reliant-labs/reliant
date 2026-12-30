// Copyright (c) 2026 Reliant Labs

package lint

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
)

// hiddenSignIns are the agent CLIs whose sign-in the `credentials: none`
// sandbox hides (daemonpolicy.ProtectedCredentials), by binary, with where
// each keeps it.
var hiddenSignIns = map[string]string{
	"gemini":       "~/.gemini",
	"cursor-agent": "~/.cursor/cli-config.json, ~/.cursor/mcp.json and ~/.config/cursor",
	"copilot":      "~/.copilot",
}

// signInCLIInvocation matches a call of one of hiddenSignIns' binaries, bare or
// by a path (~/.local/bin/gemini), where a command can start: `gh copilot` is a
// gh subcommand, not the copilot binary.
var signInCLIInvocation = regexp.MustCompile(`(?:^\s*|[;&|({]\s*|\$\(\s*|\b(?:then|do|if|exec|timeout\s+\S+|!)\s+)(?:[^\s'"();&|]*/)?(gemini|cursor-agent|copilot)(?:\s|$|\))`)

// checkCredentialsNoneSignIns: under `credentials: none` a run command that
// calls gemini, cursor-agent or copilot runs signed out, since the sandbox
// hides their sign-ins.
func (c *checker) checkCredentialsNoneSignIns(path, cmd, credentials string) {
	if !strings.EqualFold(strings.TrimSpace(credentials), "none") {
		return
	}
	var bins []string
	seen := map[string]bool{}
	for _, line := range strings.Split(joinContinuations(cmd), "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "#") {
			continue
		}
		for _, loc := range signInCLIInvocation.FindAllStringSubmatchIndex(line, -1) {
			bin := line[loc[2]:loc[3]]
			if seen[bin] || insideQuotes(line[:loc[2]]) {
				continue
			}
			seen[bin] = true
			bins = append(bins, bin)
		}
	}
	if len(bins) == 0 {
		return
	}
	sort.Strings(bins)
	dirs := make([]string, len(bins))
	for i, b := range bins {
		dirs[i] = hiddenSignIns[b]
	}
	runs := "runs signed out"
	if len(bins) > 1 {
		runs = "run signed out"
	}
	c.add(RuleCredentialsNoneSignIn, path,
		fmt.Sprintf("credentials: none hides %s from the command, so %s %s",
			strings.Join(dirs, ", "), strings.Join(bins, ", "), runs),
		"run it with credentials: inherit (the CLI then uses its sign-in on the machine)")
}
