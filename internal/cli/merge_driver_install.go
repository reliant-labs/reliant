package cli

// Installing the generated-file merge driver on purpose, and checking it.
//
// `forge merge-driver install` is how a clone gets the driver: writing
// commands wire it only when forge.yaml says `git: {merge_driver: auto}`, and
// when it says nothing they only repair a driver a clone already has that
// cannot run (ensureGeneratedMergeDriver, forge#2232). Without it — and in a merge
// queue's pool checkout whose scripts set FORGE_NO_MERGE_DRIVER so a gate
// never rewrites git config — a checkout merges with whatever driver the
// shared config happens to name, which may be none or several pins old.
// `forge merge-driver install` is the explicit step for those:
// it wires THIS forge into the checkout (ignoring FORGE_NO_MERGE_DRIVER,
// because it is asked for), then checks the result and fails if the checkout
// still cannot merge forge's files. `forge merge-driver check` is the check
// alone, for a script to run before a merge it cannot afford to get wrong.
//
// A forge binary a driver needs and cannot find is installed rather than
// worked around: the driver command reinstalls its own version
// (driverCommandLine), and a driver from another pin installs the pin
// (installedForge, below). Only when neither is possible does a merge fail,
// and it fails loudly.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/reliant-labs/forge/internal/atomicfile"
	"github.com/reliant-labs/forge/internal/cli/cmdutil"
)

// installForge installs forge at version into gobin. A seam for tests: the
// real one needs the Go toolchain and the module proxy.
var installForge = func(ctx context.Context, w io.Writer, version, gobin string) error {
	cmd := exec.CommandContext(ctx, "go", "install", forgeModulePath+"/cmd/forge@"+version)
	// Outside any module and workspace, with no inherited -mod or -tags:
	// `go install <module>@<version>` builds exactly that version.
	cmd.Dir = os.TempDir()
	cmd.Env = append(os.Environ(), "GOBIN="+gobin, "GOWORK=off", "GOFLAGS=")
	cmd.Stdout, cmd.Stderr = w, w
	return cmd.Run()
}

// installedForge returns the durable copy of forge at version, installing it
// into the durable-copy directory (<cache>/<identity>/forge) when it is not
// there. The copy is marked used, so pruning keeps it.
func installedForge(ctx context.Context, w io.Writer, version string) (string, error) {
	id := forgeIdentity(version)
	if id == "" || !installableForgeVersion(version) {
		return "", fmt.Errorf("%q names no forge version to install", version)
	}
	cache, err := mergeDriverCacheDir()
	if err != nil {
		return "", err
	}
	dir := filepath.Join(cache, id)
	// go install names the binary for the host: forge.exe on Windows.
	bin := filepath.Join(dir, "forge"+exeSuffix())
	if !isExecutableFile(bin) {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return "", err
		}
		fmt.Fprintf(w, "forge merge-generated: installing forge %s into %s\n", version, dir)
		if err := installForge(ctx, w, version, dir); err != nil {
			return "", fmt.Errorf("go install forge@%s: %w", version, err)
		}
		if !isExecutableFile(bin) {
			return "", fmt.Errorf("go install forge@%s wrote no %s", version, bin)
		}
		pruneDriverCopies(cache, id)
	}
	now := time.Now()
	_ = os.Chtimes(dir, now, now)
	return bin, nil
}

// isExecutableFile reports whether p is a file a driver command can run. On
// Windows that is any regular file: NTFS keeps no execute bit (os.Stat never
// reports one), and the sh git runs a driver through executes a script or an
// .exe by its contents.
func isExecutableFile(p string) bool {
	info, err := os.Stat(p)
	if err != nil || !info.Mode().IsRegular() {
		return false
	}
	return runtime.GOOS == "windows" || info.Mode()&0o111 != 0
}

// touchDriverCopy marks the durable copy this process runs from as used, so
// pruning (keptDriverCopies) evicts copies nothing merges with before one a
// checkout's driver is still running.
func touchDriverCopy() {
	exe, err := os.Executable()
	if err != nil {
		return
	}
	cache, err := mergeDriverCacheDir()
	if err != nil {
		return
	}
	dir := filepath.Dir(exe)
	if rel, err := filepath.Rel(cache, dir); err != nil || rel == "." || strings.HasPrefix(rel, "..") || strings.Contains(rel, string(filepath.Separator)) {
		return
	}
	now := time.Now()
	_ = os.Chtimes(dir, now, now)
}

// mergeDriverReport is what `forge merge-driver check` found.
type mergeDriverReport struct {
	command  string   // the driver command this checkout runs
	problems []string // each one means a merge here will not run forge
	notes    []string // worth saying, not a failure
}

// mergeDriverProbe is a generated file's name that no project has.
const mergeDriverProbe = "forge_merge_driver_probe_gen.go"

// checkMergeDriver inspects the checkout at root: are forge's files routed to
// the driver, and does the driver command name a forge that exists?
func checkMergeDriver(root string) mergeDriverReport {
	var r mergeDriverReport
	attr := gitTrimmed(root, "check-attr", "merge", "--", mergeDriverProbe)
	if !strings.HasSuffix(attr, ": merge: "+generatedMergeDriver) {
		r.problems = append(r.problems, fmt.Sprintf("generated files are not routed to the driver (git check-attr merge %s: %q): neither .gitattributes nor info/attributes says merge=%s", mergeDriverProbe, attr, generatedMergeDriver))
	}
	r.command = gitTrimmed(root, "config", "--get", "merge."+generatedMergeDriver+".driver")
	switch {
	case r.command == "":
		r.problems = append(r.problems, "no merge."+generatedMergeDriver+".driver is configured: git would merge forge's files as plain text")
	case !driverCommandUsable(r.command):
		r.problems = append(r.problems, fmt.Sprintf("the driver command names a forge that is gone, is too old to merge state files, or is asked for a subcommand it has not: %s", r.command))
	}
	if pin, binary, skewed := mergeDriverSkew(root); skewed {
		if _, ok := pinnedDriverCommand(root, pin); !ok {
			r.notes = append(r.notes, fmt.Sprintf("this checkout's forge is %s and forge.yaml pins %s; a merge installs the pinned forge on first use", binary, pin))
		}
	}
	return r
}

// tryMergeDriver is checkMergeDriver, and then one small merge through the
// configured command, run the way git runs it: a command can name a forge that
// exists and still merge nothing. The merge is handed to the pinned forge as
// a real one is, which installs it when this machine has none.
func tryMergeDriver(ctx context.Context, root string) mergeDriverReport {
	r := checkMergeDriver(root)
	if len(r.problems) > 0 {
		return r
	}
	if _, err := exec.LookPath("sh"); err != nil {
		r.notes = append(r.notes, "the driver was not tried: git runs it through its own sh, and none is on PATH here")
		return r
	}
	if out, err := mergeThroughDriver(ctx, root, r.command); err != nil {
		r.problems = append(r.problems, fmt.Sprintf("the driver command does not merge: %v\n  command: %s\n  output: %s", err, r.command, strings.TrimSpace(out)))
	}
	return r
}

// mergeThroughDriver merges two sides that change different lines of a small
// file through command, and fails unless the result holds both.
func mergeThroughDriver(ctx context.Context, root, command string) (output string, err error) {
	top := gitTrimmed(root, "rev-parse", "--show-toplevel")
	if top == "" {
		return "", errors.New("not in a git work tree")
	}
	dir, err := os.MkdirTemp("", "forge-merge-check-")
	if err != nil {
		return "", err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	args := make([]string, 0, 5)
	for _, f := range []struct{ name, body string }{
		{"base", "one\ntwo\nthree\nfour\nfive\n"},
		{"ours", "ONE\ntwo\nthree\nfour\nfive\n"},
		{"theirs", "one\ntwo\nthree\nfour\nFIVE\n"},
	} {
		p := filepath.Join(dir, f.name)
		if err := atomicfile.WriteFile(p, []byte(f.body), 0o600); err != nil {
			return "", err
		}
		args = append(args, filepath.ToSlash(p))
	}
	// %P is relative to the top of the work tree, where git runs the driver.
	probe := mergeDriverProbe
	if prefix := gitTrimmed(root, "rev-parse", "--show-prefix"); prefix != "" {
		probe = prefix + probe
	}
	cmd := driverShellCommand(ctx, command, append(args, "7", probe))
	cmd.Dir = top
	out, err := cmd.CombinedOutput()
	if err != nil {
		return string(out), err
	}
	merged, err := os.ReadFile(filepath.Join(dir, "ours"))
	if err != nil {
		return string(out), err
	}
	if string(merged) != "ONE\ntwo\nthree\nfour\nFIVE\n" {
		return string(out), fmt.Errorf("it exited 0 and left %q", merged)
	}
	return string(out), nil
}

func (r mergeDriverReport) write(w io.Writer, root string) error {
	for _, n := range r.notes {
		fmt.Fprintf(w, "note: %s\n", n)
	}
	if len(r.problems) == 0 {
		fmt.Fprintf(w, "merge driver OK in %s: %s\n", root, r.command)
		return nil
	}
	for _, p := range r.problems {
		fmt.Fprintf(w, "merge driver: %s\n", p)
	}
	return exitCodeError{code: 1, msg: fmt.Sprintf("forge's merge driver is not usable in %s; run `%s merge-driver install` with the pinned forge", root, cmdutil.Name())}
}

func newMergeDriverCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "merge-driver",
		Short: "Install or check the git merge driver for forge-generated files in this checkout",
		Long: `forge merges its generated and state files through a git merge driver,
which keeps fingerprint lines for forge generate to refresh instead of
conflicting on them. The driver lives in the clone's git config
(merge.forge-generated.*, and routes in info/attributes when the project
commits none), which every worktree of the clone shares.

install wires this forge into the checkout (even under FORGE_NO_MERGE_DRIVER=1),
removes the stale per-worktree driver entries an older forge left in any
worktree's config.worktree (they shadow the shared command there),
and fails if the checkout still cannot merge forge's files. Run it once per
clone, and again after a pin bump if check says so. check reports the same
without changing the clone. Both end with one small merge through the driver,
which installs the pinned forge if this machine has none, as a real merge does.

Writing commands (generate, project upgrade, scaffold, ...) do not wire a
clone that has no forge driver: they say, once per checkout and forge
version, when it has no usable one. A clone that already has forge's driver
(an earlier forge wired one, or install did) gets it repaired by them when it
cannot run, and no git config write while it can; once per checkout and forge
version they say what install would still update (new routes, a newer command
shape). forge.yaml decides it outright:

  git:
    merge_driver: auto     # every writing command wires and repairs it
    merge_driver: manual   # only install writes git config`,
		Annotations: map[string]string{skipHookActivationAnnotation: ""},
	}
	cmd.AddCommand(&cobra.Command{
		Use:          "install",
		Short:        "Wire this forge in as the checkout's merge driver, then check it",
		Args:         cobra.NoArgs,
		Annotations:  map[string]string{skipHookActivationAnnotation: ""},
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			root, err := cmdutil.FindProjectRoot()
			if err != nil || root == "" {
				return errors.New("merge-driver install: not inside a forge project")
			}
			wireGeneratedMergeDriver(cmd.ErrOrStderr(), root, true)
			return tryMergeDriver(cmd.Context(), root).write(cmd.OutOrStdout(), root)
		},
	})
	cmd.AddCommand(&cobra.Command{
		Use:          "check",
		Short:        "Fail unless forge's generated files in this checkout merge through a forge that exists",
		Args:         cobra.NoArgs,
		Annotations:  map[string]string{skipHookActivationAnnotation: ""},
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			root, err := cmdutil.FindProjectRoot()
			if err != nil || root == "" {
				return errors.New("merge-driver check: not inside a forge project")
			}
			return tryMergeDriver(cmd.Context(), root).write(cmd.OutOrStdout(), root)
		},
	})
	return cmdutil.StrictGroup(cmd)
}
