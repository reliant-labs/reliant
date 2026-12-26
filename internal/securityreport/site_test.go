package securityreport

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestUnlistedSiteCode(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name      string
		files     map[string]string
		manifests []string
		noted     []string // files the note names; nil means no note
	}{
		{"a page with no script", map[string]string{"index.html": "<h1>hi</h1>", "style.css": "h1{}"}, nil, nil},
		{"a copied library", map[string]string{"index.html": "<h1>hi</h1>", "vendor/jquery.min.js": "/*! jQuery v1.8.0 */"}, nil, []string{"vendor/jquery.min.js"}},
		{"an inline script", map[string]string{"index.html": "<SCRIPT>go()</SCRIPT>"}, nil, []string{"index.html"}},
		{"a script from another site", map[string]string{"a.htm": `<script src="https://cdn.example.com/x.js"></script>`}, nil, []string{"a.htm"}},
		{"a manifest with no lockfile", map[string]string{"vendor/lib/package.json": "{}"}, []string{"vendor/lib/package.json"}, nil},
		{"a lockfile beside the manifest", map[string]string{"app/package.json": "{}", "app/yarn.lock": ""}, nil, nil},
		{"a lockfile above the manifest", map[string]string{"app/web/package.json": "{}", "app/pnpm-lock.yaml": ""}, nil, nil},
		{"a lockfile in a sibling", map[string]string{"a/package.json": "{}", "b/package-lock.json": "{}"}, []string{"a/package.json"}, nil},
		{"manifests syft never lists", map[string]string{"bower.json": "{}", "x/npm-shrinkwrap.json": "{}"}, []string{"bower.json", "x/npm-shrinkwrap.json"}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			for rel, body := range tc.files {
				p := filepath.Join(root, filepath.FromSlash(rel))
				if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			manifests, note, err := UnlistedSiteCode(root)
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(manifests, tc.manifests) {
				t.Errorf("manifests %q, want %q", manifests, tc.manifests)
			}
			if (note != "") != (len(tc.noted) > 0) {
				t.Fatalf("note %q, want one naming %q", note, tc.noted)
			}
			for _, f := range tc.noted {
				if !strings.Contains(note, f) || !strings.Contains(note, "NOT scanned") {
					t.Errorf("note %q does not say %s was not scanned", note, f)
				}
			}
		})
	}
}
