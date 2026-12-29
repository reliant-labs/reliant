package cli

// A DockerBuild.context that reaches outside the project (buildtarget allows it
// up to the repository root). The project's .dockerignore does not apply there,
// so what docker would send is judged: a secret or local state refuses the
// build, and gitignored files, which no commit records, are a warning.

import (
	"context"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/reliant-labs/forge/internal/buildtarget"
)

const contextNamesShown = 8

// judgeRepositoryContext refuses a context outside the project that would send
// a secret or local state, and returns the warning about gitignored files it
// would send, "" when it sends none. A context inside the project is not judged.
func judgeRepositoryContext(ctx context.Context, projectDir, svcName string, d *DockerBuild) (string, error) {
	if d == nil || d.ContextSource != nil || !buildtarget.DockerContextOutsideProject(projectDir, d.Context) {
		return "", nil
	}
	declared := strings.TrimSpace(d.Context)
	contextDir := besideTheLink(filepath.Join(projectDir, declared))
	sent, err := buildtarget.ReadSentContext(ctx, contextDir, resolveProjectPath(projectDir, serviceDockerfile(d)))
	if err != nil {
		return "", fmt.Errorf("service %q: %w", svcName, err)
	}
	if paths, lines := sent.Protected(); len(paths) > 0 {
		read := fmt.Sprintf("Docker reads %s for it", sent.IgnoreFile)
		add := fmt.Sprintf("add to %s", sent.IgnoreFile)
		if sent.IgnoreFile == "" {
			read = "it has no ignore file"
			add = fmt.Sprintf("create %s with", filepath.Join(contextDir, ".dockerignore"))
		}
		return "", fmt.Errorf("service %q: build context %q reaches outside the project and would send secrets or local state to docker: %s.\n"+
			"  %s, and the project's own .dockerignore does not apply there.\n"+
			"  fix: %s:\n    %s",
			svcName, declared, buildtarget.SomeOf(paths, contextNamesShown), read, add, strings.Join(lines, "\n    "))
	}
	ignored := gitignoredFiles(ctx, contextDir, sent.Files)
	if len(ignored) == 0 {
		return "", nil
	}
	return fmt.Sprintf("warning: service %q: build context %q sends %d gitignored file(s), so the image depends on content no commit records: %s. "+
		"Exclude what the image does not need in the context's .dockerignore.",
		svcName, declared, len(ignored), buildtarget.SomeOf(ignored, contextNamesShown)), nil
}

// gitignoredFiles is those of sent (relative to contextDir) that git ignores,
// nil when git cannot say.
func gitignoredFiles(ctx context.Context, contextDir string, sent []string) []string {
	git := func(dir string, args ...string) (string, error) {
		cmd := exec.CommandContext(ctx, "git", args...)
		cmd.Dir = dir
		out, err := cmd.Output()
		return string(out), err
	}
	where, err := git(contextDir, "rev-parse", "--show-toplevel", "--show-prefix")
	if err != nil {
		return nil
	}
	top, prefix, _ := strings.Cut(strings.TrimSuffix(where, "\n"), "\n")
	// --directory names a wholly ignored directory once, so build output is not
	// listed file by file. Asked at the top: from beneath an ignored directory
	// git fails on it.
	out, err := git(top, "ls-files", "--others", "--ignored", "--exclude-standard", "--directory", "-z")
	if err != nil {
		return nil
	}
	ignored := map[string]bool{}
	for _, path := range strings.Split(out, "\x00") {
		ignored[path] = true
	}
	var found []string
	for _, file := range sent {
		path := prefix + file
		hit := ignored[path]
		for i := 0; !hit && i < len(path); i++ {
			hit = path[i] == '/' && ignored[path[:i+1]]
		}
		if hit {
			found = append(found, file)
		}
	}
	return found
}

// releaseInputsReachContext reports whether declared inputs can notice an edit
// outside the project: true unless the context reaches there and no pattern
// does.
func releaseInputsReachContext(projectDir string, d *DockerBuild) bool {
	if d == nil || d.ContextSource != nil || !buildtarget.DockerContextOutsideProject(projectDir, d.Context) {
		return true
	}
	for _, pattern := range d.Inputs {
		if pattern = strings.TrimSpace(pattern); !strings.HasPrefix(pattern, "!") && buildtarget.DockerContextOutsideProject(projectDir, pattern) {
			return true
		}
	}
	return false
}
