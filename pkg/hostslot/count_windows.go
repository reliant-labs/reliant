//go:build windows

package hostslot

import (
	"os"
	"path/filepath"
)

// os.Rename and os.ReadFile get in each other's way on Windows: a replace is
// refused while the file is open, and a read while it is being replaced. The
// methods of os.Root do not: its Rename asks for POSIX semantics, and its reads
// let the file be replaced under them. Both sides are needed. A read can still
// find no file for an instant, about once in 20000 under constant replaces, so
// readSetting looks again.

// readSettingFile reads path without holding up a replace of it.
func readSettingFile(path string) ([]byte, error) {
	root, err := os.OpenRoot(filepath.Dir(path))
	if err != nil {
		return nil, err
	}
	defer root.Close()
	return root.ReadFile(filepath.Base(path))
}

// replaceSettingFile renames tmp over path, a file of the same directory.
func replaceSettingFile(tmp, path string) error {
	root, err := os.OpenRoot(filepath.Dir(path))
	if err != nil {
		return err
	}
	defer root.Close()
	return root.Rename(filepath.Base(tmp), filepath.Base(path))
}
