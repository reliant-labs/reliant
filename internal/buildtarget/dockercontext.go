package buildtarget

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/moby/patternmatcher/ignorefile"
	"github.com/tonistiigi/fsutil"
)

// A DockerBuild.context written as a path names a directory of the project, or,
// for a project in a subdirectory of a git repository, one elsewhere in that
// repository. The repository is the boundary: a clone or a CI checkout holds all
// of it, and a release's commit and dirty flag describe all of it.

// DockerContextPathError is why a DockerBuild.context written as a path cannot
// be used: it is absolute, or it leads out of both the project and the
// repository holding it. nil for an unset context and an allowed one. Render,
// lint and build share it, so they judge alike; it reads only where the path
// leads, never what is in it.
func DockerContextPathError(projectDir, workload, context string) error {
	context = strings.TrimSpace(context)
	if context == "" {
		return nil
	}
	if isAbsAnywhere(context) {
		return fmt.Errorf(
			"service %q declares build context %q, which is absolute: "+
				"DockerBuild.context is a directory RELATIVE to the project root, so it stays "+
				"valid on another machine and in CI", workload, context)
	}
	root, err := filepath.Abs(projectDir)
	if err != nil {
		return fmt.Errorf("service %q: resolving the project root %q: %w", workload, projectDir, err)
	}
	full := filepath.Join(root, context)
	if within(root, full) {
		return nil
	}
	if repo := EnclosingRepository(root); repo != "" && within(repo, full) && leadsWithin(repo, full) {
		return nil
	}
	return fmt.Errorf(
		"service %q declares build context %q, which escapes the project root: "+
			"DockerBuild.context must name a directory inside the project, or elsewhere in the git repository that holds it. "+
			"To build files outside that, either pin them as the context "+
			"(context = forge.GitSource {repo = \"…\", ref = \"<tag or full commit sha>\"}), "+
			"or keep a context inside the project and declare a NAMED build_contexts entry the Dockerfile COPY --from=s",
		workload, context)
}

// DockerContextOutsideProject reports whether an allowed path context reaches
// outside the project, where the project's own .dockerignore does not apply.
func DockerContextOutsideProject(projectDir, context string) bool {
	context = strings.TrimSpace(context)
	root, err := filepath.Abs(projectDir)
	if context == "" || filepath.IsAbs(context) || err != nil {
		return false
	}
	return !within(root, filepath.Join(root, context))
}

// EnclosingRepository is the root of the git checkout that holds dir from
// above, "" when dir is its own checkout's root or in none.
func EnclosingRepository(dir string) string {
	for cur := dir; ; {
		if _, err := os.Lstat(filepath.Join(cur, ".git")); err == nil {
			if cur == dir {
				return ""
			}
			return cur
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return ""
		}
		cur = parent
	}
}

// leadsWithin reports whether full, with its symlinks followed, is still inside
// repo. A path that does not exist yet leads nowhere else.
func leadsWithin(repo, full string) bool {
	realRepo, err := filepath.EvalSymlinks(repo)
	if err != nil {
		return false
	}
	realFull, err := filepath.EvalSymlinks(full)
	if errors.Is(err, fs.ErrNotExist) {
		return true
	}
	return err == nil && within(realRepo, realFull)
}

// SentContext is what `docker build` would send from a context directory.
type SentContext struct {
	// IgnoreFile is the file docker reads for it: `<Dockerfile>.dockerignore`,
	// else the context root's `.dockerignore`; "" when there is neither.
	IgnoreFile string
	// Files is every file and symlink sent, slash-separated, relative to the
	// context, sorted.
	Files []string
}

// ReadSentContext lists what a build of dockerfile would send from contextDir,
// with BuildKit's own context walker (fsutil). Like docker, it enters an
// excluded directory only when a `!` pattern might bring something beneath it
// back, so an allow-list ignore file does not cost a walk of the whole tree.
func ReadSentContext(ctx context.Context, contextDir, dockerfile string) (SentContext, error) {
	var sent SentContext
	root, err := filepath.Abs(contextDir)
	if err == nil {
		root, err = filepath.EvalSymlinks(root)
	}
	if err != nil {
		return sent, fmt.Errorf("resolve the build context %s: %w", contextDir, err)
	}
	// The walker names only children of the context. Check the root and its
	// repository-relative ancestors too, before an ignore file can hide them.
	path := filepath.Base(root)
	if repo := EnclosingRepository(root); repo != "" {
		path, err = filepath.Rel(repo, root)
		if err != nil {
			return sent, err
		}
	}
	if paths, _ := (SentContext{Files: []string{filepath.ToSlash(path)}}).Protected(); len(paths) > 0 {
		return sent, fmt.Errorf("build context %s is rooted in protected secrets or local state: %s; choose a context outside that directory", contextDir, strings.Join(paths, ", "))
	}
	for _, candidate := range []string{dockerfile + ".dockerignore", filepath.Join(contextDir, ".dockerignore")} {
		if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
			sent.IgnoreFile = candidate
			break
		}
	}
	var patterns []string
	if sent.IgnoreFile != "" {
		file, err := os.Open(sent.IgnoreFile)
		if err != nil {
			return sent, err
		}
		defer func() { _ = file.Close() }()
		if patterns, err = ignorefile.ReadAll(file); err != nil {
			return sent, fmt.Errorf("read %s: %w", sent.IgnoreFile, err)
		}
	}
	source, err := fsutil.NewFS(contextDir)
	if err == nil {
		sent.Files, err = sentFiles(ctx, source, patterns)
	}
	if err != nil {
		return sent, fmt.Errorf("read the build context %s (ignore file %q): %w", contextDir, sent.IgnoreFile, err)
	}
	return sent, nil
}

// sentFiles is every file and symlink of source that patterns let through,
// slash-separated and sorted.
func sentFiles(ctx context.Context, source fsutil.FS, patterns []string) ([]string, error) {
	filtered, err := fsutil.NewFilterFS(source, &fsutil.FilterOpt{ExcludePatterns: patterns})
	if err != nil {
		return nil, err
	}
	var files []string
	err = filtered.Walk(ctx, "/", func(path string, entry fs.DirEntry, err error) error {
		if err == nil && !entry.IsDir() {
			files = append(files, filepath.ToSlash(path))
		}
		return err
	})
	sort.Strings(files)
	return files, err
}

// protectedKinds are what a project keeps out of its images, each with the
// ignore-file line that excludes it at any depth.
var protectedKinds = []struct {
	line    string
	matches func(segment string) bool
}{
	{"**/.env*", func(s string) bool {
		// A committed placeholder is not a secret.
		return strings.HasPrefix(s, ".env") && !slices.ContainsFunc([]string{".example", ".sample", ".template"},
			func(suffix string) bool { return strings.HasSuffix(s, suffix) })
	}},
	{"**/.forge", func(s string) bool { return s == ".forge" }},
	{"**/.git", func(s string) bool { return s == ".git" }},
}

// Protected is the secrets and local state among the files sent (.env*,
// .forge/, .git), each named down to the segment that makes it one, and the
// ignore-file lines that would exclude them.
func (s SentContext) Protected() (paths, lines []string) {
	seen := map[string]bool{}
	kinds := make([]bool, len(protectedKinds))
	for _, file := range s.Files {
		segments := strings.Split(file, "/")
	segment:
		for i, segment := range segments {
			for k, kind := range protectedKinds {
				if !kind.matches(segment) {
					continue
				}
				path := strings.Join(segments[:i+1], "/")
				if i < len(segments)-1 {
					path += "/"
				}
				if !seen[path] {
					seen[path] = true
					paths = append(paths, path)
				}
				kinds[k] = true
				break segment
			}
		}
	}
	for k, found := range kinds {
		if found {
			lines = append(lines, protectedKinds[k].line)
		}
	}
	return paths, lines
}

// SomeOf is up to limit of names, and how many more there are.
func SomeOf(names []string, limit int) string {
	if len(names) <= limit {
		return strings.Join(names, ", ")
	}
	return fmt.Sprintf("%s (+%d more)", strings.Join(names[:limit], ", "), len(names)-limit)
}
