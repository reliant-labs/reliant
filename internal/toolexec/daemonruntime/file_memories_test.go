package daemonruntime

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
)

func writeMemFile(t *testing.T, dir, name, content string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(dir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644))
}

func TestCollectFileMemoriesReadsProjectAndHome(t *testing.T) {
	project, home := t.TempDir(), t.TempDir()
	orig := fileMemoryHome
	fileMemoryHome = func() (string, error) { return home, nil }
	t.Cleanup(func() { fileMemoryHome = orig })

	pdir, hdir := filepath.Join(project, ".claude", "memory"), filepath.Join(home, ".claude", "memory")
	writeMemFile(t, pdir, "b.md", "---\nmetadata:\n  type: project\n---\nb")
	writeMemFile(t, pdir, "a.md", "---\nmetadata:\n  type: feedback\n---\na")
	writeMemFile(t, pdir, "MEMORY.md", "- [A](a.md)")
	writeMemFile(t, pdir, "notes.txt", "not a memory")
	writeMemFile(t, pdir, "big.md", string(make([]byte, maxFileMemoryBytes+1)))
	require.NoError(t, os.Symlink(filepath.Join(pdir, "a.md"), filepath.Join(pdir, "link.md")))
	writeMemFile(t, hdir, "me.md", "---\nmetadata:\n  type: user\n---\nme")

	files, version := collectFileMemories(project)
	require.NotEmpty(t, version)
	var got []string
	for _, f := range files {
		got = append(got, f.GetOrigin().String()+" "+f.GetPath())
	}
	require.Equal(t, []string{
		"FILE_MEMORY_ORIGIN_PROJECT " + filepath.Join(pdir, "a.md"),
		"FILE_MEMORY_ORIGIN_PROJECT " + filepath.Join(pdir, "b.md"),
		"FILE_MEMORY_ORIGIN_HOME " + filepath.Join(hdir, "me.md"),
	}, got)
	require.Equal(t, "---\nmetadata:\n  type: feedback\n---\na", string(files[0].GetContent()))

	// An edit changes the version, so the watcher pushes it.
	writeMemFile(t, pdir, "a.md", "---\nmetadata:\n  type: feedback\n---\nedited")
	_, edited := collectFileMemories(project)
	require.NotEqual(t, string(version), string(edited))
}

func TestCollectFileMemoriesNoneIsNil(t *testing.T) {
	orig := fileMemoryHome
	fileMemoryHome = func() (string, error) { return t.TempDir(), nil }
	t.Cleanup(func() { fileMemoryHome = orig })

	files, version := collectFileMemories(t.TempDir())
	require.Nil(t, files)
	require.Nil(t, version)
}

func TestCollectFileMemoriesProjectAtHomeReadsOnce(t *testing.T) {
	home := t.TempDir()
	orig := fileMemoryHome
	fileMemoryHome = func() (string, error) { return home, nil }
	t.Cleanup(func() { fileMemoryHome = orig })
	writeMemFile(t, filepath.Join(home, ".claude", "memory"), "a.md", "---\nmetadata:\n  type: user\n---\na")

	files, _ := collectFileMemories(home)
	require.Len(t, files, 1)
	require.Equal(t, reliantv1.FileMemoryOrigin_FILE_MEMORY_ORIGIN_PROJECT, files[0].GetOrigin())
}
