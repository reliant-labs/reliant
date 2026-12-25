package tools_daemon

import (
	"fmt"
	"strings"

	"github.com/reliant-labs/reliant/internal/ospath"
)

// errNotAnImplicitProject is resolveProjectForPath's answer for a folder a
// machine reported that has no project and never becomes one implicitly
// (implicitProjectRefusal): like a detached or dismissed one, nothing is
// created or recorded for it, and the config watcher still reporting it is
// told to stop. An explicit create (CreateProject) at the folder still makes
// it a project, and a project already at it still resolves.
var errNotAnImplicitProject = fmt.Errorf("the folder is not one that becomes a project implicitly: %w", errProjectDetached)

// implicitProjectRefusal says why a folder a machine reported (its working
// directory, a config watcher's path) must not become a project without the
// user asking, or "" when it may.
//
// Owner, 2026-12-15: agents' scratch and cache folders never become projects
// in the owner's account; folders a person works in, like ~/projects/<repo>,
// still do. The folders refused are the ones Reliant, agents and tools make
// for themselves on a machine, decided from the path alone (the server cannot
// look at the machine's disk), in either path convention:
//   - anything under a `.reliant` directory: the daemon's data, agents'
//     scratch directories and the worktrees it checks out (a worktree is a
//     checkout of a project the user already has, never a new one);
//   - anything under a `.cache` directory, or macOS's ~/Library/Caches;
//   - the OS temp directories (/tmp, /var/tmp, macOS's /var/folders, Windows'
//     AppData\Local\Temp and \Windows\Temp);
//   - a home directory itself (/home/<user>, /Users/<user>, /root,
//     C:\Users\<user>), and a filesystem root.
func implicitProjectRefusal(path string) string {
	parts := pathComponents(path)
	if len(parts) == 0 {
		return "a filesystem root"
	}
	for i, part := range parts {
		switch part {
		case ".reliant":
			return "Reliant's own data (scratch, worktrees)"
		case ".cache":
			return "a cache directory"
		case "caches":
			if i > 0 && parts[i-1] == "library" {
				return "a cache directory"
			}
		case "temp":
			if i >= 2 && parts[i-1] == "local" && parts[i-2] == "appdata" {
				return "a temp directory"
			}
		}
	}
	if parts[0] == "private" && len(parts) > 1 {
		parts = parts[1:] // macOS: /tmp and /var are /private/tmp and /private/var
	}
	switch parts[0] {
	case "tmp", "temp":
		return "a temp directory"
	case "var":
		if len(parts) > 1 && (parts[1] == "tmp" || parts[1] == "folders") {
			return "a temp directory"
		}
		if len(parts) == 3 && parts[1] == "home" {
			return "a home directory"
		}
	case "windows":
		if len(parts) > 1 && parts[1] == "temp" {
			return "a temp directory"
		}
	case "root":
		if len(parts) == 1 {
			return "a home directory"
		}
	case "home", "users":
		if len(parts) == 2 {
			return "a home directory"
		}
	}
	return ""
}

// pathComponents is path's elements below its root (its volume, for a
// Windows path), lowercased: Windows and macOS compare names without case.
func pathComponents(path string) []string {
	cleaned := ospath.Clean(strings.TrimSpace(path))
	if cleaned == "" {
		return nil
	}
	unc := strings.HasPrefix(cleaned, `\\`)
	if len(cleaned) >= 2 && cleaned[1] == ':' {
		cleaned = cleaned[2:] // C:\Users\me -> \Users\me
	}
	parts := strings.FieldsFunc(cleaned, func(r rune) bool { return r == '/' || r == '\\' })
	if unc {
		// \\server\share\dir: the share is the volume.
		if len(parts) <= 2 {
			return nil
		}
		parts = parts[2:]
	}
	for i, part := range parts {
		parts[i] = strings.ToLower(part)
	}
	return parts
}
