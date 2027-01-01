package main

import (
	"os"
	"path/filepath"
)

// installSteps installs the node_modules a selected lane runs against when
// they are missing or older than their lockfile, before any test runs. A
// fresh worktree has none: the web lane then failed in seconds with vite's
// "Could not resolve '@vitejs/plugin-react'" and "Cannot find package
// 'vitest'", naming nothing about the install (obs report fe05d371), and a
// stale tree failed tsc -b on types the lockfile had already moved past.
//
// The rule is scripts/merge-gate.sh's npm_install, so the merge gate (which
// installs before it calls `run`) leaves nothing here to do: node_modules is
// current when node_modules/.modules.yaml is newer than pnpm-lock.yaml (the
// touch dates it after a no-op install, which pnpm 12 leaves alone), and for
// electron also when its postinstall fetched the binary its tests load.
// tools/protoc-gen-es is not here: task generate:check installs it itself.
func (r *runner) installSteps(pl *Plan, enabled map[lane]bool) []step {
	web := enabled[laneWeb] && len(r.webStepsOf(pl)) > 0 ||
		enabled[laneWebBuild] && pl.WebBuild.Full
	var out []step
	if web {
		out = append(out, r.installStep(filepath.Join("frontends", "web"))...)
	}
	if enabled[laneMobile] && pl.Mobile.Selected {
		out = append(out, r.installStep(filepath.Join("frontends", "mobile"))...)
	}
	if enabled[laneElectron] && pl.Electron.Full {
		out = append(out, r.installStep("electron")...)
	}
	return out
}

// installStep is the frozen install of one pnpm project, or nothing when its
// node_modules is current (or it has no pnpm lockfile).
func (r *runner) installStep(dir string) []step {
	abs := filepath.Join(r.root, dir)
	lock, err := os.Stat(filepath.Join(abs, pnpmLock))
	if err != nil {
		return nil
	}
	stamp, err := os.Stat(filepath.Join(abs, "node_modules", ".modules.yaml"))
	current := err == nil && stamp.ModTime().After(lock.ModTime())
	scripts := " --ignore-scripts"
	if dir == "electron" {
		// electron's own install script fetches the Electron binary its
		// tests load (electron/pnpm-workspace.yaml's allowBuilds).
		scripts = ""
		if _, err := os.Stat(filepath.Join(abs, "node_modules", "electron", "path.txt")); err != nil {
			current = false
		}
	}
	if current {
		return nil
	}
	return []step{{
		name: "install " + filepath.ToSlash(dir) + "/node_modules (missing or older than " + pnpmLock + "; task deps does the same)",
		dir:  abs,
		argv: []string{"sh", "-c", "pnpm install --frozen-lockfile" + scripts +
			" --config.confirmModulesPurge=false --reporter=silent && touch node_modules/.modules.yaml"},
		prerequisite: true,
	}}
}
