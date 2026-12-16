// Copyright (c) 2025 Reliant Labs
package daemonruntime

import (
	"container/heap"
	"context"
	"encoding/json"
	"fmt"
	"path"
	"strings"
	"time"

	"github.com/reliant-labs/reliant/internal/daemonpolicy"
	"github.com/reliant-labs/reliant/internal/filetree"
)

// fs.list_files lists a workspace's files as one flat list of root-relative
// paths (filetree.WalkFiles) for FileSystemService.ListFilePaths, the quick
// file open's candidates. With a query it returns only the best matches,
// scored the way the web picker scores its own list, so a project with more
// files than one response holds is still searched whole.
//
// A new command rather than a mode of fs.get_tree: a daemon from before it
// answers it with the registry's "update it" refusal, and the web falls back
// to the tree it used before.
func init() {
	RegisterCommand(fsListFilesCommand, handleFSListFiles)
}

const fsListFilesCommand = "fs.list_files"

// maxListFilesPaths caps the paths one fs.list_files returns, whatever the
// caller's limit: about 5 MB of JSON at the longest real paths, chunked over
// NATS, and a list the web scores per keystroke in well under a frame budget's
// worth of milliseconds per thousand paths.
const maxListFilesPaths = 100_000

type fsListFilesRequest struct {
	// Path is the absolute workspace root to list.
	Path string `json:"path"`
	// ViewerRoot is the request's workspace root, refused when it is a
	// credential store, as fs.get_tree refuses one.
	ViewerRoot string `json:"viewer_root,omitempty"`
	// Query keeps only the paths that match it (matchFilePath), best first.
	// Empty lists every file in walk order.
	Query string `json:"query,omitempty"`
	// Limit caps the paths returned; 0 or more than maxListFilesPaths means
	// maxListFilesPaths.
	Limit int `json:"limit,omitempty"`
}

type fsListFilesResponse struct {
	Paths []string `json:"paths"`
	// Truncated is true when Paths is not every file (or every match): the
	// walk hit its entry budget or deadline, or more than Limit qualified.
	Truncated bool `json:"truncated"`
}

func handleFSListFiles(ctx context.Context, payload []byte) ([]byte, error) {
	var req fsListFilesRequest
	if err := json.Unmarshal(payload, &req); err != nil {
		return nil, fmt.Errorf("invalid payload: %w", err)
	}
	if req.Path == "" {
		return nil, fmt.Errorf("path is required")
	}
	root, err := daemonpolicy.ResolveDir(ctx, req.Path)
	if err != nil {
		return nil, err
	}
	viewerRoot := root
	if req.ViewerRoot != "" {
		if viewerRoot, err = daemonpolicy.ResolveDir(ctx, req.ViewerRoot); err != nil {
			return nil, err
		}
	}
	if err := daemonpolicy.DenyViewerRead(root, viewerRoot); err != nil {
		return nil, err
	}

	limit := req.Limit
	if limit <= 0 || limit > maxListFilesPaths {
		limit = maxListFilesPaths
	}
	collect := newPathCollector(req.Query, limit)
	walkTruncated, err := filetree.WalkFiles(filetree.FileListOptions{
		Root:     root,
		Deadline: treeWalkDeadline(ctx, time.Now()),
	}, collect.add)
	if err != nil {
		return nil, fmt.Errorf("read dir %s: %w", root, err)
	}
	return json.Marshal(fsListFilesResponse{
		Paths:     collect.paths(),
		Truncated: walkTruncated || collect.overflowed,
	})
}

// pathCollector keeps what fs.list_files returns: the first limit paths
// without a query, the limit best-scoring matches with one.
type pathCollector struct {
	query      string
	limit      int
	listed     []string
	best       scoredPaths
	overflowed bool
}

func newPathCollector(query string, limit int) *pathCollector {
	return &pathCollector{query: strings.ToLower(strings.TrimSpace(query)), limit: limit}
}

func (c *pathCollector) add(rel string) {
	if c.query == "" {
		if len(c.listed) >= c.limit {
			c.overflowed = true
			return
		}
		c.listed = append(c.listed, rel)
		return
	}
	score, ok := matchFilePath(rel, c.query)
	if !ok {
		return
	}
	candidate := scoredPath{path: rel, score: score}
	if len(c.best) < c.limit {
		heap.Push(&c.best, candidate)
		return
	}
	c.overflowed = true
	if c.best[0].less(candidate) {
		c.best[0] = candidate
		heap.Fix(&c.best, 0)
	}
}

func (c *pathCollector) paths() []string {
	if c.query == "" {
		if c.listed == nil {
			return []string{}
		}
		return c.listed
	}
	out := make([]string, len(c.best))
	for i := len(out) - 1; i >= 0; i-- {
		out[i] = heap.Pop(&c.best).(scoredPath).path
	}
	return out
}

// matchFilePath scores rel against a lower-case query as the web's quick file
// open does (QuickFileOpen fuzzyMatch), so a server-side match ranks where a
// client-side one would: the query in the file name beats the query in the
// directories, a substring beats the same letters scattered in order, and an
// earlier substring beats a later one.
func matchFilePath(rel, query string) (int, bool) {
	lower := strings.ToLower(rel)
	if score, ok := fuzzyScore(path.Base(lower), query); ok {
		return score + 1000, true
	}
	return fuzzyScore(lower, query)
}

func fuzzyScore(s, query string) (int, bool) {
	if i := strings.Index(s, query); i >= 0 {
		return 1000 - i, true
	}
	q := 0
	for i := 0; i < len(s) && q < len(query); i++ {
		if s[i] == query[q] {
			q++
		}
	}
	if q == len(query) {
		return len(query), true
	}
	return 0, false
}

type scoredPath struct {
	path  string
	score int
}

// less orders worse before better: a lower score, then on a tie the longer
// path (and then the later name), so the heap's root is the match to drop.
func (a scoredPath) less(b scoredPath) bool {
	if a.score != b.score {
		return a.score < b.score
	}
	if len(a.path) != len(b.path) {
		return len(a.path) > len(b.path)
	}
	return a.path > b.path
}

// scoredPaths is a min-heap by less: the worst kept match on top.
type scoredPaths []scoredPath

func (h scoredPaths) Len() int           { return len(h) }
func (h scoredPaths) Less(i, j int) bool { return h[i].less(h[j]) }
func (h scoredPaths) Swap(i, j int)      { h[i], h[j] = h[j], h[i] }
func (h *scoredPaths) Push(x any)        { *h = append(*h, x.(scoredPath)) }
func (h *scoredPaths) Pop() any {
	old := *h
	x := old[len(old)-1]
	*h = old[:len(old)-1]
	return x
}
