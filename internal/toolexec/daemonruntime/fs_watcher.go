package daemonruntime

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"math/rand/v2"
	"path/filepath"
	"runtime"
	"time"

	"github.com/reliant-labs/reliant/internal/gitutil"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/filetree"
	"github.com/reliant-labs/reliant/internal/logging"
)

const (
	// fileTreePollInterval is the poll interval of a checkout whose file tree
	// somebody is looking at.
	fileTreePollInterval = 5 * time.Second
	// fileTreeIdlePollInterval is that of every other checkout. A change found
	// here is only news to an open file tree, so this only bounds how
	// stale a tree can be that was opened long ago and shows no change since.
	fileTreeIdlePollInterval = 30 * time.Second
	// fileTreeViewedFor is how long a listing of its tree counts as somebody
	// looking at a checkout. An open tree lists itself again on every change
	// it is told about, which renews it.
	fileTreeViewedFor = 15 * time.Minute
)

// fileTreeWatch is one checkout's running file-tree watcher.
type fileTreeWatch struct {
	cancel context.CancelFunc
	// viewed holds a token when the tree was listed since the watcher last
	// looked.
	viewed chan struct{}
}

// noteFileTreeViewed tells the watcher of the checkout a listing is in that
// somebody has its file tree open. The server sends fs.get_tree only to show
// the tree to a person, so it is the daemon's sign of one looking.
func (d *daemonClient) noteFileTreeViewed(commandType string, payload []byte) {
	if commandType != "fs.get_tree" {
		return
	}
	var req fsGetTreeRequest
	if json.Unmarshal(payload, &req) != nil || req.Path == "" {
		return
	}
	path := normalizePath(req.Path)
	d.fsWatchersMu.Lock()
	defer d.fsWatchersMu.Unlock()
	for projectPath, watch := range d.fsWatchersByPr {
		if rel, err := filepath.Rel(projectPath, path); err != nil || !filepath.IsLocal(rel) {
			continue
		}
		select {
		case watch.viewed <- struct{}{}:
		default:
		}
	}
}

// spread is wait, up to a quarter shorter or longer at random. Every watcher
// starts at once when the daemon registers; polling at one fixed interval they
// stayed in step, and their git processes ran in the same moment every time.
func spread(wait time.Duration) time.Duration {
	return wait - wait/4 + rand.N(wait/2)
}

// runFileTreeWatcher polls the filesystem and sends a FileSystemChanged
// message when the file tree hash changes: every fileTreePollInterval while
// somebody looks at the tree (viewed), else every fileTreeIdlePollInterval.
// Sleeps between polls (not fixed interval) so a slow poll doesn't cause
// overlap. A tree that cannot be hashed — usually a project path deleted from
// disk — is polled with back-off (watchBackoff), not every five seconds for as
// long as the server lists it.
func (d *daemonClient) runFileTreeWatcher(ctx context.Context, projectPath string, viewed <-chan struct{}) {
	var lastHash string
	backoff := newWatchBackoff(fileTreePollInterval)
	// A tree may have been open since before this watcher started (a
	// reconnect), so it starts as viewed.
	viewedAt := time.Now()

	for {
		hash, err := hashFileTree(ctx, projectPath)
		wait, changed := backoff.next(err != nil)
		if err != nil {
			if changed && ctx.Err() == nil {
				logging.DebugContext(ctx, logPrefix+" File tree hash error; backing off until it recovers",
					"projectPath", projectPath, "error", err, "retryIn", wait)
			}
		} else {
			if lastHash != "" && hash != lastHash {
				msg := &reliantv1.DaemonMessage{
					Message: &reliantv1.DaemonMessage_FileSystemChanged{
						FileSystemChanged: &reliantv1.FileSystemChanged{
							ProjectPath:     projectPath,
							TimestampUnixMs: time.Now().UTC().UnixMilli(),
						},
					},
				}
				if err := d.send(msg); err != nil {
					logging.WarnContext(ctx, logPrefix+" Failed to send file system changed", "projectPath", projectPath, "error", err)
				}
			}
			lastHash = hash
			if time.Since(viewedAt) > fileTreeViewedFor {
				wait = fileTreeIdlePollInterval
			}
		}

		// Sleep BETWEEN polls — if the poll took 3s, next one starts 8s after the previous
		polled := time.Now()
		timer := time.NewTimer(spread(wait))
		for sleeping := true; sleeping; {
			select {
			case <-ctx.Done():
				timer.Stop()
				return
			case <-viewed:
				viewedAt = time.Now()
				// Do not sit out an idle wait. A view never brings a poll
				// closer than the interval to the last one: every change
				// this reports makes an open tree list itself again.
				if err == nil && wait > fileTreePollInterval {
					wait = fileTreePollInterval
					timer.Reset(time.Until(polled.Add(spread(wait))))
				}
			case <-timer.C:
				sleeping = false
			}
		}
	}
}

// hashFileTree returns a hash representing the current state of the file tree.
// For git repos, uses git commands (fast, naturally respects .gitignore).
// For non-git repos, walks the filesystem.
func hashFileTree(ctx context.Context, projectPath string) (string, error) {
	if isGitRepo(projectPath) {
		return hashGitFileTree(ctx, projectPath)
	}
	return hashWalkDir(ctx, projectPath)
}

// hashGitFileTree hashes one git status that names the current commit, to
// detect any file additions, deletions, modifications, or untracked files. The
// commit and what differs from it determine the tracked files, so it needs no
// git ls-files beside it, and a pull or checkout shows even when it leaves the
// status and the file names as they were.
//
// It runs in the background on a timer, so it leaves the index alone (a plain
// status rewrites it, holding the lock the user's own git command then fails
// on) and stats the files on one thread: git's default spreads them over up to
// 20, a burst on every core at each poll that the poll gains nothing from.
func hashGitFileTree(ctx context.Context, projectPath string) (string, error) {
	cmd := gitutil.Command(ctx, projectPath, "--no-optional-locks", "-c", "core.preloadIndex=false",
		"status", "--porcelain=v2", "--branch", "--no-ahead-behind")
	output, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("git status: %w", err)
	}
	sum := sha256.Sum256(output)
	return hex.EncodeToString(sum[:]), nil
}

// hashWalkDir walks the directory tree, hashing path+modtime+size for each
// entry. It runs on the poll timer for projects that are NOT git repositories,
// so it has to stay cheap on every pass: it skips the canonical noise
// directories and stops at the shared node budget.
//
// Without that budget this was a fully unbounded walk of an arbitrary tree
// repeated on every poll — the same shape of defect as the file-tree RPC,
// just quieter. A truncated walk still produces a stable, sensitive hash: it
// covers a deterministic prefix of the tree, so edits within that prefix are
// still detected. The truncation is logged once per poll so a project that
// outgrew the budget is visible rather than silently half-watched.
//
// Yields every 1000 entries to avoid hogging the goroutine.
func hashWalkDir(ctx context.Context, projectPath string) (string, error) {
	h := sha256.New()
	count := 0

	truncated, err := filetree.WalkHashable(projectPath, filetree.MaxTreeNodes, func(path string, d fs.DirEntry) error {
		// Yield periodically to avoid hogging the goroutine
		count++
		if count%1000 == 0 {
			runtime.Gosched()
			select {
			case <-ctx.Done():
				return ctx.Err()
			default:
			}
		}

		rel, relErr := filepath.Rel(projectPath, path)
		if relErr != nil {
			return nil
		}

		info, infoErr := d.Info()
		if infoErr != nil {
			return nil
		}

		fmt.Fprintf(h, "%s\t%d\t%d\n", rel, info.ModTime().UnixNano(), info.Size())
		return nil
	})
	if err != nil {
		return "", err
	}
	if truncated {
		logging.DebugContext(ctx, logPrefix+" File tree hash truncated by node budget",
			"projectPath", projectPath, "maxNodes", filetree.MaxTreeNodes)
	}

	return hex.EncodeToString(h.Sum(nil)), nil
}
