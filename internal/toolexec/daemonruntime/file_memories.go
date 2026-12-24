package daemonruntime

import (
	"os"
	"path/filepath"
	"sort"
	"strings"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
)

// Agents write file memories as Claude Code's convention has them: one fact
// per <dir>/.claude/memory/<name>.md with YAML frontmatter, listed by a
// MEMORY.md index. Nothing reads them back on the machine; the snapshot
// carries them to the server, which imports each as a fact
// (ProjectConfigSnapshot.file_memories, memory.ImportFiles).
const fileMemoryIndex = "MEMORY.md"

// Bounds on what one directory contributes: memory files are one short fact
// each, so anything past these is not one.
const (
	maxFileMemoriesPerDir = 200
	maxFileMemoryBytes    = 32 << 10
)

// fileMemoryHome is the machine user's home directory; a test points it
// elsewhere.
var fileMemoryHome = os.UserHomeDir

// collectFileMemories reads the memory files of projectPath and of the
// machine user's home. The second return value summarizes them for the
// snapshot's version hash, so an edit is pushed.
func collectFileMemories(projectPath string) ([]*reliantv1.FileMemory, []byte) {
	projectDir := filepath.Join(projectPath, ".claude", "memory")
	origin := reliantv1.FileMemoryOrigin_FILE_MEMORY_ORIGIN_PROJECT
	var homeDir string
	if home, err := fileMemoryHome(); err == nil && strings.TrimSpace(home) != "" {
		homeDir = filepath.Join(home, ".claude", "memory")
		if filepath.Clean(homeDir) == filepath.Clean(projectDir) {
			// Global memories remain personal even when home is a project.
			origin = reliantv1.FileMemoryOrigin_FILE_MEMORY_ORIGIN_HOME
		}
	}
	out := readFileMemoryDir(projectDir, origin)
	if homeDir != "" && origin != reliantv1.FileMemoryOrigin_FILE_MEMORY_ORIGIN_HOME {
		out = append(out, readFileMemoryDir(homeDir, reliantv1.FileMemoryOrigin_FILE_MEMORY_ORIGIN_HOME)...)
	}
	if len(out) == 0 {
		return nil, nil
	}
	var acc strings.Builder
	for _, f := range out {
		acc.WriteString(f.Path)
		acc.WriteByte(0)
		acc.Write(f.Content)
		acc.WriteByte(0)
	}
	return out, []byte(acc.String())
}

// readFileMemoryDir reads dir's *.md memory files, by name, skipping the
// MEMORY.md index, anything not a regular file (a symlink included) and a
// file over maxFileMemoryBytes. A missing directory is none.
func readFileMemoryDir(dir string, origin reliantv1.FileMemoryOrigin) []*reliantv1.FileMemory {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
	var out []*reliantv1.FileMemory
	for _, e := range entries {
		name := e.Name()
		if !e.Type().IsRegular() || !strings.EqualFold(filepath.Ext(name), ".md") || strings.EqualFold(name, fileMemoryIndex) {
			continue
		}
		info, err := e.Info()
		if err != nil || info.Size() > maxFileMemoryBytes {
			continue
		}
		content, err := readOptionalFile(filepath.Join(dir, name))
		if err != nil || len(content) == 0 {
			continue
		}
		out = append(out, &reliantv1.FileMemory{Path: filepath.Join(dir, name), Content: content, Origin: origin})
		if len(out) == maxFileMemoriesPerDir {
			break
		}
	}
	return out
}
