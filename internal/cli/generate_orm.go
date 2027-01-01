package cli

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/reliant-labs/forge/internal/atomicfile"
	"github.com/reliant-labs/forge/internal/codegen"
	"github.com/reliant-labs/forge/internal/config"
)

// runDescriptorGenerate runs buf generate with the protoc-gen-forge plugin
// (mode=descriptor) to extract service and config data from all proto files
// into the descriptor directory, gen/forge_descriptor/ (one file per proto;
// codegen.WriteDescriptor). Progress goes to out: stdout under `forge
// generate`, stderr when a reader extracts on demand (buildDescriptorOnDemand),
// so a command's own stdout (`--json`) stays clean. buf's own diagnostics go to
// errOut.
//
// Every run stages in a private temporary directory, with a private buf
// template, so concurrent extractions — two on-demand readers, or a reader
// beside `forge generate` — never see each other's fragments.
//
// This is the `forge generate` form: it also refreshes a stale vendored
// annotation proto (ensureVendoredProtos). A reader uses
// extractDescriptorOnDemand, which leaves the project's copy alone.
func runDescriptorGenerate(projectDir string, out, errOut io.Writer) error {
	_, err := runDescriptorExtract(projectDir, out, errOut, true)
	return err
}

// runDescriptorExtract is runDescriptorGenerate with the stale-copy behaviour
// chosen by refreshStale; it returns the stale vendored copies it left in
// place (ensureVendoredProtosMode).
func runDescriptorExtract(projectDir string, out, errOut io.Writer, refreshStale bool) ([]string, error) {
	// Collect every proto/<sub>/ that contains .proto files. This includes
	// the canonical {services,api,db,config} dirs plus any scaffolded
	// proto trees (e.g. proto/audit/). Without
	// the broader walk, those services are invisible to the descriptor
	// and downstream codegen (frontend hooks, mocks, etc).
	protoPaths := discoverProtoSubdirs(projectDir)

	if len(protoPaths) == 0 {
		return nil, nil // Nothing to extract
	}

	// Vendor forge/v1/forge.proto and buf/validate/validate.proto if any
	// proto imports them, so the descriptor buf run resolves the forge
	// annotations and buf.validate rules the extractor reads (config
	// options, fieldConstraintsFromDescriptor). This is the first buf run of
	// a generate, so it is where an adopted project's first config proto
	// gets its forge.proto.
	leftStale, err := ensureVendoredProtosMode(projectDir, out, refreshStale)
	if err != nil {
		return nil, fmt.Errorf("vendor annotation protos: %w", err)
	}

	// A staging dir an older forge left inside gen/.
	_ = os.RemoveAll(filepath.Join(projectDir, "gen", descriptorStageDir))

	_, _ = fmt.Fprintln(out, "🔨 Running protoc-gen-forge (mode=descriptor) to extract proto metadata...")

	work, err := stageDescriptorFragments(projectDir, projectDir, protoPaths, false, out, errOut)
	if err != nil {
		return leftStale, err
	}
	defer func() { _ = os.RemoveAll(work) }()

	// Each plugin process staged one fragment per proto; write them out as
	// gen/forge_descriptor/ now that buf has finished. This step is what
	// makes parallel buf-plugin invocations safe — one process writes.
	if err := MergeDescriptorFragments(work, projectDir); err != nil {
		return leftStale, fmt.Errorf("merge descriptor fragments: %w", err)
	}

	_, _ = fmt.Fprintln(out, "  ✅ "+codegen.DescriptorDir+"/ generated")
	return leftStale, nil
}

// stageDescriptorFragments runs `buf generate` in bufDir — a buf workspace or
// module root, whose own buf.yaml governs the run — with protoc-gen-forge in
// descriptor mode over paths (nil: every proto buf finds there), staging one
// fragment per proto in a private temporary directory it returns. The caller
// removes that directory. Pinned tools are resolved for projectDir.
//
// foreign marks a module this project does not author: its protos need not
// declare a go_package (the Go plugin harness refuses a file without one), so
// buf's managed mode supplies a placeholder. The descriptor records no Go
// import path, so the placeholder reaches nothing. The project's own run
// keeps its protos' go_package as written.
//
// It is the half of descriptor extraction that writes nothing in the
// project: runDescriptorGenerate merges the fragments into
// gen/forge_descriptor/, and extractImportedServices (the hooks of an
// imported proto module) reads them in memory, so another repository's
// services never reach the project's own descriptor.
func stageDescriptorFragments(bufDir, projectDir string, paths []string, foreign bool, out, errOut io.Writer) (string, error) {
	forgeCmd, err := forgeExecCommand()
	if err != nil {
		return "", fmt.Errorf("resolve forge binary: %w", err)
	}

	pluginArgs := slices.Concat(forgeCmd, []string{"protoc-gen-forge"})
	quoted := make([]string, len(pluginArgs))
	for i, a := range pluginArgs {
		quoted[i] = fmt.Sprintf("%q", a)
	}
	pluginCmd := "[" + strings.Join(quoted, ", ") + "]"

	work, err := os.MkdirTemp("", "forge-descriptor-")
	if err != nil {
		return "", fmt.Errorf("descriptor staging dir: %w", err)
	}
	fail := func(err error) (string, error) {
		_ = os.RemoveAll(work)
		return "", err
	}
	descConfig := descriptorBufTemplate(pluginCmd, filepath.Join(work, "out"), work)
	if foreign {
		descConfig += foreignGoPackageManaged
	}
	template := filepath.Join(work, "buf.gen.descriptor.yaml")
	if err := atomicfile.WriteFile(template, []byte(descConfig), 0o644); err != nil {
		return fail(fmt.Errorf("failed to write descriptor buf config: %w", err))
	}

	args := bufGenerateArgs("--template", template)
	for _, p := range paths {
		args = append(args, "--path", p)
	}

	cmd := exec.Command("buf", args...)
	cmd.Dir = bufDir
	if err := withPinnedTools(cmd, projectDir); err != nil {
		return fail(err)
	}
	cmd.Stdout = out
	cmd.Stderr = errOut

	if err := cmd.Run(); err != nil {
		return fail(fmt.Errorf("descriptor generation failed: %w", err))
	}

	// Post-condition: proto files exist, so the plugin must have run, and
	// every plugin invocation creates the staging dir even when it stages
	// nothing. A missing one means the self-invoked plugin silently never
	// executed — fail loudly instead of letting downstream codegen quietly
	// emit nothing.
	if _, err := os.Stat(filepath.Join(work, descriptorStageDir)); err != nil {
		return fail(fmt.Errorf("buf generate reported success but protoc-gen-forge (invoked as %s) did not run: no descriptor fragments were staged", pluginCmd))
	}
	return work, nil
}

// descriptorBufTemplate is the throwaway buf.gen.descriptor.yaml that runs
// protoc-gen-forge (pluginCmd, a YAML flow list) in descriptor mode, staging
// fragments under descriptorOut. `strategy: all` makes it one protoc-gen-forge
// process — a whole forge binary — instead of one per proto directory, all at
// once; fragments are per proto file, so the descriptor is the same either
// way. See bufStrategyAllComment.
func descriptorBufTemplate(pluginCmd, out, descriptorOut string) string {
	return fmt.Sprintf(`version: v2
plugins:
  - local: %s
    out: %s
    strategy: all
    opt:
      - mode=descriptor
      - descriptor_out=%s
`, pluginCmd, out, descriptorOut)
}

// foreignGoPackageManaged is appended to the descriptor template for a module
// the project does not author (stageDescriptorFragments' foreign).
const foreignGoPackageManaged = `managed:
  enabled: true
  override:
    - file_option: go_package_prefix
      value: forge.invalid/imported
`

// buildDescriptorOnDemand is the extractor codegen.LoadDescriptor runs when a
// reader finds the descriptor missing or stale (registered by Execute).
func buildDescriptorOnDemand(projectDir string) error {
	return buildDescriptorOnDemandWithQuiet(projectDir, false)
}

func buildDescriptorOnDemandWithQuiet(projectDir string, quiet bool) error {
	return refreshDescriptor(projectDir, quiet, os.Stderr, extractDescriptorOnDemand)
}

// extractDescriptorOnDemand is the extraction a reader runs. It compiles
// against the project's vendored annotation protos as they are — vendoring a
// missing one, but never rewriting a stale one in a tracked file, which would
// turn a dry run (`forge project upgrade --check`) into a modified tree.
//
// If extraction fails while a stale copy was left in place, return the original
// diagnostics and ask the user to run `forge generate`. Even a failed read must
// leave stale project sources unchanged.
func extractDescriptorOnDemand(projectDir string, out, errOut io.Writer) error {
	return extractOnDemand(projectDir, out, errOut, runDescriptorExtract)
}

func extractOnDemand(projectDir string, out, errOut io.Writer, extract func(dir string, out, errOut io.Writer, refreshStale bool) ([]string, error)) error {
	leftStale, err := extract(projectDir, out, errOut, false)
	if err != nil && len(leftStale) > 0 {
		return fmt.Errorf("%w; run `forge generate` to refresh stale vendored protos", err)
	}
	return err
}

// refreshDescriptor buffers diagnostics only for this invocation's quiet
// extraction, and replays them on failure.
func refreshDescriptor(projectDir string, quiet bool, stderr io.Writer, extractDescriptor func(string, io.Writer, io.Writer) error) error {
	if !quiet {
		return extractDescriptor(projectDir, stderr, stderr)
	}
	// One writer for both streams: exec.Cmd then calls Write from one
	// goroutine at a time, so the buffer needs no lock.
	var held bytes.Buffer
	err := extractDescriptor(projectDir, &held, &held)
	if err != nil {
		_, _ = stderr.Write(held.Bytes())
	}
	return err
}

func hasProtoFilesInDir(root string) (bool, error) {
	if !dirExists(root) {
		return false, nil
	}

	hasProtoFiles := false
	err := filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.IsDir() {
			return nil
		}
		if filepath.Ext(path) == ".proto" {
			hasProtoFiles = true
			return filepath.SkipAll
		}
		return nil
	})
	if err != nil && err != filepath.SkipAll {
		return false, err
	}
	return hasProtoFiles, nil
}

// hasSQLMigrations returns true if db/migrations/ contains at least one .sql file.
func hasSQLMigrations(projectDir string) bool {
	migDir := config.MigrationsPathIn(projectDir)
	entries, err := os.ReadDir(migDir)
	if err != nil {
		return false
	}
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".sql") {
			return true
		}
	}
	return false
}
