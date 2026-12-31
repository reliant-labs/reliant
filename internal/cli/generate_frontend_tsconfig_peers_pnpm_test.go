package cli

import (
	"path/filepath"
	"testing"

	"github.com/reliant-labs/forge/internal/frontenddeps"
	"github.com/reliant-labs/forge/internal/generator"
	"github.com/reliant-labs/forge/internal/webruntimepeers"
)

// pnpmFrontend writes a pnpm frontend's tracked files: the packageManager pin
// and lockfile, and its own pnpm-workspace.yaml when ownRoot (the scaffold
// default).
func pnpmFrontend(t *testing.T, feDir string, ownRoot bool) {
	t.Helper()
	mustMkdirAll(t, feDir)
	mustWrite(t, filepath.Join(feDir, "package.json"),
		`{"packageManager":"pnpm@12.15.0","dependencies":{"@reliantlabs/forge-web-runtime":"^0.14.6"}}`)
	mustWrite(t, filepath.Join(feDir, "pnpm-lock.yaml"), "lockfileVersion: '9.0'\n")
	if ownRoot {
		mustWrite(t, filepath.Join(feDir, "pnpm-workspace.yaml"), "engineStrict: true\n")
	}
}

// A pnpm frontend's peers resolve from its OWN node_modules in every install
// forge makes — standalone, and through the dev web-runtime bridge's root
// (whose node_modules holds only .pnpm). The tracked files say pnpm, so the
// answer is Known and identical on a CI clone and on a bridged developer
// tree. It used to be Known=false, which kept control-plane's committed
// "../../node_modules/…" pins from the npm-bridge era; under the pnpm bridge
// they named nothing and the frontend typecheck failed 2,819 times with
// "GenService … is not assignable to … DescService" (two @bufbuild/protobuf).
func TestPnpmFrontendPinLayoutIsDeclaredLocal(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name        string
		ownRoot     bool
		rootFile    string // the project's root pnpm-workspace.yaml, "" for none
		wantHoisted bool
	}{
		{name: "own pnpm root (scaffold default)", ownRoot: true},
		{name: "own root under the dev bridge root", ownRoot: true,
			rootFile: frontenddeps.PnpmBridgeMarker + "\npackages:\n    - frontends/console\n"},
		{name: "member of a tracked isolated workspace", rootFile: "packages:\n  - frontends/*\n"},
		{name: "member of a tracked hoisted workspace", rootFile: "nodeLinker: hoisted\npackages:\n  - frontends/*\n", wantHoisted: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			for _, installed := range []bool{false, true} {
				projectDir := t.TempDir()
				feDir := filepath.Join(projectDir, "frontends", "console")
				pnpmFrontend(t, feDir, tc.ownRoot)
				if tc.rootFile != "" {
					mustWrite(t, filepath.Join(projectDir, "pnpm-workspace.yaml"), tc.rootFile)
				}
				if installed {
					// What a pnpm root install leaves at the root: the
					// virtual store, and no package a "../../" pin names.
					mustMkdirAll(t, filepath.Join(projectDir, "node_modules", ".pnpm"))
					mustMkdirAll(t, filepath.Join(feDir, "node_modules", "@connectrpc", "connect"))
				}
				got := generator.DetectFrontendPinLayout(projectDir, feDir)
				if !got.Known || got.Hoisted != tc.wantHoisted {
					t.Errorf("DetectFrontendPinLayout(installed=%v) = %+v, want {Hoisted:%v Known:true}",
						installed, got, tc.wantHoisted)
				}
			}
		})
	}
}

// control-plane's internal-console exactly: a pnpm frontend that is its own
// root, committed with hoisted pins. Generate retargets them to the
// frontend's own node_modules once, and a second pass is a no-op.
func TestReconcileRetargetsPnpmFrontendsHoistedPins(t *testing.T) {
	t.Parallel()

	projectDir := t.TempDir()
	feDir := filepath.Join(projectDir, "frontends", "internal-console")
	pnpmFrontend(t, feDir, true)
	path := filepath.Join(feDir, "tsconfig.json")
	mustWrite(t, path, tsconfigWithPins(true))

	layout := generator.DetectFrontendPinLayout(projectDir, feDir)
	if !addPeerPinsToTsconfig(path, layout) {
		t.Fatal("left the hoisted pins of a pnpm frontend in place; under the pnpm dev bridge they name nothing")
	}
	paths := parseTsconfig(t, mustReadTsconfig(t, path))
	for _, pkg := range tsconfigPeerPins() {
		want := webruntimepeers.TypePinPath(pkg, false, "")
		if got := paths[pkg]; len(got) != 1 || got[0] != want {
			t.Errorf("paths[%q] = %v, want exactly [%q]", pkg, got, want)
		}
	}
	if addPeerPinsToTsconfig(path, layout) {
		t.Error("second pass reported a change; the reconcile must be idempotent")
	}
}
