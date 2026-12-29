package generator

import (
	"path/filepath"

	"github.com/reliant-labs/forge/internal/checksums"
)

// packageManagerFiles are the files a package manager can write in a
// directory it installs in: the manifest, each manager's lockfile, and
// pnpm-workspace.yaml, where pnpm records build approvals.
var packageManagerFiles = []string{"package.json", "package-lock.json", "pnpm-lock.yaml", "pnpm-workspace.yaml", "yarn.lock"}

// CapturePackageManagerWrites records those files in the rollback journal
// ahead of a package manager run for the frontend at feRelDir, so a failed
// generate puts them back. It covers the frontend and every directory above
// it up to the project root, because a workspace root there is where the
// install writes. Call it immediately before the run. node_modules is not
// recorded. No-op outside a generate run.
//
// The paths are built from feRelDir alone. Relating an absolute install root
// back to projectDir fails when projectDir is ".", as `forge generate` passes
// it, and a path dropped that way is one the rollback cannot restore.
func CapturePackageManagerWrites(projectDir, feRelDir string) {
	var paths []string
	for dir := filepath.Clean(feRelDir); ; dir = filepath.Dir(dir) {
		for _, name := range packageManagerFiles {
			paths = append(paths, filepath.Join(dir, name))
		}
		if dir == filepath.Dir(dir) {
			break
		}
	}
	checksums.CaptureExternalWrites(projectDir, paths...)
}
