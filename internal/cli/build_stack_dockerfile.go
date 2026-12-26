package cli

// DockerBuild.stack: a workload whose repository has no Dockerfile builds from
// the one forge maintains for its stack (internal/stackdocker), rendered from
// the code in the build's context every time it builds. The rendered file
// lives in .forge/dockerfiles/ (machine-local, gitignored), beside its
// Dockerfile-specific .dockerignore, so nothing is written into the
// repository; `forge project detect --write-dockerfile` is the way to own it.

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/reliant-labs/forge/internal/atomicfile"
	"github.com/reliant-labs/forge/internal/stackdetect"
	"github.com/reliant-labs/forge/internal/stackdocker"
)

// stackDockerfileDir is where rendered stack Dockerfiles live, under the
// project root.
const stackDockerfileDir = ".forge/dockerfiles"

// resolveStackDockerfile renders d's stack Dockerfile for workload and points
// the build at it (DockerfilePath). A no-op for a build with no stack. The
// context must read as the declared stack: a context that has become
// something else (a Rails app now, or one with a Dockerfile of its own) is
// refused rather than built with the wrong recipe.
func resolveStackDockerfile(projectDir, workload string, d *DockerBuild) error {
	if d == nil || d.Stack == "" || d.DockerfilePath != "" {
		return nil
	}
	contextDir := d.ContextDir
	if contextDir == "" {
		contextDir = resolveProjectPath(projectDir, d.Context)
	}
	rendered, err := renderStackDockerfile(contextDir, d.Stack)
	if err != nil {
		return fmt.Errorf("DockerBuild.stack %q: %w", d.Stack, err)
	}
	dir := filepath.Join(projectDir, filepath.FromSlash(stackDockerfileDir))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	path := filepath.Join(dir, workload+".Dockerfile")
	if err := atomicfile.WriteFile(path, rendered.Dockerfile, 0o644); err != nil {
		return err
	}
	// BuildKit reads <Dockerfile>.dockerignore in place of the context's
	// .dockerignore, so a .dockerignore of the repository's own is kept by
	// putting it first.
	ignore := rendered.Dockerignore
	if own, err := os.ReadFile(filepath.Join(contextDir, ".dockerignore")); err == nil { //nolint:gosec // the context's own .dockerignore
		ignore = append(append(own, '\n'), ignore...)
	}
	if err := atomicfile.WriteFile(path+".dockerignore", ignore, 0o644); err != nil {
		return err
	}
	d.DockerfilePath = path
	return nil
}

// forgeDateArg is the build arg a maintained Dockerfile declares before the step
// that upgrades its base image's packages.
const forgeDateArg = "FORGE_DATE"

// appendStackDate passes the time of the build to a stack Dockerfile that
// declares FORGE_DATE, so docker runs the upgrade step again instead of
// answering with an earlier build's layer. Such an image has a new digest on
// every build. A build_args entry of the same name wins, and a Dockerfile of
// the repository's own is left alone: forge passes it only what it declares.
func appendStackDate(dockerArgs []string, d *DockerBuild, now time.Time) ([]string, error) {
	if d == nil || d.Stack == "" || hasBuildArg(dockerArgs, forgeDateArg) {
		return dockerArgs, nil
	}
	body, err := os.ReadFile(d.DockerfilePath)
	if err != nil {
		return nil, fmt.Errorf("read the stack Dockerfile: %w", err)
	}
	if !bytes.Contains(body, []byte("\nARG "+forgeDateArg+"=")) {
		return dockerArgs, nil
	}
	return append([]string{dockerArgs[0], "--build-arg", forgeDateArg + "=" + now.UTC().Format(time.RFC3339)}, dockerArgs[1:]...), nil
}

// renderStackDockerfile renders the maintained Dockerfile for the unit at
// contextDir, which must read as stack.
func renderStackDockerfile(contextDir, stack string) (stackdocker.Rendered, error) {
	units, _ := stackdetect.Detect(contextDir)
	var root *stackdetect.Unit
	for i := range units {
		if units[i].Dir == "." {
			root = &units[i]
		}
	}
	switch {
	case root == nil:
		return stackdocker.Rendered{}, fmt.Errorf("%s holds no app forge recognizes (%s)", contextDir, stackdetect.MarkerNames())
	case root.Build.Kind == stackdetect.BuildDocker:
		return stackdocker.Rendered{}, fmt.Errorf("%s has a Dockerfile of its own: declare it (dockerfile = %q) instead of stack", contextDir, root.Build.Dockerfile)
	case root.Build.Kind != stackdetect.BuildTemplate:
		return stackdocker.Rendered{}, fmt.Errorf("%s reads as %s, which has no maintained Dockerfile (%s)", contextDir, root.Stack.Framework, root.Runtime.Note)
	case root.Build.Template != stack:
		return stackdocker.Rendered{}, fmt.Errorf("%s reads as %s (stack %q), not %q: set stack = %q, or check the context", contextDir, root.Stack.Framework, root.Build.Template, stack, root.Build.Template)
	}
	return stackdocker.Render(contextDir, *root)
}
