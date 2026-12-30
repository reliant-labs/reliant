package frontenddeps

import (
	"os"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"
)

// PeerMismatchOnlyWarns reports whether the install of the frontend at dir
// still goes ahead when a direct dependency is not at the version a peer asks
// for. yarn and pnpm warn; npm refuses (ERESOLVE), and so does pnpm with
// strictPeerDependencies. It reads the files a project commits, looking no
// higher than stopAt, so every machine gets the same answer.
func PeerMismatchOnlyWarns(dir, stopAt string) bool {
	runner := PackageManager(dir, "")
	// A workspace member's lockfile is at the workspace root.
	if lock, ok := FindLock(dir, stopAt); ok && !sameDir(lock.Dir, dir) {
		runner = lock.Runner
	}
	switch runner {
	case "yarn":
		return true
	case "pnpm":
		return !pnpmStrictPeers(dir, stopAt)
	}
	return false
}

// pnpmStrictPeers reads policy at the install's nearest workspace root (or
// the install directory when there is no workspace). Configuration outside
// that scope does not apply. Workspace YAML takes precedence over .npmrc.
func pnpmStrictPeers(dir, stopAt string) bool {
	d, err := filepath.Abs(dir)
	if err != nil {
		return false
	}
	stop, err := filepath.Abs(stopAt)
	if err != nil {
		return false
	}
	install := d
	// Forge can explicitly install through its dev bridge instead of the
	// frontend's own workspace. Do not read a bridge outside stopAt.
	if root := PnpmInstallRoot(d); root != d {
		if rel, err := filepath.Rel(stop, root); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			d = root
			install = root
		}
	}
	root := install
	for {
		if fileExists(filepath.Join(d, "pnpm-workspace.yaml")) {
			root = d
			break
		}
		parent := filepath.Dir(d)
		if d == stop || parent == d {
			break
		}
		d = parent
	}
	if body, err := os.ReadFile(filepath.Join(root, "pnpm-workspace.yaml")); err == nil {
		var ws struct {
			Strict *bool `yaml:"strictPeerDependencies"`
		}
		if yaml.Unmarshal(body, &ws) == nil && ws.Strict != nil {
			return *ws.Strict
		}
	}
	strict := false
	if body, err := os.ReadFile(filepath.Join(root, ".npmrc")); err == nil {
		for _, line := range strings.Split(string(body), "\n") {
			key, value, _ := strings.Cut(line, "=")
			if strings.TrimSpace(key) == "strict-peer-dependencies" {
				strict = strings.TrimSpace(value) == "true"
			}
		}
	}
	return strict
}
