package cli

import (
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/internal/atomicfile"
	"github.com/reliant-labs/forge/internal/buildinfo"
	"github.com/reliant-labs/forge/internal/forgedelegate"
	"github.com/reliant-labs/forge/pkg/forgepin"
)

// pinSources records which sources of the pinned forge a resolution used.
type pinSources struct {
	// probed are the binaries run for their version, built the checkouts
	// built, installed the module versions built.
	probed, built, installed []string
}

// armPinSources is armDelegation with a resolver whose every source works and
// is recorded: .tools/bin/forge reports version, and a checkout builds.
func armPinSources(t *testing.T, version string) (*handoff, *pinSources) {
	t.Helper()
	h, _ := armDelegation(t)
	t.Setenv(forgedelegate.MarkerEnv, "")
	t.Setenv(forgepin.PublishedOnlyEnv, "")
	var used pinSources
	pinDelegateResolver = func(w io.Writer) *forgedelegate.Resolver {
		return &forgedelegate.Resolver{
			Fetch: noPinRelease,
			Log:   w,
			Version: func(_ context.Context, path string) (string, error) {
				used.probed = append(used.probed, path)
				return version, nil
			},
			Same: func(want, got string) bool {
				skewed, ok := pinSkew(want, got, "")
				return ok && !skewed
			},
			Install: func(_ context.Context, pkg, gobin string) error {
				used.installed = append(used.installed, pkg)
				return atomicfile.WriteFile(filepath.Join(gobin, forgeExeName()), []byte("#!/bin/sh\n"), 0o755)
			},
			Build: func(_ context.Context, dir, out string) error {
				used.built = append(used.built, dir)
				return atomicfile.WriteFile(out, []byte("#!/bin/sh\n"), 0o755)
			},
			Slot: func(context.Context, string) (func(), error) { return func() {}, nil },
		}
	}
	return h, &used
}

// writeProjectForge puts a forge in root's .tools/bin.
func writeProjectForge(t *testing.T, root string) string {
	t.Helper()
	local := filepath.Join(root, ".tools", "bin", forgeExeName())
	if err := os.MkdirAll(filepath.Dir(local), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := atomicfile.WriteFile(local, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return local
}

// linkForgeCheckout links root to a forge checkout, a git repository, through
// a go.work use.
func linkForgeCheckout(t *testing.T, root string) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	checkout := filepath.Join(t.TempDir(), "forge")
	for path, body := range map[string]string{
		filepath.Join(checkout, "go.mod"):               "module github.com/reliant-labs/forge\n\ngo 1.26\n",
		filepath.Join(checkout, "cmd/forge", "main.go"): "package main\n\nfunc main() {}\n",
		filepath.Join(root, "go.mod"):                   "module github.com/example/demo\n\ngo 1.26\n",
		filepath.Join(root, "go.work"):                  "go 1.26\n\nuse (\n\t.\n\t" + filepath.ToSlash(checkout) + "\n)\n",
	} {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, args := range [][]string{
		{"init", "-q"},
		{"add", "."},
		{"-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-q", "-m", "init"},
	} {
		cmd := exec.Command("git", args...)
		cmd.Dir = checkout
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	t.Setenv("GOWORK", "")
	return checkout
}

// publishedOnly are the two ways to ask for a published forge: a host's call,
// and the variable it sets on the forge it runs. Each returns the path of the
// forge that would run.
var publishedOnly = map[string]func(t *testing.T, root string, h *handoff) (string, error){
	"ResolvePublished": func(_ *testing.T, root string, _ *handoff) (string, error) {
		pf, _, err := forgepin.ResolvePublished(context.Background(), root, "skill load", io.Discard)
		return pf.Path, err
	},
	"hand-off": func(t *testing.T, _ string, h *handoff) (string, error) {
		t.Setenv(forgepin.PublishedOnlyEnv, "1")
		_, err := runCheck(t, "skill", "list")
		return h.path, err
	},
}

// A published-only resolution passes over the project's .tools/bin/forge.
// Without the option that is the pinned forge.
func TestPublishedOnly_PassesOverTheProjectsToolsForge(t *testing.T) {
	skewedProject(t)
	root, _ := os.Getwd()
	local := writeProjectForge(t, root)

	_, used := armPinSources(t, skewTestPin)
	if got, ok, err := forgepin.Resolve(context.Background(), root, "skill load", io.Discard); err != nil || !ok || got.Path != local {
		t.Fatalf("Resolve = %+v, ok %v, err %v; want %s", got, ok, err, local)
	}
	if len(used.probed) == 0 {
		t.Fatal("the default resolution did not probe .tools/bin/forge: this test proves nothing")
	}

	for name, resolve := range publishedOnly {
		t.Run(name, func(t *testing.T) {
			h, used := armPinSources(t, skewTestPin)
			path, err := resolve(t, root, h)
			if err != nil || path == "" || path == local {
				t.Fatalf("path %q, err %v; want the published build", path, err)
			}
			if len(used.probed) != 0 {
				t.Errorf("ran %v", used.probed)
			}
			if want := "github.com/reliant-labs/forge/cmd/forge@" + skewTestPin; len(used.installed) != 1 || used.installed[0] != want {
				t.Errorf("installed %v, want [%s]", used.installed, want)
			}
		})
	}
}

// A published-only resolution ignores a link to a forge checkout, and the
// forge_version pin decides. Without the option the checkout is built.
func TestPublishedOnly_IgnoresALinkedCheckout(t *testing.T) {
	skewedProject(t)
	root, _ := os.Getwd()
	checkout := linkForgeCheckout(t, root)

	_, used := armPinSources(t, skewTestPin)
	if got, ok, err := forgepin.Resolve(context.Background(), root, "skill load", io.Discard); err != nil || !ok || got.Checkout == "" {
		t.Fatalf("Resolve = %+v, ok %v, err %v; want the checkout %s", got, ok, err, checkout)
	}
	if len(used.built) != 1 {
		t.Fatalf("the default resolution built %v, want the checkout: this test proves nothing", used.built)
	}

	for name, resolve := range publishedOnly {
		t.Run(name, func(t *testing.T) {
			h, used := armPinSources(t, skewTestPin)
			path, err := resolve(t, root, h)
			if err != nil || path == "" {
				t.Fatalf("path %q, err %v", path, err)
			}
			if len(used.built) != 0 || len(used.installed) != 1 {
				t.Errorf("built %v, installed %v; want the pinned version only", used.built, used.installed)
			}
		})
	}
}

// A +dirty pin names no published forge: published-only fails, even when the
// project's .tools/bin/forge reports it, and runs nothing.
func TestPublishedOnly_ADirtyPinIsAnError(t *testing.T) {
	root := dirtyPinnedProject(t)
	writeProjectForge(t, root)
	for name, resolve := range publishedOnly {
		t.Run(name, func(t *testing.T) {
			h, used := armPinSources(t, dirtySkewPin)
			path, err := resolve(t, root, h)
			if err == nil || !strings.Contains(err.Error(), "modified working tree") || path != "" {
				t.Errorf("path %q, err %v; want the +dirty refusal", path, err)
			}
			if len(used.probed)+len(used.installed)+len(used.built) != 0 {
				t.Errorf("used %+v", *used)
			}
		})
	}
}

func TestPublishedOnly_LocalBuildNeedsResolution(t *testing.T) {
	for _, build := range []buildinfo.Build{
		{Version: skewTestPin, Embedded: true, ReplacedBy: "../forge"},
		{Version: skewTestPin, Embedded: true},
	} {
		local := build.ReplacedBy == ""
		if !publishedPinNeedsResolution(skewTestPin, build, local) {
			t.Errorf("local forge %+v accepted as published", build)
		}
	}
	if publishedPinNeedsResolution(skewTestPin, buildinfo.Build{Version: skewTestPin}, false) {
		t.Error("a published build should still use the equality comparison")
	}
}

func TestPublishedOnly_BypassesLocalEqualityAndDevTagExemptions(t *testing.T) {
	for _, version := range []string{skewTestPin, "v99.0.1-0.dev+unknown", dirtySkewPin} {
		t.Run(version, func(t *testing.T) {
			skewedProject(t)
			root, _ := os.Getwd()
			pin := skewTestPin
			if version == "v99.0.1-0.dev+unknown" {
				pin = "v1.0.0"
				writeForgeYAML(t, root, "name: demo\nmodule_path: github.com/example/demo\nforge_version: "+pin+"\n")
			}
			localBuild(t, true)
			embeddedIn(t, "reliant", "v1.0.0")
			buildinfo.Set(version, "", "377b61532c0e")
			for name, resolve := range publishedOnly {
				t.Run(name, func(t *testing.T) {
					h, used := armPinSources(t, pin)
					path, err := resolve(t, root, h)
					if err != nil || path == "" || len(used.installed) != 1 {
						t.Fatalf("path %q, err %v, sources %+v; want published pin", path, err, *used)
					}
				})
			}
			t.Run("version --pinned", func(t *testing.T) {
				armPinSources(t, pin)
				t.Setenv(forgepin.PublishedOnlyEnv, "1")
				pf, err := ResolvePinnedForgePath(context.Background(), root, io.Discard)
				if err != nil || pf.Path == "" || pf.Source == PinnedSourceSelf {
					t.Fatalf("forge %+v, err %v; want published pin", pf, err)
				}
			})
		})
	}
}

func TestPublishedOnly_MatchingDirtyPinIsAnError(t *testing.T) {
	root := dirtyPinnedProject(t)
	buildinfo.Set(skewTestPin, "", "377b61532c0e")
	localBuild(t, false)
	for name, resolve := range publishedOnly {
		t.Run(name, func(t *testing.T) {
			h, used := armPinSources(t, dirtySkewPin)
			path, err := resolve(t, root, h)
			if err == nil || !strings.Contains(err.Error(), "modified working tree") || path != "" {
				t.Fatalf("path %q, err %v; want dirty refusal", path, err)
			}
			if len(used.probed)+len(used.installed)+len(used.built) != 0 {
				t.Errorf("used %+v", *used)
			}
		})
	}
	t.Run("version --pinned", func(t *testing.T) {
		_, used := armPinSources(t, dirtySkewPin)
		t.Setenv(forgepin.PublishedOnlyEnv, "1")
		_, err := ResolvePinnedForgePath(context.Background(), root, io.Discard)
		if err == nil || !strings.Contains(err.Error(), "modified working tree") {
			t.Fatalf("err %v; want dirty refusal", err)
		}
		if len(used.probed)+len(used.installed)+len(used.built) != 0 {
			t.Errorf("used %+v", *used)
		}
	})
}

// forge's own repository pins the vintage of its scaffolds, not a forge to
// run: published-only runs this forge there, like the default.
func TestPublishedOnly_ForgesOwnRepositoryRunsThisForge(t *testing.T) {
	skewedProject(t)
	root, _ := os.Getwd()
	writeForgeYAML(t, root, "name: forge\nmodule_path: "+forgeModulePathForSkew+"\nforge_version: v0.1.27\n")
	for name, resolve := range publishedOnly {
		t.Run(name, func(t *testing.T) {
			h, used := armPinSources(t, "v0.1.27")
			if path, err := resolve(t, root, h); err != nil || path != "" {
				t.Errorf("path %q, err %v; want this forge", path, err)
			}
			if len(used.probed)+len(used.installed)+len(used.built) != 0 {
				t.Errorf("used %+v", *used)
			}
		})
	}
}

// An explicit off is unset: the person's own forge keeps every source.
func TestPublishedOnly_AnExplicitOffIsUnset(t *testing.T) {
	skewedProject(t)
	root, _ := os.Getwd()
	local := writeProjectForge(t, root)
	h, _ := armPinSources(t, skewTestPin)
	t.Setenv(forgepin.PublishedOnlyEnv, "0")
	if _, err := runCheck(t, "skill", "list"); err != nil || h.path != local {
		t.Errorf("handed to %q, err %v; want %s", h.path, err, local)
	}
}
