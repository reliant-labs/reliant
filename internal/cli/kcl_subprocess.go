package cli

// Environment KCL must read project-relative files without changing an
// embedder's process cwd. Reuse kcl eval's JSON/-D protocol in a child whose
// cwd is the project. Capabilities are chosen by the operation, not KCL or
// ambient environment variables.
import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/reliant-labs/forge/internal/devstack"
	"github.com/reliant-labs/forge/internal/kclplugin"
)

type kclRenderContext struct {
	Blocks      string // empty: unarmed; inspect: existing blocks; claim: launch
	Materialize bool
	Active      bool // operation armed dev-stack git facts
}

var kclContexts = struct {
	sync.Mutex
	byTarget map[string]kclRenderContext
}{byTarget: map[string]kclRenderContext{}}

func kclContextKey(projectDir, env string) string {
	abs, _ := filepath.Abs(projectDir)
	return filepath.Clean(abs) + "\x00" + env
}

func rememberKCLContext(projectDir, env string, c kclRenderContext) {
	kclContexts.Lock()
	defer kclContexts.Unlock()
	kclContexts.byTarget[kclContextKey(projectDir, env)] = c
}

func rememberedKCLContext(projectDir, env string) kclRenderContext {
	kclContexts.Lock()
	defer kclContexts.Unlock()
	return kclContexts.byTarget[kclContextKey(projectDir, env)]
}

// Seam for deterministic cancellation tests; production always execs itself.
var newKCLEvalProcess = exec.CommandContext

func evalKCLSubprocess(ctx context.Context, projectDir, source, env string, options []string) ([]byte, error) {
	return evalKCLCommand(ctx, projectDir, source, env, options, nil, "json")
}

func evalKCLCommand(ctx context.Context, projectDir, source, env string, options, selectors []string, format string) ([]byte, error) {
	root, err := filepath.Abs(projectDir)
	if err != nil {
		return nil, err
	}
	if !filepath.IsAbs(source) {
		source, err = filepath.Abs(source)
	}
	if err != nil {
		return nil, err
	}
	route, err := forgeExecCommand()
	if err != nil {
		return nil, err
	}
	c := rememberedKCLContext(root, env)
	// Internal re-entry must stay on this binary, not delegate to an older
	// project pin that cannot understand the render-context flags.
	args := append(slices.Clone(route[1:]), "-C", root, "kcl", "eval", source, "--allow-version-skew", "--format", format, "--process-rooted")
	for _, selector := range selectors {
		args = append(args, "-S", selector)
	}
	mode := c.Blocks
	if mode == "" {
		mode = "read"
	}
	if env != "" {
		args = append(args, "--render-env", env, "--render-context", mode)
		if c.Active {
			selection, err := json.Marshal(devstack.Active())
			if err != nil {
				return nil, err
			}
			args = append(args, "--render-active", "--render-active-options", string(selection))
		}
		if c.Materialize {
			args = append(args, "--materialize")
		}
	}
	// Carry previews and the rendered output in a stdout envelope. No caller-
	// supplied filesystem path is opened by the child.
	previewReport := blockPreviewsFrom(ctx) != nil && env != "" && mode == "inspect"
	if previewReport {
		args = append(args, "--render-preview-report", "stdout")
	}
	for _, option := range options {
		args = append(args, "-D", option)
	}
	run := func() ([]byte, error) { return runKCLEvalChild(ctx, root, route[0], args, previewReport) }
	// Inside a deploy, an identical read-only evaluation is shared
	// (kcl_eval_cache.go).
	if cache := kclEvalCacheFrom(ctx); cache != nil && env != "" {
		if !kclEvalCacheable(args) {
			return cache.uncached("they may claim ports or write files", run)
		}
		return cache.eval(ctx, root, source, append([]string{route[0]}, args...), run)
	}
	return run()
}

// runKCLEvalChild runs one `forge kcl eval` child and returns its rendered
// output.
func runKCLEvalChild(ctx context.Context, root, bin string, args []string, previewReport bool) ([]byte, error) {
	cmd := newKCLEvalProcess(ctx, bin, args...)
	cmd.Dir = root
	cmd.Env = os.Environ()
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	// A cancelled native evaluation must not leave a child or an inherited
	// pipe behind. CommandContext kills this child and Run always reaps it.
	cmd.WaitDelay = time.Second
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("evaluate KCL in %s: %w\n%s", root, err, kclChildFailureOutput(stderr.Bytes(), stdout.Bytes()))
	}
	if stderr.Len() > 0 {
		_, _ = os.Stderr.Write(stderr.Bytes())
	}
	if previewReport {
		return readBlockPreviewReport(stdout.Bytes(), blockPreviewsFrom(ctx))
	}
	return stdout.Bytes(), nil
}

// blockPreviewReport is internal stdout transport, independent of the render
// format (including raw output). Output is encoded as bytes, not JSON syntax.
type blockPreviewReport struct {
	Output   []byte
	Previews []blockPreview
}

func readBlockPreviewReport(data []byte, rec *blockPreviews) ([]byte, error) {
	var report blockPreviewReport
	if err := json.Unmarshal(data, &report); err != nil {
		return nil, fmt.Errorf("parse the KCL preview report: %w", err)
	}
	for _, p := range report.Previews {
		rec.add(p.Key, p.Base)
	}
	return report.Output, nil
}

func writeBlockPreviewReport(w io.Writer, out []byte, rec *blockPreviews) error {
	return json.NewEncoder(w).Encode(blockPreviewReport{Output: out, Previews: rec.all()})
}

// kclChildFailureTailLines bounds how much of a failed child's stdout is
// quoted when it said nothing on stderr.
const kclChildFailureTailLines = 20

// kclChildFailureOutput is what a failed `forge kcl eval` child said, for the
// error that reports it. It is the child's stderr, where kcl and forge print
// the failure. When that is empty, the failure is wherever the child did
// print — the tail of its stdout — and when the child printed nothing at all
// the error says so, rather than ending at a bare "exit status 1" that reads
// as if forge dropped the reason (forge bug reports c8b7a3f6, aef6d25f).
func kclChildFailureOutput(stderr, stdout []byte) string {
	if len(bytes.TrimSpace(stderr)) > 0 {
		return string(stderr)
	}
	if out := bytes.TrimSpace(stdout); len(out) > 0 {
		lines := strings.Split(string(out), "\n")
		if len(lines) > kclChildFailureTailLines {
			lines = lines[len(lines)-kclChildFailureTailLines:]
		}
		return kclChildStdoutTailHeader + "\n" + strings.Join(lines, "\n") + "\n"
	}
	return kclChildSilentNote + "\n"
}

const (
	kclChildStdoutTailHeader = "(the KCL child printed nothing on stderr; the end of its stdout:)"
	kclChildSilentNote       = "(the KCL child printed nothing on stderr or stdout before it exited)"
)

// rec, when non-nil, records the keys an inspect render previews (the child
// side of --render-preview-report).
func armChildKCLContext(projectDir, env, mode string, materialize, active bool, rec *blockPreviews, selected string) error {
	if mode != "read" && mode != "inspect" && mode != "claim" {
		return fmt.Errorf("invalid --render-context %q: use read, inspect or claim", mode)
	}
	if materialize && mode != "claim" {
		return fmt.Errorf("--materialize requires --render-context claim")
	}
	armReadOnlyKCLContext(projectDir)
	if active {
		devstack.SetActive(devstack.Resolve(projectDir))
	}
	kclplugin.UseStackPortStore(projectDir, env, mode != "claim")
	switch mode {
	case "inspect":
		kclplugin.UseBlockAllocator(inspectBlockAllocator(projectDir, env, os.Stderr, rec))
	case "claim":
		// Reuse the launch arming path; renderToLaunch does not probe KCL,
		// so the child cannot recurse into another evaluation process.
		_, restore := activateDevStack(context.Background(), projectDir, env, renderToLaunch, claimNewBlocks)
		defer restore()
	}
	if selected != "" {
		if !active {
			return fmt.Errorf("--render-active-options requires --render-active")
		}
		var opts devstack.Options
		if err := json.Unmarshal([]byte(selected), &opts); err != nil {
			return fmt.Errorf("parse --render-active-options: %w", err)
		}
		// Claim arming above also resolves git facts. Restore the parent's
		// selection afterwards, before any KCL or allocator runs.
		devstack.SetActive(opts)
	}
	if materialize {
		armMaterializer(projectDir, env)
	}
	return nil
}
