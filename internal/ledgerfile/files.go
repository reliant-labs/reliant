package ledgerfile

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/reliant-labs/forge/pkg/release"
)

// The file store: the bytes of a release's file artifacts (release.FileCopy),
// so a deploy of the release from a checkout that never built it — the usual
// rollback — hands its hook exactly the bytes the release names.
//
//	<ledger>/<project-id>/
//	  files/sha256-<hex>/<name>   the file, content-addressed by its sha256
//	                              and kept under its own base name
//
// The NAME is kept because a hook often needs it: `xcrun altool` refuses an
// app that is not named *.ipa, and a person reading FORGE_ARTIFACT_FILE in a
// log should see the file they shipped. The same bytes shipped under two names
// are two files in one directory.
//
// It is the store of record for an env whose ledger is this machine's (the
// only machine that can deploy it), and the local cache of a copy fetched from
// a registry. Like the SBOM store it needs no ledger lock: every file is
// written whole to a temp file beside it and renamed into place, its name is
// its digest, and every read re-hashes the bytes, so a file damaged on disk is
// reported, never handed to a hook.
//
// A stored file is read-only (0400): the path is handed to a deploy hook, and
// a hook that wrote to it would otherwise damage the only copy. Retention is
// the release's: the machine ledger keeps every release, so it keeps their
// files.
const filesDir = "files"

// storedFileMode is a stored file's mode: read-only, the user's alone.
const storedFileMode = 0o400

// ErrFileNotFound is File naming bytes this ledger holds no copy of.
var ErrFileNotFound = errors.New("file not found in the machine ledger")

// ErrFileCorrupt is a stored file whose bytes no longer hash to its address,
// or bytes handed to PutFile that are not the ones they were claimed to be.
var ErrFileCorrupt = errors.New("file in the machine ledger does not match its digest")

// fileDir is the directory the copies of one set of bytes live in.
func (s *Store) fileDir(integrity string) (string, error) {
	if !release.ValidDigest(integrity) {
		return "", fmt.Errorf("%w: file integrity %q is not a canonical sha256 digest", release.ErrInvalid, integrity)
	}
	return s.path(filesDir, strings.Replace(integrity, ":", "-", 1)), nil
}

// fileName is the stored name for a file's base name: the base name, made
// safe for every filesystem.
func fileName(name string) (string, error) {
	base := filepath.Base(filepath.FromSlash(strings.TrimSpace(name)))
	if base == "" || base == "." || base == ".." || base == string(filepath.Separator) {
		return "", fmt.Errorf("%w: a stored file needs a name, got %q", release.ErrInvalid, name)
	}
	return safeSegment(base), nil
}

// PutFile stores the bytes r yields under integrity, as name, and returns the
// stored file's path. The bytes are hashed as they are written: bytes that do
// not hash to integrity are refused with ErrFileCorrupt and nothing is stored,
// so a file rebuilt between the cut's hash and this copy can never be filed
// under the release's digest. Storing bytes the store already holds, under
// the same name, reads nothing and writes nothing.
func (s *Store) PutFile(integrity, name string, r io.Reader) (string, error) {
	dir, err := s.fileDir(integrity)
	if err != nil {
		return "", err
	}
	base, err := fileName(name)
	if err != nil {
		return "", err
	}
	path := filepath.Join(dir, base)
	if sum, _, err := hashFile(path); err == nil && sum == integrity {
		return path, nil
	}
	if err := os.MkdirAll(dir, dirMode); err != nil {
		return "", fmt.Errorf("create %s: %w", dir, err)
	}
	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return "", fmt.Errorf("create temp in %s: %w", dir, err)
	}
	tmpName := tmp.Name()
	defer func() { _ = os.Remove(tmpName) }()
	h := sha256.New()
	if _, err := io.Copy(io.MultiWriter(tmp, h), r); err != nil {
		_ = tmp.Close()
		return "", fmt.Errorf("write %s: %w", tmpName, err)
	}
	if got := "sha256:" + hex.EncodeToString(h.Sum(nil)); got != integrity {
		_ = tmp.Close()
		return "", fmt.Errorf("%s: the bytes hash to %s: %w", base, got, ErrFileCorrupt)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return "", fmt.Errorf("sync %s: %w", tmpName, err)
	}
	if err := tmp.Close(); err != nil {
		return "", fmt.Errorf("close %s: %w", tmpName, err)
	}
	if err := os.Chmod(tmpName, storedFileMode); err != nil {
		return "", fmt.Errorf("chmod %s: %w", tmpName, err)
	}
	// A damaged file at the address is read-only too; Windows will not
	// rename over a read-only file.
	if _, err := os.Stat(path); err == nil {
		_ = os.Chmod(path, fileMode)
		_ = os.Remove(path)
	}
	if err := os.Rename(tmpName, path); err != nil {
		return "", fmt.Errorf("store %s: %w", path, err)
	}
	return path, nil
}

// File returns the path of the stored copy of integrity named name, after
// re-hashing it: ErrFileNotFound when the store holds no copy of those bytes,
// ErrFileCorrupt when the copy no longer hashes to integrity. When the bytes
// are stored under another name only, they are copied to name first (the
// same bytes shipped under a new name), and that copy is verified as it is
// written.
func (s *Store) File(integrity, name string) (string, error) {
	dir, err := s.fileDir(integrity)
	if err != nil {
		return "", err
	}
	base, err := fileName(name)
	if err != nil {
		return "", err
	}
	path := filepath.Join(dir, base)
	sum, _, err := hashFile(path)
	switch {
	case err == nil && sum == integrity:
		return path, nil
	case err == nil:
		return "", fmt.Errorf("%s holds %s: %w", path, sum, ErrFileCorrupt)
	case !os.IsNotExist(err):
		return "", fmt.Errorf("read %s: %w", path, err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return "", fmt.Errorf("%s: %w", integrity, ErrFileNotFound)
		}
		return "", fmt.Errorf("read %s: %w", dir, err)
	}
	for _, e := range entries {
		if !e.Type().IsRegular() || strings.HasPrefix(e.Name(), ".tmp-") {
			continue
		}
		src, err := os.Open(filepath.Join(dir, e.Name())) //nolint:gosec // a file in the store's own directory
		if err != nil {
			continue
		}
		stored, err := s.PutFile(integrity, name, src)
		_ = src.Close()
		if err == nil {
			return stored, nil
		}
	}
	return "", fmt.Errorf("%s: %w", integrity, ErrFileNotFound)
}

// hashFile streams a file and returns "sha256:<hex>" over its bytes and its
// length.
func hashFile(path string) (string, int64, error) {
	f, err := os.Open(path) //nolint:gosec // path is the store's own
	if err != nil {
		return "", 0, err
	}
	defer func() { _ = f.Close() }()
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return "", 0, err
	}
	return "sha256:" + hex.EncodeToString(h.Sum(nil)), n, nil
}
