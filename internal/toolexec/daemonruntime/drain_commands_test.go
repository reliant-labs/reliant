// Copyright (c) 2026 Reliant Labs
package daemonruntime

import (
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Every command the daemon serves says what a drain does with it, so a new
// one is classified when it is added (drain_commands.go).
func TestEveryRegisteredCommandHasADrainClass(t *testing.T) {
	reg := DefaultRegistry()
	reg.mu.RLock()
	var missing []string
	for name := range reg.handlers {
		if strings.HasPrefix(name, "test.") {
			continue // registered by tests in this package
		}
		if _, ok := drainCommandClass[name]; !ok {
			missing = append(missing, name)
		}
	}
	reg.mu.RUnlock()
	sort.Strings(missing)
	assert.Empty(t, missing, "classify these in drainCommandClass: does a drain admit them or hold them?")

	for name := range drainCommandClass {
		reg.mu.RLock()
		_, ok := reg.handlers[name]
		reg.mu.RUnlock()
		assert.True(t, ok, "drainCommandClass names %q, which no handler serves", name)
	}
}

// A drain holds new work and admits everything else: the 2026-12-10
// ovh-build-1 drain refused terminal opens and the UI's reads for 7 minutes.
func TestDrainHoldsWorkAndAdmitsTheRest(t *testing.T) {
	var u upgradeDrain
	u.draining = true
	for _, held := range []string{"exec.prepare", "exec.run", "exec.bg_start", "mcp.call_tool", "git.clone", "worktree.create", "forge.deploy_start"} {
		assert.False(t, u.beginCommand(held), "%s starts work: held", held)
	}
	for _, admitted := range []string{"terminal.create", "fs.read_file", "fs.get_tree", "worktree.git_status", "forge.project_name", "project.code_presence", "exec.bg_kill"} {
		assert.True(t, u.beginCommand(admitted), "%s is admitted during a drain", admitted)
		u.endCommand(admitted)
	}
	assert.False(t, u.beginCommand("test.unclassified"), "an unknown command is held: the safe side")
}

// Sealing waits for admitted commands, so the exit never cuts one off; past
// the deadline it seals regardless. Once sealed nothing is admitted.
func TestSealWaitsForAdmittedCommands(t *testing.T) {
	var u upgradeDrain
	u.draining = true
	require.True(t, u.beginCommand("fs.read_file"))
	assert.False(t, u.seal(false), "a command is running: not sealed")
	assert.True(t, u.beginCommand("fs.stat"), "still admitting")
	u.endCommand("fs.read_file")
	u.endCommand("fs.read_file")
	assert.True(t, u.seal(false), "nothing running: sealed")
	assert.False(t, u.beginCommand("fs.read_file"), "sealed: nothing is admitted until the exit")

	var late upgradeDrain
	late.draining = true
	require.True(t, late.beginCommand("fs.read_file"))
	assert.True(t, late.seal(true), "past the deadline: sealed with the command still running")
}

// waitForRunning does not end a drain on a command admitted after it counted
// nothing running.
func TestDrainWaitsForACommandAdmittedMidPoll(t *testing.T) {
	u := &upgradeDrain{draining: true, deadline: time.Now().Add(time.Hour)}
	require.True(t, u.beginCommand("fs.read_file"))
	polls := 0
	u.onPoll = func() {
		polls++
		if polls == 3 {
			u.endCommand("fs.read_file")
		}
	}
	u.poll = time.Millisecond
	ok := u.waitForRunning(t.Context(), func() int { return 0 }, nil)
	require.True(t, ok)
	assert.GreaterOrEqual(t, polls, 3, "the drain waited for the admitted command")
	assert.False(t, u.beginCommand("fs.read_file"), "sealed")
}
