package cli

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// runSmokeDriver runs the real smoke driver on a host uname names, without
// scaffolding, downloading tools or loading KCL: its forge logs each call, and
// its render extracts an empty $FIXTURE_LIB, a path under %TEMP%. It returns
// the directory the calls are logged in.
func runSmokeDriver(t *testing.T, uname string, env ...string) (root, out string, err error) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell fixture; the Windows job runs the real smoke")
	}
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash unavailable for shell fixture")
	}
	// Read the script in this process so edits invalidate Go's test cache.
	script, err := os.ReadFile(filepath.Join("..", "..", "scripts", "ci-windows-smoke.sh"))
	if err != nil {
		t.Fatal(err)
	}
	// Resolved: bash reports the physical directory, and macOS's temp
	// directory is reached through a symlink.
	root, err = filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	checkout := filepath.Join(root, "forge checkout")
	bin := filepath.Join(root, "bin")
	work := filepath.Join(root, "smoke work")
	for _, dir := range []string{checkout, bin, work} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	write := func(path, body string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	driver := filepath.Join(checkout, "smoke.sh")
	write(driver, string(script))
	write(filepath.Join(bin, "git"), `#!/usr/bin/env bash
set -euo pipefail
[[ "$*" == 'rev-parse --show-toplevel' ]]
[[ "$PWD" == "$FIXTURE_CHECKOUT" ]]
printf '%s\n' "$PWD" > "$FIXTURE_LOG/git-cwd"
printf '%s\n' "$PWD"
`)
	write(filepath.Join(bin, "mktemp"), `#!/usr/bin/env bash
set -euo pipefail
[[ "$*" == '-d' ]]
printf '%s\n' "$FIXTURE_WORK"
`)
	write(filepath.Join(bin, "forge"), `#!/usr/bin/env bash
set -euo pipefail
case "$1 $2" in
  'project new')
    printf '%s\n' "$PWD" > "$FIXTURE_LOG/new-cwd"
    printf '%s\n' "$@" > "$FIXTURE_LOG/new-argv"
    mkdir smoke
    ;;
  'env render')
    printf '%s\n' "$PWD" > "$FIXTURE_LOG/render-cwd"
    printf '%s\n' "$@" > "$FIXTURE_LOG/render-argv"
    if [[ -n "${FIXTURE_LIB:-}" ]]; then
      mkdir -p "$(dirname "$TEMP/$FIXTURE_LIB")"
      : > "$TEMP/$FIXTURE_LIB"
    fi
    ;;
  *) exit 1 ;;
esac
`)
	// buf is present, so a go invocation would be an unexpected download.
	write(filepath.Join(bin, "buf"), "#!/usr/bin/env bash\nexit 0\n")
	write(filepath.Join(bin, "go"), "#!/usr/bin/env bash\nexit 1\n")
	write(filepath.Join(bin, "uname"), "#!/usr/bin/env bash\nprintf '"+uname+"\\n'\n")
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, bash, driver)
	cmd.Dir = checkout
	cmd.Env = append(os.Environ(),
		"PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"),
		"FIXTURE_CHECKOUT="+checkout, "FIXTURE_WORK="+work, "FIXTURE_LOG="+root, "KCL_LIB_HOME=")
	cmd.Env = append(cmd.Env, env...)
	output, err := cmd.CombinedOutput()
	return root, string(output), err
}

// git must run before the driver leaves its checkout.
func TestWindowsSmokeScriptForwardsCheckoutRoot(t *testing.T) {
	root, out, err := runSmokeDriver(t, "Linux")
	if err != nil {
		t.Fatalf("smoke driver: %v\n%s", err, out)
	}
	checkout, work := filepath.Join(root, "forge checkout"), filepath.Join(root, "smoke work")
	wantFiles := map[string]string{
		"git-cwd":     checkout,
		"new-cwd":     work,
		"new-argv":    strings.Join([]string{"project", "new", "smoke", "--kind", "service", "--mod", "github.com/e2e/smoke", "--service", "api", "--link-forge", "--forge-root", checkout}, "\n"),
		"render-cwd":  filepath.Join(work, "smoke"),
		"render-argv": "env\nrender\ndev",
	}
	for name, want := range wantFiles {
		got, err := os.ReadFile(filepath.Join(root, name))
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != want+"\n" {
			t.Errorf("%s = %q, want %q", name, got, want+"\n")
		}
	}
}

// On Windows the smoke passes only when its own render extracted KCL's library
// into forge's entry: not when a test left one in the job's %TEMP%, in either
// place, nor when the render put it where forge no longer loads it from.
func TestWindowsSmokeScriptChecksItsOwnRendersLibrary(t *testing.T) {
	const entry = "kcl/libkcl@v9.9.9-windows-amd64-0123456789abcdef/kcl.dll"
	for _, tc := range []struct {
		name, extracted string
		ok              bool
	}{
		{"into forge's entry", entry, true},
		{"into the shared directory", "kcl/kcl.dll", false},
		{"nowhere", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			temp := t.TempDir()
			for _, leftover := range []string{entry, "kcl/kcl.dll"} {
				path := filepath.Join(temp, filepath.FromSlash(leftover))
				if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, nil, 0o644); err != nil {
					t.Fatal(err)
				}
			}
			_, out, err := runSmokeDriver(t, "MINGW64_NT-10.0", "TEMP="+temp, "FIXTURE_LIB="+tc.extracted)
			if tc.ok && (err != nil || !strings.Contains(out, "windows smoke ok")) {
				t.Fatalf("smoke driver: %v\n%s", err, out)
			}
			if !tc.ok && (err == nil || !strings.Contains(out, "did not extract kcl.dll")) {
				t.Fatalf("the smoke accepted a library its render did not extract: %v\n%s", err, out)
			}
		})
	}
}
