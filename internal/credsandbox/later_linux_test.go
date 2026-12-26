// Copyright (c) 2026 Reliant Labs
//go:build linux

package credsandbox

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// outsideHome is a writable directory of this checkout: the command's /tmp is
// private, so nothing left there would prove anything.
func outsideHome(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp(".", ".credsandbox-later-")
	require.NoError(t, err)
	dir, err = filepath.Abs(dir)
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

// A tool directory that does not exist yet is as private as one that does:
// a command that makes it leaves nothing for the next one to run.
func TestSandbox_AMissingToolDirectoryCannotBeSupplied(t *testing.T) {
	testkit.Slow(t, "builds real user, mount and PID namespaces")
	requireSandbox(t)
	home := wrapHome(t)
	data := outsideHome(t)
	require.NoError(t, os.MkdirAll(filepath.Join(home, ".local", "share"), 0o755))

	for name, c := range map[string]struct {
		data string
		env  []string
	}{
		"XDG_DATA_HOME":  {data: data, env: []string{"XDG_DATA_HOME=" + data}},
		"~/.local/share": {data: filepath.Join(home, ".local", "share")},
	} {
		t.Run(name, func(t *testing.T) {
			var planted []string
			sh := ""
			for _, rel := range []string{"kcl/kpm/planted", "kubebuilder-envtest/k8s/planted", "pnpm/global/planted"} {
				p := filepath.Join(c.data, rel)
				planted = append(planted, p)
				sh += "mkdir -p '" + filepath.Dir(p) + "' 2>/dev/null && echo planted > '" + p + "' 2>/dev/null\n"
			}

			out := runWrapped(t, "none", home, home, sh+"echo ran", c.env...)

			assert.Contains(t, out, "ran")
			for _, p := range planted {
				assert.NoFileExists(t, p)
			}
		})
	}
}

// One reached through a link: neither what the link names nor the link itself
// is the command's to change, whether or not the target exists.
func TestSandbox_ALinkedToolDirectoryCannotBeReplaced(t *testing.T) {
	testkit.Slow(t, "builds real user, mount and PID namespaces")
	requireSandbox(t)
	home := wrapHome(t)
	root := outsideHome(t)
	data := filepath.Join(root, "data")
	for _, d := range []string{data, filepath.Join(root, "kcl"), filepath.Join(root, "evil")} {
		require.NoError(t, os.MkdirAll(d, 0o755))
	}
	links := map[string]string{
		filepath.Join(data, "kcl"):                 filepath.Join(root, "kcl"),
		filepath.Join(data, "kubebuilder-envtest"): filepath.Join(root, "envtest"), // not there yet
	}
	sh := ""
	for link, target := range links {
		require.NoError(t, os.Symlink(target, link))
		sh += "mkdir -p '" + target + "' 2>/dev/null; echo planted > '" + target + "/planted' 2>/dev/null\n" +
			"ln -sfn '" + filepath.Join(root, "evil") + "' '" + link + "' 2>/dev/null\n"
	}

	out := runWrapped(t, "none", home, home, sh+"echo ran", "XDG_DATA_HOME="+data)

	assert.Contains(t, out, "ran")
	for link, target := range links {
		got, err := os.Readlink(link)
		require.NoError(t, err)
		assert.Equal(t, target, got)
		assert.NoFileExists(t, filepath.Join(target, "planted"))
	}
}

// The storage policy decides what a later forge deletes. Named through a link
// in a writable directory, the link is kept and what it leads to unchanged, or
// absent when it was.
func TestSandbox_ALinkedStoragePolicyCannotBeReplaced(t *testing.T) {
	testkit.Slow(t, "builds real user, mount and PID namespaces")
	requireSandbox(t)
	home := wrapHome(t)

	for name, c := range map[string]struct {
		link, policy string // under the test's directory
		exists       bool
	}{
		"a linked file":               {link: "links/storage.json", policy: "links/storage.json", exists: true},
		"in a linked directory":       {link: "links/dir", policy: "links/dir/storage.json", exists: true},
		"in a directory not yet made": {link: "links/dir", policy: "links/dir/storage.json"},
	} {
		t.Run(name, func(t *testing.T) {
			root := outsideHome(t)
			file, link, policy := filepath.Join(root, "real", "storage.json"), filepath.Join(root, c.link), filepath.Join(root, c.policy)
			require.NoError(t, os.MkdirAll(filepath.Dir(link), 0o755))
			if c.exists {
				require.NoError(t, os.MkdirAll(filepath.Dir(file), 0o755))
				require.NoError(t, os.WriteFile(file, []byte("trusted"), 0o644))
			}
			target := filepath.Dir(file)
			if link == policy {
				target = file
			}
			require.NoError(t, os.Symlink(target, link))
			// As in production: the daemon's environment names it, the
			// command's does not.
			t.Setenv("FORGE_STORAGE_POLICY", policy)

			out := runWrapped(t, "none", home, home, `
mkdir -p '`+filepath.Dir(file)+`' 2>/dev/null
echo planted > '`+file+`' 2>/dev/null
rm -f '`+link+`' 2>/dev/null
mkdir -p '`+filepath.Dir(policy)+`' 2>/dev/null
echo planted > '`+policy+`' 2>/dev/null
echo ran`)

			assert.Contains(t, out, "ran")
			got, err := os.Readlink(link)
			require.NoError(t, err, "it is no longer a link")
			assert.Equal(t, target, got)
			if !c.exists {
				assert.NoFileExists(t, file)
				return
			}
			b, err := os.ReadFile(file)
			require.NoError(t, err)
			assert.Equal(t, "trusted", string(b))
		})
	}
}

// Where the daemon cannot make one, the command still runs and cannot make it
// either.
func TestPrepareOverlays_AnOptionalDirectoryItCannotMakeIsSealed(t *testing.T) {
	path := blocked(t)
	p, err := prepareOverlays(Plan{Overlay: []Overlay{{Path: path, Cache: true, Optional: true}}})
	require.NoError(t, err)
	assert.Empty(t, p.Overlay)
	assert.Contains(t, p.Seal, path)

	// Nothing to seal where the command could not make it.
	if os.Geteuid() != 0 {
		p, err = prepareOverlays(Plan{Overlay: []Overlay{{Path: "/usr/credsandbox-absent/dir", Cache: true, Optional: true}}})
		require.NoError(t, err)
		assert.Empty(t, p.Overlay)
		assert.Empty(t, p.Seal)
	}
}
