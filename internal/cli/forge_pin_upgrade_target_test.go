package cli

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/internal/atomicfile"
	"github.com/reliant-labs/forge/internal/buildinfo"
	"github.com/reliant-labs/forge/internal/forgedelegate"
)

func TestUpgrade_ExplicitTargetPreservesBuildMetadata(t *testing.T) {
	skewedProject(t)
	root, _ := os.Getwd()
	for _, version := range []string{"v1.12.0+dirty", "1.12.0+dirty", "v1.12.0+custom.build"} {
		target, ok := upgradeTargetOf(invocation{rel: "project upgrade", to: version}, root)
		want := "v" + strings.TrimPrefix(version, "v")
		if !ok || target.pin != want {
			t.Errorf("--to %s: got %+v, ok=%v; want %s", version, target, ok, want)
		}
	}
}

func TestUpgrade_DirtyTargetDoesNotRunAsCleanCurrentForge(t *testing.T) {
	skewedProject(t)
	root, _ := os.Getwd()
	const target = "v1.12.0+dirty"
	for _, binary := range []string{"v1.12.0", target} {
		buildinfo.Set(binary, "", "")
		got, ok := upgradeTargetOf(invocation{rel: "project upgrade", to: target}, root)
		if want := binary != target; ok != want || (ok && got.pin != target) {
			t.Errorf("binary %s: got %+v, ok=%v; want delegation=%v", binary, got, ok, want)
		}
	}
}

func TestUpgrade_DirtyTargetRequiresExactLocalBinary(t *testing.T) {
	const target = "v1.12.0+dirty"
	for _, reported := range []string{"", "v1.12.0", target} {
		t.Run("local="+reported, func(t *testing.T) {
			skewedProject(t)
			t.Setenv(forgedelegate.MarkerEnv, "")
			h, installs := armDelegation(t)
			root, _ := os.Getwd()
			local := filepath.Join(root, ".tools", "bin", forgeExeName())
			if reported != "" {
				if err := os.MkdirAll(filepath.Dir(local), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := atomicfile.WriteFile(local, []byte("stand-in"), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			resolver := pinDelegateResolver
			fetched := false
			pinDelegateResolver = func(w io.Writer) *forgedelegate.Resolver {
				r := resolver(w)
				r.Version = func(context.Context, string) (string, error) { return reported, nil }
				r.Same = func(want, got string) bool {
					skewed, known := pinSkew(want, got, "")
					return known && !skewed
				}
				fetch := r.Fetch
				r.Fetch = func(ctx context.Context, pin, dest string) error {
					fetched = true
					return fetch(ctx, pin, dest)
				}
				return r
			}

			_, err := runCheck(t, "project", "upgrade", "--to=1.12.0+dirty")
			if fetched || len(*installs) != 0 {
				t.Fatalf("dirty target fetched=%v, built=%v", fetched, *installs)
			}
			if reported == target {
				if err != nil || h.path != local || strings.Join(h.args, " ") != "project upgrade --to="+target {
					t.Fatalf("got handoff %+v, err=%v; want exact local dirty target", h, err)
				}
			} else {
				if err == nil || h.path != "" {
					t.Fatalf("ran without exact local dirty target: handoff %+v, err=%v", h, err)
				}
				for _, want := range []string{target, "modified working tree", "Nothing ran"} {
					if !strings.Contains(err.Error(), want) {
						t.Errorf("failure missing %q: %v", want, err)
					}
				}
			}
		})
	}
}
