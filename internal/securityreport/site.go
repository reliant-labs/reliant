package securityreport

import (
	"bytes"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// siteScriptExts are published files that are code; siteMarkupExts are pages
// that can carry it inline or load it from another site.
var (
	siteScriptExts = map[string]bool{".js": true, ".mjs": true, ".cjs": true, ".wasm": true}
	siteMarkupExts = map[string]bool{".html": true, ".htm": true, ".xhtml": true, ".svg": true}
)

// siteLockfiles are the JavaScript lockfiles syft lists packages from.
var siteLockfiles = []string{"package-lock.json", "pnpm-lock.yaml", "yarn.lock"}

// UnlistedSiteCode is what syft's directory scan of a published site (tree)
// does not list. manifests are the files that name packages and have no
// lockfile beside them or above (up to tree): syft reads none of them and
// says nothing, so an SBOM of that tree would hide packages known to be
// there. note is for the scripts, which no scan can name the libraries of:
// "" when the site has none. Paths are relative to tree.
func UnlistedSiteCode(tree string) (manifests []string, note string, err error) {
	var scripts []string
	err = filepath.WalkDir(tree, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, err := filepath.Rel(tree, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		switch strings.ToLower(d.Name()) {
		case "package.json":
			if !siteLockAbove(tree, filepath.Dir(path)) {
				manifests = append(manifests, rel)
			}
			return nil
		case "bower.json", "npm-shrinkwrap.json":
			manifests = append(manifests, rel)
			return nil
		}
		ext := strings.ToLower(filepath.Ext(path))
		if siteScriptExts[ext] {
			scripts = append(scripts, rel)
			return nil
		}
		if !siteMarkupExts[ext] {
			return nil
		}
		raw, err := os.ReadFile(path) //nolint:gosec // the site forge publishes
		if err != nil {
			return err
		}
		if bytes.Contains(bytes.ToLower(raw), []byte("<script")) {
			scripts = append(scripts, rel)
		}
		return nil
	})
	if err != nil {
		return nil, "", err
	}
	sort.Strings(manifests)
	sort.Strings(scripts)
	if len(scripts) > 0 {
		note = fmt.Sprintf("%d published file(s) (%s) are or contain scripts, and this SBOM lists only what a lockfile names: "+
			"a library copied into them, or loaded by them from another site, is not in it, "+
			"so its vulnerabilities and licenses were NOT scanned", len(scripts), exampleFiles(scripts))
	}
	return manifests, note, nil
}

// siteLockAbove reports a lockfile syft reads in dir or an ancestor of it, up
// to root.
func siteLockAbove(root, dir string) bool {
	for {
		for _, name := range siteLockfiles {
			if _, err := os.Stat(filepath.Join(dir, name)); err == nil {
				return true
			}
		}
		parent := filepath.Dir(dir)
		if dir == root || parent == dir {
			return false
		}
		dir = parent
	}
}
