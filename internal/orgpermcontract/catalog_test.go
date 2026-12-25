// Copyright (c) 2025 Reliant Labs

package orgpermcontract

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	fat "github.com/reliant-labs/forge/pkg/accesstoken"
)

// catalogPath is the web's catalog. It is read with os.ReadFile, in this
// process, so an edit to it re-runs this test even under -short.
var catalogPath = filepath.Join("..", "..", "frontends", "web", "src", "services", "controlPlane", "orgPermissionCatalog.json")

type webCatalog struct {
	Offered    []string            `json:"offered"`
	NotOffered map[string]string   `json:"notOffered"`
	Sensitive  []string            `json:"sensitive"`
	Levels     map[string][]string `json:"levels"`
}

func readCatalog(t *testing.T) webCatalog {
	t.Helper()
	raw, err := os.ReadFile(catalogPath)
	if err != nil {
		t.Fatalf("read the web's org permission catalog: %v", err)
	}
	var c webCatalog
	if err := json.Unmarshal(raw, &c); err != nil {
		t.Fatalf("decode %s: %v", catalogPath, err)
	}
	return c
}

// orgScopes is every org permission: what a grant row governs (control-plane
// orggrants.OrgScopes, derived the same way).
func orgScopes() map[string]fat.Class {
	out := map[string]fat.Class{}
	for _, c := range []fat.Class{fat.ClassStandard, fat.ClassSensitive} {
		for _, s := range fat.ScopesOfClass(c) {
			out[string(s)] = c
		}
	}
	return out
}

func sorted(in []string) []string {
	out := slices.Clone(in)
	slices.Sort(out)
	return out
}

func TestEveryOrgPermissionIsOfferedOrExplained(t *testing.T) {
	c := readCatalog(t)
	org := orgScopes()
	seen := map[string]string{}
	note := func(scope, where string) {
		if prev, ok := seen[scope]; ok {
			t.Errorf("%s is listed in both %s and %s; decide it once", scope, prev, where)
		}
		seen[scope] = where
		if _, ok := org[scope]; !ok {
			t.Errorf("%s (%s) is not an org permission in forge's catalog (class %q): the server refuses it", scope, where, fat.ClassOf(fat.Scope(scope)))
		}
	}
	for _, s := range c.Offered {
		note(s, "offered")
	}
	for s, why := range c.NotOffered {
		note(s, "notOffered")
		if strings.TrimSpace(why) == "" {
			t.Errorf("notOffered %s has no reason", s)
		}
	}
	for s := range org {
		if _, ok := seen[s]; !ok {
			t.Errorf("forge's org permission %s is neither offered nor notOffered in %s: decide whether people are granted it on the Permissions page", s, catalogPath)
		}
	}
}

func TestDeveloperLevelIsForgesDeveloperBundle(t *testing.T) {
	c := readCatalog(t)
	org := orgScopes()
	var want []string
	for s := range fat.ExpandBundle(fat.BundleDeveloper) {
		if _, ok := org[string(s)]; ok {
			want = append(want, string(s))
		}
	}
	if got := sorted(c.Levels["developer"]); !slices.Equal(got, sorted(want)) {
		t.Errorf("the Developer level is not the org-permission part of forge's developer bundle\n got: %v\nwant: %v", got, sorted(want))
	}
}

func TestLevelsHoldNoSensitiveScope(t *testing.T) {
	c := readCatalog(t)
	org := orgScopes()
	offered := map[string]bool{}
	for _, s := range c.Offered {
		offered[s] = true
	}
	markedSensitive := map[string]bool{}
	for _, s := range c.Sensitive {
		markedSensitive[s] = true
		if org[s] != fat.ClassSensitive {
			t.Errorf("%s is marked sensitive on the page, but forge classifies it %q", s, fat.ClassOf(fat.Scope(s)))
		}
		if !offered[s] {
			t.Errorf("%s is marked sensitive but not offered", s)
		}
	}
	if len(c.Levels) != 2 {
		t.Errorf("levels = %v, want viewer and developer (Admin and Owner are roles, not scope sets)", c.Levels)
	}
	for name, scopes := range c.Levels {
		if len(scopes) == 0 {
			t.Errorf("level %s is empty", name)
		}
		for _, s := range scopes {
			if org[s] != fat.ClassStandard {
				t.Errorf("level %s holds %s (class %q): a level holds standard scopes only", name, s, fat.ClassOf(fat.Scope(s)))
			}
			if markedSensitive[s] {
				t.Errorf("level %s holds %s, which the page marks sensitive", name, s)
			}
			if !offered[s] {
				t.Errorf("level %s holds %s, which the page does not offer", name, s)
			}
		}
	}
	developer := map[string]bool{}
	for _, s := range c.Levels["developer"] {
		developer[s] = true
	}
	for _, s := range c.Levels["viewer"] {
		if !developer[s] {
			t.Errorf("viewer holds %s, which developer does not: each level must contain the one below it", s)
		}
		if !strings.HasSuffix(s, ":read") {
			t.Errorf("viewer holds %s: Viewer is read-only", s)
		}
	}
}
