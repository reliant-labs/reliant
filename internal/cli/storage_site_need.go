package cli

import (
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/reliant-labs/forge/internal/storage"
)

// What a static-site build writes, estimated so that the light lane refuses a
// build only when it would very likely fail. Each figure is the low end of
// what such a build takes, not a comfortable margin: the margin is the warning
// below the policy's reserve.
const (
	// siteBundleBytes is what a package.json build emits on top of the
	// project's own assets, and siteCopyBytes the slack for a site published
	// as it is: forge's release marker and runtime documents.
	siteBundleBytes = 16 << 20
	siteCopyBytes   = 1 << 20
	// siteInstallBytes is a node_modules holding a bundler, and
	// siteDownloadBytes what the package manager caches to fill it.
	siteInstallBytes  = 64 << 20
	siteDownloadBytes = 32 << 20
)

// siteBuild is one frontend a light build writes.
type siteBuild struct {
	dir       string   // the frontend's directory
	publicDir string   // its build output, relative to dir; "" when undeclared
	bundles   []string // other directories assembled into the site
}

// siteBuilds are the frontends of a rendered env, resolved against project.
func siteBuilds(project string, entities *KCLEntities) []siteBuild {
	if entities == nil {
		return nil
	}
	abs := func(path string) string {
		if filepath.IsAbs(path) {
			return path
		}
		return filepath.Join(project, path)
	}
	var sites []siteBuild
	for _, f := range entities.Frontends {
		if f.Path == "" {
			continue
		}
		s := siteBuild{dir: abs(f.Path), publicDir: f.PublicDir}
		for _, b := range f.Bundle {
			s.bundles = append(s.bundles, abs(b.Src))
		}
		sites = append(sites, s)
	}
	return sites
}

// siteNeeds is what building and publishing sites writes, and where: the
// output in each frontend's directory (a build replaces an earlier one, so
// that adds only the slack), the staging tree the output is assembled into
// under the temp dir, and, where dependencies are yet to be installed,
// node_modules and the package manager's cache.
func siteNeeds(sites []siteBuild) []storage.Need {
	var needs []storage.Need
	for _, s := range sites {
		output, built := s.outputBytes()
		local := output
		if built {
			local = s.slackBytes()
		}
		if s.needsInstall() {
			local += siteInstallBytes
			if cache, err := os.UserCacheDir(); err == nil {
				needs = append(needs, storage.Need{Path: cache, Bytes: siteDownloadBytes})
			}
		}
		needs = append(needs,
			storage.Need{Path: s.dir, Bytes: local},
			storage.Need{Path: os.TempDir(), Bytes: output})
	}
	return needs
}

// outputBytes estimates the built site: the last build's output where there is
// one (built), else the assets a build copies through as they are.
func (s siteBuild) outputBytes() (n uint64, built bool) {
	output := ""
	if s.publicDir != "" {
		output = filepath.Join(s.dir, s.publicDir)
		if filepath.IsAbs(s.publicDir) {
			output = s.publicDir
		}
	} else {
		for _, name := range []string{"out", "dist", "build"} {
			if dirExists(filepath.Join(s.dir, name)) {
				output = filepath.Join(s.dir, name)
				break
			}
		}
	}
	built = output != "" && dirExists(output)
	if built {
		// Where the output is the frontend directory itself (a folder of
		// HTML, public_dir "."), this is the site's own size.
		n = treeBytes(output)
	} else {
		n = treeBytes(filepath.Join(s.dir, "public")) + treeBytes(filepath.Join(s.dir, "static"))
	}
	for _, b := range s.bundles {
		n += treeBytes(b)
	}
	return n + s.slackBytes(), built
}

// slackBytes is what a build writes on top of the files it already has.
func (s siteBuild) slackBytes() uint64 {
	if _, err := os.Stat(filepath.Join(s.dir, "package.json")); err != nil {
		return siteCopyBytes
	}
	return siteBundleBytes
}

// needsInstall reports a frontend that declares dependencies and has no
// node_modules, its own or a workspace's above it.
func (s siteBuild) needsInstall() bool {
	raw, err := os.ReadFile(filepath.Join(s.dir, "package.json"))
	if err != nil {
		return false
	}
	var manifest struct {
		Dependencies    map[string]any `json:"dependencies"`
		DevDependencies map[string]any `json:"devDependencies"`
	}
	if json.Unmarshal(raw, &manifest) != nil || len(manifest.Dependencies)+len(manifest.DevDependencies) == 0 {
		return false
	}
	dir, err := filepath.Abs(s.dir)
	if err != nil {
		return false
	}
	// A workspace keeps node_modules at its root, a level or two up.
	for range 3 {
		if dirExists(filepath.Join(dir, "node_modules")) {
			return false
		}
		dir = filepath.Dir(dir)
	}
	return true
}

// treeBytes is the size of the files under root, without dependencies or
// hidden directories. It is an estimate: what cannot be read counts nothing.
func treeBytes(root string) uint64 {
	var n uint64
	_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if path != root && (d.Name() == "node_modules" || strings.HasPrefix(d.Name(), ".")) {
				return filepath.SkipDir
			}
			return nil
		}
		if info, err := d.Info(); err == nil && info.Mode().IsRegular() {
			n += uint64(info.Size())
		}
		return nil
	})
	return n
}
