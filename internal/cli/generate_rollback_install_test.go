package cli

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/reliant-labs/forge/internal/checksums"
)

// Generate steps that run a package manager let it write beside the manifest.
// A later failure must put those files back, with the project dir "." as
// `forge generate` passes it.
func TestRollbackRestoresFilesAFrontendInstallWrote(t *testing.T) {
	const feDir = "frontends/web"
	// Creates the plugin the buf pre-flight is looking for.
	const plugin = "mkdir -p node_modules/.bin\nprintf '#!/bin/sh\\n' > node_modules/.bin/protoc-gen-es\nchmod +x node_modules/.bin/protoc-gen-es\n"
	const pluginManifest = "node_modules/@bufbuild/protoc-gen-es/package.json"

	cases := []struct {
		name, runner, script string
		// before is the frontend's tree before the run; the run must leave
		// each of these files as written here.
		before map[string]string
		// created is a file the package manager adds, which the rollback
		// must remove; "" for none.
		created string
		run     func() error
	}{
		{
			name:    "TypeScript plugin install with pnpm",
			runner:  "pnpm",
			script:  "printf 'rewritten\\n' > pnpm-lock.yaml\nprintf 'allowBuilds: {}\\n' > pnpm-workspace.yaml\n",
			before:  map[string]string{"package.json": "{}\n", "pnpm-lock.yaml": "committed\n"},
			created: "pnpm-workspace.yaml",
			run:     func() error { return ensureTSPluginInstalled("web", ".", feDir) },
		},
		{
			name:    "buf pre-flight install with npm and no lockfile",
			runner:  "npm",
			script:  "printf '{}\\n' > package-lock.json\n" + plugin,
			before:  map[string]string{"package.json": "{}\n"},
			created: "package-lock.json",
			run: func() error {
				template := bufGenV2("  - local: " + feLocalPlugin + "\n    out: frontends/web/src/gen\n")
				return preflightBufTemplate(".", "buf.gen.yaml", []byte(template), nil)
			},
		},
		{
			name:   "npm ci reconciling protoc-gen-es with the lockfile",
			runner: "npm",
			script: "printf 'rewritten\\n' > package-lock.json\nprintf '{\"version\":\"2.16.0\"}' > " + pluginManifest + "\n",
			before: map[string]string{
				"package.json":      "{}\n",
				"package-lock.json": `{"packages":{"node_modules/@bufbuild/protoc-gen-es":{"version":"2.16.0"}}}`,
				pluginManifest:      `{"version":"2.14.0"}`,
			},
			run: func() error {
				return ensureTSPluginMatchesLock("web", ".", feDir, "./"+feDir+"/node_modules/.bin/protoc-gen-es")
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			requirePOSIXFake(t, tc.runner)
			root := t.TempDir()
			dir := filepath.Join(root, feDir)
			for name, body := range tc.before {
				mustWriteFile(t, filepath.Join(dir, name), body)
			}
			bin := t.TempDir()
			if err := os.WriteFile(filepath.Join(bin, tc.runner), []byte("#!/bin/sh\n"+tc.script), 0o755); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PATH", bin+string(os.PathListSeparator)+"/usr/bin"+string(os.PathListSeparator)+"/bin")
			t.Setenv("FORGE_SKIP_NPM_INSTALL", "")
			t.Chdir(root)
			checksums.BeginRollbackJournal(".")
			t.Cleanup(checksums.CommitRollback)

			if err := tc.run(); err != nil {
				t.Fatal(err)
			}
			checksums.RestoreRollback(".")

			if tc.created != "" {
				if _, err := os.Stat(filepath.Join(dir, tc.created)); !os.IsNotExist(err) {
					t.Errorf("%s the install created survived the rollback: %v", tc.created, err)
				}
			}
			for name, want := range tc.before {
				// node_modules is not rewound.
				if name == pluginManifest {
					continue
				}
				got, err := os.ReadFile(filepath.Join(dir, name))
				if err != nil || string(got) != want {
					t.Errorf("%s not restored: %q, %v", name, got, err)
				}
			}
		})
	}
}
