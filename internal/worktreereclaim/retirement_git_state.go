package worktreereclaim

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// retirementGitState binds a checkout's own git state, the exact index and
// private administration and the commit HEAD resolves to, to the
// classification that authorized removal. Git is invoked with
// --no-optional-locks, so a status refresh must not redefine this baseline.
// Only the owned lock file is excluded; every other private admin byte/name
// participates, including reflogs, pseudo-refs, refs/worktree and refs/bisect.
//
// The repository's shared refs are not part of it: every other checkout's
// commit or fetch moves them, so in a busy repository no deletion that
// compared them could finish. A caller whose authorization rests on them
// watches sharedRefs and proves it again when they move.
type retirementGitState [32]byte

// inspectRetirementGitState hashes checkout's git state.
func inspectRetirementGitState(ctx context.Context, checkout string) (retirementGitState, error) {
	admin := adminDir(checkout)
	if admin == "" {
		return retirementGitState{}, errors.New("missing private worktree administration")
	}
	hash := sha256.New()
	entries := 0
	total := int64(0)
	add := func(s string) {
		var n [8]byte
		binary.BigEndian.PutUint64(n[:], uint64(len(s)))
		hash.Write(n[:])
		hash.Write([]byte(s))
	}
	err := filepath.WalkDir(admin, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		rel, err := filepath.Rel(admin, path)
		if err != nil {
			return err
		}
		if rel == "." {
			return nil
		}
		if rel == "locked" {
			return nil
		}
		entries++
		if entries > 10000 {
			return errors.New("private Git state inventory budget exceeded")
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 || (!info.IsDir() && !info.Mode().IsRegular()) {
			return errors.New("unsupported private Git state entry")
		}
		add(filepath.ToSlash(rel))
		add(info.Mode().String())
		if info.IsDir() {
			return nil
		}
		if info.Size() > 16<<20 || total+info.Size() > 64<<20 {
			return errors.New("private Git state bytes budget exceeded")
		}
		// Existing no-follow reader binds content to a regular file; no unsafe
		// symlink/pipe fallback for Git state just because Git usually owns it.
		f, err := activityOpenRegular(path)
		if err != nil {
			return err
		}
		before, err := f.Stat()
		if err != nil {
			f.Close()
			return err
		}
		if before.Size() > 16<<20 || total+before.Size() > 64<<20 || !os.SameFile(info, before) {
			f.Close()
			return errors.New("private Git state identity/size changed before read")
		}
		data, readErr := io.ReadAll(io.LimitReader(f, before.Size()+1))
		after, statErr := f.Stat()
		f.Close()
		if readErr != nil {
			return readErr
		}
		if statErr != nil {
			return statErr
		}
		if !os.SameFile(before, after) || before.Size() != after.Size() || !before.ModTime().Equal(after.ModTime()) || int64(len(data)) != before.Size() {
			return errors.New("private Git state changed while reading")
		}
		total += int64(len(data))
		add(string(data))
		return nil
	})
	if err != nil {
		return retirementGitState{}, err
	}
	// The resolved HEAD binds a move of its branch, which does not rewrite the
	// literal private HEAD file.
	head, err := git(ctx, checkout, nil, "rev-parse", "--verify", "HEAD")
	if err != nil {
		return retirementGitState{}, err
	}
	add(head)
	var out retirementGitState
	copy(out[:], hash.Sum(nil))
	return out, nil
}

// sharedRefs hashes every ref checkout sees except the reclaimer's own
// captures (a sweep reclaims a repository's checkouts concurrently). Sorted
// records avoid depending on backend iteration order.
func sharedRefs(ctx context.Context, checkout string) ([32]byte, error) {
	refs, err := git(ctx, checkout, nil, "for-each-ref", "--format=%(refname) %(objectname) %(symref)")
	if err != nil {
		return [32]byte{}, err
	}
	lines := strings.Split(refs, "\n")
	sort.Strings(lines)
	hash := sha256.New()
	for _, line := range lines {
		if !strings.HasPrefix(line, CaptureRefRoot) {
			_, _ = io.WriteString(hash, line+"\n")
		}
	}
	return [32]byte(hash.Sum(nil)), nil
}
