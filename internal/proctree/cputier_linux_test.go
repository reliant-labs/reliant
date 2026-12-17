// Copyright (c) 2026 Reliant Labs
//go:build linux

package proctree

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/reliant-labs/reliant/internal/cputier"
)

// fakeCommands is a plain directory standing in for the daemon's commands
// cgroup, enabling ctl for its children.
func fakeCommands(t *testing.T, ctl string) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "cgroup.subtree_control"), []byte(ctl), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

// Each configured tier gets a cgroup named for it under commands, with its
// weight, passing on the controllers commands enables; a command's cgroup
// goes under its tier's, a tier the machine does not configure under
// default's, and every command's under commands itself without tiers.
func TestTierCgroupsAndTheParentACommandGoesUnder(t *testing.T) {
	commands := fakeCommands(t, "cpu pids")
	tiers := cputier.Weights{cputier.Gate: 2500, cputier.PR: 600, cputier.Default: 100}
	dirs, err := makeTierCgroups(commands, tiers)
	if err != nil {
		t.Fatal(err)
	}
	for name, w := range map[string]string{cputier.Gate: "2500", cputier.PR: "600", cputier.Default: "100"} {
		dir := filepath.Join(commands, name)
		if dirs[name] != dir {
			t.Errorf("tier %s: dir %q, want %q", name, dirs[name], dir)
		}
		if got := readFile(t, filepath.Join(dir, "cpu.weight")); got != w {
			t.Errorf("tier %s: cpu.weight %q, want %q", name, got, w)
		}
		if got := readFile(t, filepath.Join(dir, "cgroup.subtree_control")); got != "+cpu +pids" {
			t.Errorf("tier %s: subtree_control written %q, want +cpu +pids", name, got)
		}
	}

	l := &Limiter{commands: commands, tiers: tiers, tierDirs: dirs}
	for tier, want := range map[string]string{
		cputier.Gate:    dirs[cputier.Gate],
		cputier.PR:      dirs[cputier.PR],
		cputier.Release: dirs[cputier.Default], // not configured here
		"":              dirs[cputier.Default], // an older server's command
	} {
		if got := l.commandParent(Owner{CPUTier: tier}); got != want {
			t.Errorf("tier %q: parent %q, want %q", tier, got, want)
		}
	}
	flat := &Limiter{commands: commands}
	if got := flat.commandParent(Owner{CPUTier: cputier.Gate}); got != commands {
		t.Errorf("without tiers: parent %q, want commands %q", got, commands)
	}
}

// A tier whose cgroup cannot be set up leaves no tier made: a machine gets
// all its tiers or none.
func TestTierCgroupsAllOrNone(t *testing.T) {
	commands := fakeCommands(t, "cpu pids")
	// A file where the release tier's directory would go: its cgroup.
	if err := os.WriteFile(filepath.Join(commands, cputier.Release), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := makeTierCgroups(commands, cputier.Weights{cputier.Gate: 2500, cputier.Release: 10000, cputier.Default: 100})
	if err == nil {
		t.Fatal("makeTierCgroups succeeded with a tier it could not make")
	}
	for _, name := range []string{cputier.Gate, cputier.Default} {
		if _, statErr := os.Stat(filepath.Join(commands, name)); !os.IsNotExist(statErr) {
			t.Errorf("tier %s was left behind after the failure (%v)", name, statErr)
		}
	}
}

// At start-up the empty cgroup of a well-known tier the machine no longer
// configures goes; a configured one, one still holding a command cgroup, and
// any other directory stay.
func TestSweepTiersRemovesOnlyUnconfiguredWellKnownTiers(t *testing.T) {
	commands := fakeCommands(t, "")
	mk := func(rel string) string {
		p := filepath.Join(commands, rel)
		if err := os.MkdirAll(p, 0o755); err != nil {
			t.Fatal(err)
		}
		return p
	}
	stale, kept, busy, other := mk(cputier.PR), mk(cputier.Gate), mk(cputier.Chat), mk("commands")
	// A command cgroup in chat whose daemon is alive (pid 1 always is).
	live := mk(filepath.Join(cputier.Chat, cmdPrefix+"1-1"))
	sweepTiers(commands, cputier.Weights{cputier.Gate: 2500, cputier.Default: 100})
	exists := func(p string) bool { _, err := os.Stat(p); return err == nil }
	if exists(stale) {
		t.Error("an unconfigured, empty well-known tier was not removed")
	}
	for _, p := range []string{kept, busy, other, live} {
		if !exists(p) {
			t.Errorf("%s was removed", p)
		}
	}
}

// On a real delegated cgroup v2 tree, a command runs under its run's tier's
// cgroup, which has the tier's weight, with its own cgroup at its run's
// weight; a tier the machine does not configure runs under default.
func TestCommandRunsUnderItsTiersCgroup(t *testing.T) {
	l := weightedLimiter(t)
	tiers := cputier.Weights{cputier.Gate: 2500, cputier.Chat: 100, cputier.Default: 50}
	dirs, err := makeTierCgroups(l.commands, tiers)
	if err != nil {
		t.Fatal(err)
	}
	l.tiers, l.tierDirs = tiers, dirs
	t.Cleanup(func() {
		l.sweepOwn()
		for _, dir := range dirs {
			if err := os.Remove(dir); err != nil {
				t.Errorf("removing tier cgroup: %v", err)
			}
		}
	})
	if got := readFile(t, filepath.Join(dirs[cputier.Gate], "cpu.weight")); got != "2500" {
		t.Fatalf("gate tier cpu.weight %q, want 2500", got)
	}
	for _, c := range []struct {
		owner      Owner
		tier       string
		leafWeight string
	}{
		{Owner{CPUTier: cputier.Gate, CPUWeight: 600}, cputier.Gate, "600"},
		{Owner{CPUTier: cputier.Chat}, cputier.Chat, "100"},
		{Owner{CPUTier: cputier.Release}, cputier.Default, "100"},
		{Owner{}, cputier.Default, "100"},
	} {
		cmd := exec.Command("cat", "/proc/self/cgroup")
		out, weight, tree := runIn(t, l, cmd, c.owner)
		if tree.Cgroup() == "" {
			t.Fatalf("owner %+v: no cgroup", c.owner)
		}
		want := strings.TrimPrefix(filepath.Join(dirs[c.tier], filepath.Base(tree.Cgroup())), cgroupFS)
		if got := strings.TrimSpace(strings.TrimPrefix(out, "0::")); got != want {
			t.Errorf("owner %+v: ran in %q, want %q", c.owner, got, want)
		}
		if weight != c.leafWeight {
			t.Errorf("owner %+v: command cgroup cpu.weight %q, want %q", c.owner, weight, c.leafWeight)
		}
	}
	// A tier's cgroup removed by hand: the command still gets a cgroup of
	// its own, beside the tiers.
	if err := os.Remove(dirs[cputier.Chat]); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("true")
	tree := l.Prepare(cmd, Owner{CPUTier: cputier.Chat})
	if got := filepath.Dir(tree.Cgroup()); got != l.commands {
		t.Errorf("with its tier's cgroup gone the command's went under %q, want %q", got, l.commands)
	}
	if err := tree.Start(context.Background(), cmd); err != nil {
		t.Fatal(err)
	}
	_ = cmd.Wait()
	tree.Release()
	delete(dirs, cputier.Chat)
}
