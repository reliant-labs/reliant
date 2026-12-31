// Copyright (c) 2026 Reliant Labs
package usercmd

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/daemonpolicy"
	"github.com/reliant-labs/reliant/internal/worktreereclaim"
)

// A reviewing agent lists the proposals and attaches notes in one call each;
// a note is not a decision, so an agent's shell may write one.
func TestWorktreeProposalsAndNotes(t *testing.T) {
	t.Setenv(daemonpolicy.AgentShellEnv, "1")
	dir := t.TempDir()
	rep := worktreereclaim.SweepReport{Version: 1, Mode: worktreereclaim.SweepOn, FinishedAt: time.Date(2026, 11, 8, 12, 0, 0, 0, time.UTC), Entries: []worktreereclaim.SweepEntry{{
		Key: "p-1", Fingerprint: "fp-1", Path: "/tmp/wt", Class: worktreereclaim.ClassNeedsApproval, Outcome: worktreereclaim.OutcomeAwaiting,
	}}}
	b, _ := json.Marshal(rep)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "report.json"), b, 0o600))
	run := func(stdin string, args ...string) (string, error) {
		return executeIn(t, stdin, append(args, "--state-dir", dir)...)
	}
	out, err := run("", "worktree", "reclaim", "proposals")
	require.NoError(t, err)
	var set worktreereclaim.ProposalSet
	require.NoError(t, json.Unmarshal([]byte(out), &set))
	require.Len(t, set.Proposals, 1)
	assert.Equal(t, "fp-1", set.Proposals[0].Fingerprint)

	out, err = run(`[{"key":"p-1","fingerprint":"fp-1","text":"looks abandoned"}]`, "worktree", "reclaim", "note", "--from", "-")
	require.NoError(t, err)
	assert.Contains(t, out, "noted p-1")
	_, err = run("", "worktree", "reclaim", "note", "p-1", "stale", "--fingerprint", "fp-0")
	require.Error(t, err)

	// --from is bounded: an oversized input is refused before it is parsed,
	// and the note already recorded stands.
	huge := `[{"key":"p-1","fingerprint":"fp-1","text":"` + strings.Repeat("x", worktreereclaim.MaxNotesInputBytes) + `"}]`
	_, err = run(huge, "worktree", "reclaim", "note", "--from", "-")
	require.ErrorContains(t, err, "more than")

	set, err = worktreereclaim.PendingProposals(dir)
	require.NoError(t, err)
	assert.Equal(t, "looks abandoned", set.Proposals[0].Note)
}

// Approving a reclaim is refused to everyone: no check this command could
// make tells a person from an agent running as the same user, so an agent
// that clears the agent-shell marker is refused exactly as one that keeps
// it, and nothing is recorded. Declining (which only ever keeps a worktree)
// is refused to an agent's shell.
func TestWorktreeApproveIsRefusedEvenWithoutTheAgentMarker(t *testing.T) {
	decide := func(t *testing.T, args ...string) ([]os.DirEntry, error) {
		t.Helper()
		state := t.TempDir()
		_, err := executeIn(t, "", append(append([]string{"worktree", "reclaim"}, args...), "--state-dir", state)...)
		entries, rerr := os.ReadDir(state)
		require.NoError(t, rerr)
		return entries, err
	}
	for _, marker := range []string{"1", ""} {
		t.Setenv(daemonpolicy.AgentShellEnv, marker)
		for _, extra := range [][]string{nil, {"--answer", "q-1"}} {
			entries, err := decide(t, append([]string{"approve", "p-0123456789abcdef"}, extra...)...)
			require.Error(t, err, "marker %q %v", marker, extra)
			if extra == nil {
				assert.Contains(t, err.Error(), "approving a reclaim here is not available")
			}
			assert.Empty(t, entries, "a refused approval wrote state")
		}
	}

	t.Setenv(daemonpolicy.AgentShellEnv, "1")
	entries, err := decide(t, "decline", "p-0123456789abcdef")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "an agent cannot decline")
	assert.Empty(t, entries, "a refused decision wrote state")

	// A person's shell gets as far as the report, which does not exist here.
	t.Setenv(daemonpolicy.AgentShellEnv, "")
	_, err = decide(t, "decline", "p-0123456789abcdef")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "no sweep report")
}

// The report leads with every process that blocks reclaim, one line each, so
// whoever reads it knows what to end.
func TestPrintSweepReport_NamesBlockers(t *testing.T) {
	seen := time.Date(2026, 11, 10, 11, 0, 0, 0, time.UTC)
	rep := worktreereclaim.SweepReport{Mode: worktreereclaim.SweepDryRun, FinishedAt: seen, Blockers: []worktreereclaim.ReclaimBlocker{
		{PID: 2789376, Comm: "python3", Unreadable: "cwd", StartedAt: seen.Add(-7 * time.Hour), FirstSeen: seen, LastSeen: seen, Worktrees: 39},
	}}
	var out bytes.Buffer
	printSweepReport(&out, rep)
	assert.Contains(t, out.String(), "BLOCKED: pid 2789376 (python3, up 7h0m0s) blocks worktree reclaim: 39 worktree(s) held; its cwd cannot be read")
}
