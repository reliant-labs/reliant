package architecture

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"gopkg.in/yaml.v3"
)

type dependabotPolicy struct {
	Version int                `yaml:"version"`
	Updates []dependabotUpdate `yaml:"updates"`
}

type dependabotUpdate struct {
	Ecosystem   string   `yaml:"package-ecosystem"`
	Directory   string   `yaml:"directory"`
	Directories []string `yaml:"directories"`
	Schedule    struct {
		Interval string `yaml:"interval"`
	} `yaml:"schedule"`
	Limit  int                        `yaml:"open-pull-requests-limit"`
	Groups map[string]dependabotGroup `yaml:"groups"`
	Ignore []dependabotIgnore         `yaml:"ignore"`
}

type dependabotGroup struct {
	Patterns []string `yaml:"patterns"`
	Types    []string `yaml:"update-types"`
}

type dependabotIgnore struct {
	Name  string   `yaml:"dependency-name"`
	Types []string `yaml:"update-types"`
}

// Keep hand-maintained, generated-code and privileged-action pins out of the
// automated lane. In particular, Stripe must move with billing review, not as
// a side effect of an otherwise ordinary frontend dependency update.
var dependabotEntries = []struct {
	ecosystem   string
	directory   string
	directories []string
	group       string
	pins        []string
}{
	{"gomod", "", []string{"/", "/sdk/go"}, "go-minor-patch", []string{
		"github.com/reliant-labs/*", "google.golang.org/protobuf", "github.com/bufbuild/buf",
	}},
	{"npm", "", []string{"/frontends/web", "/electron"}, "npm-minor-patch", []string{
		"@reliantlabs/*", "rrweb", "@rrweb/*", "@hyperdx/*", "@bufbuild/protobuf",
		"@bufbuild/protoc-gen-es", "@playwright/test", "playwright", "@stripe/*",
		"@supabase/*", "@monaco-editor/loader", "@typescript/native-preview",
		"@fontsource-variable/*", "electron-builder",
	}},
	{"npm", "/frontends/mobile", nil, "mobile-minor-patch", []string{
		"expo", "expo-*", "@expo/*", "babel-preset-expo", "jest-expo", "eslint-config-expo",
		"react", "react-dom", "react-test-renderer", "@types/react", "@types/react-test-renderer",
		"react-native", "react-native-*", "@react-native/*", "typescript", "@bufbuild/*",
		"@reliantlabs/*", "prettier",
	}},
	{"github-actions", "", []string{"/", "/.github/actions/*"}, "actions-minor-patch", []string{
		"actions/*", "docker/*", "google-github-actions/*", "pnpm/action-setup",
	}},
}

func readDependabotPolicy(t *testing.T) dependabotPolicy {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(root(t), ".github", "dependabot.yml"))
	if err != nil {
		t.Fatal(err)
	}
	var policy dependabotPolicy
	if err := yaml.Unmarshal(data, &policy); err != nil {
		t.Fatal(err)
	}
	return policy
}

func validateDependabotPolicy(policy dependabotPolicy) error {
	if policy.Version != 2 || len(policy.Updates) != len(dependabotEntries) {
		return fmt.Errorf("want version 2 and exactly four update entries")
	}
	for i, want := range dependabotEntries {
		u := policy.Updates[i]
		if u.Ecosystem != want.ecosystem || u.Directory != want.directory || !reflect.DeepEqual(u.Directories, want.directories) {
			return fmt.Errorf("entry %d: ecosystem/workspace discovery changed", i)
		}
		if u.Schedule.Interval != "monthly" || u.Limit != 1 {
			return fmt.Errorf("entry %d: want monthly schedule and one open PR", i)
		}
		group, ok := u.Groups[want.group]
		if !ok || len(u.Groups) != 1 || !reflect.DeepEqual(group.Patterns, []string{"*"}) || !reflect.DeepEqual(group.Types, []string{"minor", "patch"}) {
			return fmt.Errorf("entry %d: want one all-dependency minor/patch group", i)
		}
		ignores := make(map[string][]string)
		for _, ignore := range u.Ignore {
			if _, exists := ignores[ignore.Name]; exists {
				return fmt.Errorf("entry %d: duplicate ignore %q", i, ignore.Name)
			}
			ignores[ignore.Name] = ignore.Types
		}
		if !reflect.DeepEqual(ignores["*"], []string{"version-update:semver-major"}) {
			return fmt.Errorf("entry %d: majors must be denied for every dependency", i)
		}
		for _, pin := range want.pins {
			types, ok := ignores[pin]
			if !ok || len(types) != 0 {
				return fmt.Errorf("entry %d: %s must be excluded for all update types", i, pin)
			}
		}
		if i == 1 && !reflect.DeepEqual(ignores["typescript"], []string{"version-update:semver-minor"}) {
			return fmt.Errorf("web TypeScript must retain its minor-version hold")
		}
	}
	return nil
}

func TestDependabotPolicy(t *testing.T) {
	if err := validateDependabotPolicy(readDependabotPolicy(t)); err != nil {
		t.Fatal(err)
	}
}

// Mutate a fresh parse each time, proving the guard rejects loss (or narrowing)
// of every protection, not just the Stripe example that prompted this test.
func TestDependabotPolicyRejectsMutations(t *testing.T) {
	check := func(name string, mutate func(*dependabotPolicy)) {
		t.Helper()
		t.Run(name, func(t *testing.T) {
			policy := readDependabotPolicy(t)
			mutate(&policy)
			if err := validateDependabotPolicy(policy); err == nil {
				t.Fatal("accepted an unsafe Dependabot policy")
			}
		})
	}
	check("version", func(p *dependabotPolicy) { p.Version = 1 })
	check("missing-entry", func(p *dependabotPolicy) { p.Updates = p.Updates[:3] })
	check("extra-entry", func(p *dependabotPolicy) { p.Updates = append(p.Updates, p.Updates[0]) })
	for i, entry := range dependabotEntries {
		check(entry.group+"/discovery", func(p *dependabotPolicy) { p.Updates[i].Directory = "/wrong" })
		check(entry.group+"/schedule", func(p *dependabotPolicy) { p.Updates[i].Schedule.Interval = "daily" })
		check(entry.group+"/limit", func(p *dependabotPolicy) { p.Updates[i].Limit = 5 })
		check(entry.group+"/missing-group", func(p *dependabotPolicy) { delete(p.Updates[i].Groups, entry.group) })
		check(entry.group+"/group-pattern", func(p *dependabotPolicy) {
			g := p.Updates[i].Groups[entry.group]
			g.Patterns = []string{"only-one-dependency"}
			p.Updates[i].Groups[entry.group] = g
		})
		check(entry.group+"/group-major", func(p *dependabotPolicy) {
			g := p.Updates[i].Groups[entry.group]
			g.Types = append(g.Types, "major")
			p.Updates[i].Groups[entry.group] = g
		})
		for _, ignore := range readDependabotPolicy(t).Updates[i].Ignore {
			check(entry.group+"/remove/"+ignore.Name, func(p *dependabotPolicy) {
				for j, item := range p.Updates[i].Ignore {
					if item.Name == ignore.Name {
						p.Updates[i].Ignore = append(p.Updates[i].Ignore[:j], p.Updates[i].Ignore[j+1:]...)
						return
					}
				}
			})
			check(entry.group+"/narrow/"+ignore.Name, func(p *dependabotPolicy) {
				for j, item := range p.Updates[i].Ignore {
					if item.Name == ignore.Name {
						p.Updates[i].Ignore[j].Types = []string{"version-update:semver-patch"}
						return
					}
				}
			})
		}
	}
}
