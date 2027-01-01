//go:build !windows

// The envtest harness is real only off Windows (envtest.go); the Windows stub
// has its own contract, pinned in envtest_windows_test.go.

package controllertest

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	k8sruntime "k8s.io/apimachinery/pkg/runtime"
)

func TestAvailable(t *testing.T) {
	// Pin the home directory to an empty temp dir so the developer's own
	// envtest cache cannot change the outcome.
	cacheDirs := []struct {
		name string
		path []string
	}{
		{"linux cache", []string{".local", "share", "kubebuilder-envtest", "k8s"}},
		{"macOS cache", []string{"Library", "Application Support", "io.kubebuilder.envtest", "k8s"}},
	}

	t.Run("KUBEBUILDER_ASSETS set", func(t *testing.T) {
		t.Setenv("HOME", t.TempDir())
		t.Setenv("KUBEBUILDER_ASSETS", "/opt/envtest/bin")
		if !available() {
			t.Error("available() = false with KUBEBUILDER_ASSETS set")
		}
	})

	t.Run("nothing installed", func(t *testing.T) {
		t.Setenv("HOME", t.TempDir())
		t.Setenv("KUBEBUILDER_ASSETS", "")
		if available() {
			t.Error("available() = true with no env var and no cache directory")
		}
	})

	for _, c := range cacheDirs {
		t.Run(c.name, func(t *testing.T) {
			home := t.TempDir()
			root := filepath.Join(append([]string{home}, c.path...)...)
			if err := os.MkdirAll(root, 0o755); err != nil {
				t.Fatal(err)
			}
			t.Setenv("HOME", home)
			t.Setenv("KUBEBUILDER_ASSETS", "")
			// The cache root alone (a setup-envtest install in progress)
			// holds no binaries: envtest would fail to start, not skip.
			if available() {
				t.Errorf("available() = true with only an empty %s", filepath.Join(c.path...))
			}
			foreignArch := "arm64"
			if runtime.GOARCH == foreignArch {
				foreignArch = "amd64"
			}
			foreignOS := "darwin"
			if runtime.GOOS == foreignOS {
				foreignOS = "linux"
			}
			// Newer foreign versions sort ahead of the native version below,
			// so filename ordering cannot accidentally make this test pass.
			for _, platform := range []string{
				runtime.GOOS + "-" + foreignArch,
				foreignOS + "-" + runtime.GOARCH,
			} {
				dir := filepath.Join(root, "1.38.0-"+platform)
				if err := os.MkdirAll(dir, 0o755); err != nil {
					t.Fatal(err)
				}
				for _, bin := range []string{"kube-apiserver", "etcd"} {
					if err := os.WriteFile(filepath.Join(dir, bin), nil, 0o755); err != nil {
						t.Fatal(err)
					}
				}
			}
			if got := cachedAssets(); got != "" {
				t.Errorf("cachedAssets() = %q with only foreign binaries, want empty", got)
			}
			if available() {
				t.Error("available() = true with only foreign binaries")
			}
			dir := filepath.Join(root, "1.37.0-"+runtime.GOOS+"-"+runtime.GOARCH)
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			for _, bin := range []string{"kube-apiserver", "etcd"} {
				if err := os.WriteFile(filepath.Join(dir, bin), nil, 0o755); err != nil {
					t.Fatal(err)
				}
			}
			if !available() {
				t.Errorf("available() = false with binaries in %s", dir)
			}
			env := New(t)
			if env == nil {
				t.Fatal("New returned nil although the cache holds the binaries")
			}
			if env.BinaryAssetsDirectory != dir {
				t.Errorf("BinaryAssetsDirectory = %q, want the cached %q", env.BinaryAssetsDirectory, dir)
			}
		})
	}

	t.Run("no resolvable home directory", func(t *testing.T) {
		if runtime.GOOS == "plan9" {
			t.Skip("os.UserHomeDir reads $home, not $HOME, on plan9")
		}
		t.Setenv("HOME", "")
		t.Setenv("KUBEBUILDER_ASSETS", "")
		if available() {
			t.Error("available() = true although the home directory cannot be resolved")
		}
	})
}

// TestNewAppliesOptionsInOrder runs with the binaries "installed" (the env
// var is only a marker: New builds the Environment but starts nothing).
func TestNewAppliesOptionsInOrder(t *testing.T) {
	t.Setenv("KUBEBUILDER_ASSETS", "/opt/envtest/bin")
	s := k8sruntime.NewScheme()

	env := New(t, WithCRDs("config/crd/bases"), WithCRDs("deploy/crd", "extra"), WithScheme(s))
	if env == nil {
		t.Fatal("New returned nil although envtest binaries are marked available")
	}
	want := []string{"config/crd/bases", "deploy/crd", "extra"}
	if len(env.CRDDirectoryPaths) != len(want) {
		t.Fatalf("CRDDirectoryPaths = %v, want %v", env.CRDDirectoryPaths, want)
	}
	for i := range want {
		if env.CRDDirectoryPaths[i] != want[i] {
			t.Errorf("CRDDirectoryPaths[%d] = %q, want %q", i, env.CRDDirectoryPaths[i], want[i])
		}
	}
	if env.Scheme != s {
		t.Error("WithScheme did not store the scheme")
	}
}

func TestNewWithoutOptionsReturnsAnEmptyEnvironment(t *testing.T) {
	t.Setenv("KUBEBUILDER_ASSETS", "/opt/envtest/bin")
	env := New(t)
	if env == nil {
		t.Fatal("New returned nil although envtest binaries are marked available")
	}
	if len(env.CRDDirectoryPaths) != 0 || env.Scheme != nil {
		t.Errorf("New() = %+v, want an unconfigured environment", env)
	}
}
