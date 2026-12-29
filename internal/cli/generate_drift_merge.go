// Tier-1 drift while git is in the middle of a merge, cherry-pick or rebase.
//
// Two branches that both regenerated conflict in the generated files, and
// however the conflict is resolved the file matches no forge:hash. The
// fresh-render check (generate_drift_rescue.go) can only say so after every
// emitter has run, which on a large project is minutes, all of it then rolled
// back. Mid-merge git still has both sides, so the guard asks them first:
//
//   - every side's copy is forge's own render, and the file on disk exactly
//     matches git's merge of the index stages: this side's copy goes back,
//     as the merge driver does with a generated file it cannot merge, and
//     the run renders it afresh.
//   - a side was edited by hand: the run would end in a refusal, so it is
//     refused here. Any ambiguous resolution goes to the fresh-render check.
//   - a side cannot be read or carries no record: nothing is known, and the
//     fresh render decides as it does outside a merge.
package cli

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/reliant-labs/forge/internal/atomicfile"
	"github.com/reliant-labs/forge/internal/checksums"
)

// mergeOtherSide is the ref git keeps for the commit being merged in.
var mergeOtherSide = map[string]string{
	"merge":       "MERGE_HEAD",
	"cherry-pick": "CHERRY_PICK_HEAD",
	"rebase":      "REBASE_HEAD",
}

// settleMergeDrift takes the drift found while git is mid-operation and
// returns what is left for the fresh-render check. The error, when a person's
// edit is among it, is an errMidMergeTier1Drift; nothing has been written then.
func settleMergeDrift(ctx *pipelineContext, drift []checksums.Tier1DriftEntry) ([]checksums.Tier1DriftEntry, error) {
	state := gitOperationInProgress(ctx.AbsPath)
	other, ok := mergeOtherSide[state]
	if !ok {
		return drift, nil
	}
	type restore struct {
		path string
		ours []byte
	}
	var restores []restore
	var undecided []checksums.Tier1DriftEntry
	var edited []string
	for _, d := range drift {
		ours, why, known := judgeMergedFile(ctx.AbsPath, d.Path, other)
		switch {
		case !known:
			undecided = append(undecided, d)
		case why != "":
			edited = append(edited, fmt.Sprintf("%s (%s)", d.Path, why))
		default:
			restores = append(restores, restore{d.Path, ours})
		}
	}
	if len(edited) > 0 {
		return nil, mergedHandEditError(state, edited)
	}
	for _, r := range restores {
		if err := checksums.RestoreRender(ctx.AbsPath, r.path, r.ours, ctx.Checksums); err != nil {
			return nil, fmt.Errorf("regenerate %s after the %s: %w", r.path, state, err)
		}
	}
	if len(restores) > 0 {
		fmt.Printf("♻️  mid-%s: %d generated file(s) differ only by forge's own renders on the two sides; this run renders them afresh:\n", state, len(restores))
		for _, r := range restores {
			fmt.Printf("   ✓ %s\n", r.path)
		}
	}
	return undecided, nil
}

// judgeMergedFile compares relPath on disk with its copy on both sides of the
// operation. known is false when a side cannot tell; otherwise why names the
// person's edit, and is empty when there is none, with ours the copy to go
// back to.
func judgeMergedFile(root, relPath, other string) (ours []byte, why string, known bool) {
	var sides [][]byte
	for _, ref := range []string{"HEAD", other} {
		content, ok := committedFile(root, ref, relPath)
		if !ok {
			return nil, "", false
		}
		record, _ := committedFile(root, ref, checksums.HashCertPath(relPath))
		switch checksums.ClassifyCommitted(root, relPath, content, record) {
		case checksums.Pristine:
		case checksums.Modified:
			return nil, "edited by hand in " + ref, true
		default:
			return nil, "", false
		}
		if ours == nil {
			ours = content
		}
		sides = append(sides, content)
	}
	onDisk, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(relPath)))
	if err != nil || !matchesIndexMerge(root, relPath, sides, onDisk) {
		// Deletions, ordering and whitespace can all be hand edits even when
		// every remaining line occurs on a side. Let side-render adjudication
		// decide rather than replacing an ambiguous resolution.
		return nil, "", false
	}
	return ours, "", true
}

// matchesIndexMerge requires the complete byte sequence git would produce,
// not just membership in the sides' lines. The unmerged index supplies the
// actual ancestor (also for cherry-pick/rebase), including diff3's base region.
// Missing stages, custom merge drivers and resolved/staged files fall back to
// fresh-render adjudication. Only conflict labels are immaterial.
func matchesIndexMerge(root, relPath string, sides [][]byte, onDisk []byte) bool {
	dir, err := os.MkdirTemp("", "forge-merge-")
	if err != nil {
		return false
	}
	defer func() { _ = os.RemoveAll(dir) }()
	var paths []string
	for i, stage := range []string{":2", ":1", ":3"} {
		content, ok := committedFile(root, stage, relPath)
		if !ok || (i == 0 && !bytes.Equal(content, sides[0])) || (i == 2 && !bytes.Equal(content, sides[1])) {
			return false
		}
		path := filepath.Join(dir, fmt.Sprint(i))
		if err := atomicfile.WriteFile(path, content, 0o600); err != nil {
			return false
		}
		paths = append(paths, path)
	}
	for _, style := range []string{"merge", "diff3", "zdiff3"} {
		args := []string{"-c", "merge.conflictStyle=merge", "merge-file", "-p"}
		if style != "merge" {
			args = append(args, "--"+style)
		}
		cmd := exec.Command("git", append(args, paths...)...)
		cmd.Dir = root
		merged, err := cmd.Output()
		if err != nil {
			if exit, ok := err.(*exec.ExitError); !ok || exit.ExitCode() < 1 || exit.ExitCode() > 127 {
				continue
			}
		}
		if bytes.Equal(withoutConflictLabels(merged), withoutConflictLabels(onDisk)) {
			return true
		}
	}
	return false
}

func withoutConflictLabels(content []byte) []byte {
	lines := bytes.Split(content, []byte("\n"))
	for i, line := range lines {
		for _, marker := range []string{"<<<<<<<", "|||||||", ">>>>>>>"} {
			if bytes.HasPrefix(line, []byte(marker+" ")) {
				lines[i] = []byte(marker)
				break
			}
		}
	}
	return bytes.Join(lines, []byte("\n"))
}

// committedFile reads relPath, relative to root, as committed in ref.
func committedFile(root, ref, relPath string) ([]byte, bool) {
	cmd := exec.Command("git", "show", ref+":./"+filepath.ToSlash(relPath))
	cmd.Dir = root
	out, err := cmd.Output()
	return out, err == nil
}

func mergedHandEditError(state string, edited []string) error {
	var b strings.Builder
	fmt.Fprintf(&b, "git is mid-%s, and %d generated file(s) hold a hand edit: %s. Nothing was generated.\n\n", state, len(edited), strings.Join(edited, ", "))
	fmt.Fprintf(&b, "Either:\n")
	fmt.Fprintf(&b, "  1. Drop the edits: `forge generate --force` renders exactly these files afresh.\n")
	fmt.Fprintf(&b, "  2. Keep one: move it to the file's extension point (`forge generate --explain-drift` shows each edit and names it), then run option 1.\n")
	return errMidMergeTier1Drift{state: state, msg: b.String()}
}
