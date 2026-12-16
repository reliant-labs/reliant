package securityreport

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// Deno imports a package by its specifier in the source (`npm:pkg@1.2.3`,
// `jsr:@std/http`, an https URL), and the only manifest that lists what those
// resolve to is deno.lock. syft reads a deno.lock; with none, a tree of Deno
// code (Supabase Edge Functions) has packages no SBOM describes, and a scan
// that judged only the SBOM would pass it without saying so.

// denoSpecifierImport is a static or dynamic import (or export … from) of an
// npm:, jsr: or http(s) specifier.
var denoSpecifierImport = regexp.MustCompile(`(?:\bfrom|\bimport)\s*\(?\s*["']((?:npm:|jsr:|https?://)[^"']+)["']`)

// denoSourceExts are the files a Deno program imports from.
var denoSourceExts = map[string]bool{".ts": true, ".tsx": true, ".mts": true, ".js": true, ".jsx": true, ".mjs": true}

// denoSkipDirs are not the tree's own source.
var denoSkipDirs = map[string]bool{"node_modules": true, ".git": true, ".forge": true, "vendor": true}

// maxDenoSourceBytes bounds what is read of one file: a bundle that large is
// build output, not an entry point.
const maxDenoSourceBytes = 2 << 20

// UnlockedDenoImports is the note for source under root that imports
// npm:/jsr:/https specifiers with no deno.lock in its directory or above it
// (up to root): those packages are in no SBOM, so nothing judged them. ""
// when there is none.
func UnlockedDenoImports(root string) string {
	var files []string
	specifiers := map[string]bool{}
	_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			if d != nil && d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			if path != root && denoSkipDirs[d.Name()] {
				return filepath.SkipDir
			}
			return nil
		}
		if !denoSourceExts[filepath.Ext(path)] {
			return nil
		}
		if info, err := d.Info(); err != nil || info.Size() > maxDenoSourceBytes {
			return nil
		}
		raw, err := os.ReadFile(path) //nolint:gosec // the scanned tree's own source
		if err != nil {
			return nil
		}
		matches := denoSpecifierImport.FindAllSubmatch(raw, -1)
		if len(matches) == 0 || denoLockAbove(root, filepath.Dir(path)) {
			return nil
		}
		rel, _ := filepath.Rel(root, path)
		files = append(files, filepath.ToSlash(rel))
		for _, m := range matches {
			specifiers[string(m[1])] = true
		}
		return nil
	})
	if len(files) == 0 {
		return ""
	}
	sort.Strings(files)
	return fmt.Sprintf("%d Deno source file(s) (%s) import %d package specifier(s) (npm:, jsr: or https) with no deno.lock in their directory or above: "+
		"no SBOM lists those packages, so their vulnerabilities and licenses were NOT scanned. "+
		"Fix: add a deno.json beside them and run `deno cache <each entry point>` (Deno writes deno.lock next to deno.json); commit the deno.lock",
		len(files), exampleFiles(files), len(specifiers))
}

// denoLockAbove reports a deno.lock in dir or an ancestor of it, up to root.
func denoLockAbove(root, dir string) bool {
	for {
		if _, err := os.Stat(filepath.Join(dir, "deno.lock")); err == nil {
			return true
		}
		if dir == root || !strings.HasPrefix(dir, root) {
			return false
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return false
		}
		dir = parent
	}
}

// exampleFiles names the first few files and counts the rest.
func exampleFiles(files []string) string {
	const shown = 3
	if len(files) <= shown {
		return strings.Join(files, ", ")
	}
	return strings.Join(files[:shown], ", ") + fmt.Sprintf(", and %d more", len(files)-shown)
}
