package cli

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/reliant-labs/forge/pkg/release"
)

// A declared output's own identity (kcl/schema.k BuildOutput.version_cmd,
// uri_cmd).
//
// A file artifact's Version defaults to its path, which is right for a CLI
// archive a consumer fetches by name. An artifact that is not an image and
// not a package — a mobile app, an edge-function bundle — is asked for by
// something else: the build number App Store Connect shows, the deployment id
// a platform assigns. Neither is in the bytes and neither is forge's to
// invent, so the build declares a command that prints it, and forge records
// what it printed. Without it the release names the bytes and nothing a
// person (or an OnExternal hook) could use to find them.
//
// RUN AT THE CUT, NEVER AT A PLAIN BUILD. The value is part of the release's
// identity (release.Artifact.sameIdentity compares Version and URI), so it is
// read exactly when a release is recorded; a plain build records nothing and
// runs nothing. A `--release --no-build` cut runs them too: the files are on
// disk, and so is whatever the command reads.
//
// A FAILING COMMAND REFUSES THE CUT. The author declared the file has a
// version; a release recorded without it would be one an OnExternal deploy
// could not address. A command that prints nothing, or more than one line, is
// refused for the same reason: forge records what was printed, and does not
// guess which line was meant.

// declaredOutputStamp is what a cut tells a version_cmd / uri_cmd about
// itself.
type declaredOutputStamp struct {
	Env, Release string
}

// declaredOutputCmdTimeout bounds one version_cmd or uri_cmd. Generous: a
// uri_cmd may ask a store API where a build landed.
const declaredOutputCmdTimeout = 5 * time.Minute

// declaredOutputCmdRunner runs one command in dir with env appended to the
// process environment and returns its stdout. A var so a test states what a
// command prints without a program.
var declaredOutputCmdRunner = func(ctx context.Context, dir string, env, argv []string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, declaredOutputCmdTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...) //nolint:gosec // argv is the project's own KCL declaration
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), env...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		if msg := strings.TrimSpace(stderr.String()); msg != "" {
			return nil, fmt.Errorf("%w: %s", err, lastLines(msg, 5))
		}
		return nil, err
	}
	return out, nil
}

// apply runs the output's version_cmd and uri_cmd for one matched file and
// returns art with what they printed. An output that declares neither
// returns art unchanged.
func (s *declaredOutputStamp) apply(ctx context.Context, f declaredOutputFile, art release.Artifact) (release.Artifact, error) {
	if len(f.Output.VersionCmd) == 0 && len(f.Output.URICmd) == 0 {
		return art, nil
	}
	env := []string{
		"FORGE_RELEASE=" + s.Release,
		"FORGE_ENV=" + s.Env,
		"FORGE_WORKLOAD=" + f.Workload,
		"FORGE_OUTPUT_PATH=" + f.Rel,
		"FORGE_OUTPUT_FILE=" + f.abs(),
		"FORGE_OUTPUT_INTEGRITY=" + art.Integrity,
	}
	if len(f.Output.VersionCmd) > 0 {
		v, err := runDeclaredOutputCmd(ctx, f, "version_cmd", f.Output.VersionCmd, env)
		if err != nil {
			return art, err
		}
		art.Version = v
	}
	if len(f.Output.URICmd) > 0 {
		u, err := runDeclaredOutputCmd(ctx, f, "uri_cmd", f.Output.URICmd, env)
		if err != nil {
			return art, err
		}
		art.URI = u
	}
	return art, nil
}

// runDeclaredOutputCmd runs one command and returns the one line it printed.
func runDeclaredOutputCmd(ctx context.Context, f declaredOutputFile, field string, argv, env []string) (string, error) {
	where := fmt.Sprintf("workload %s: output %s: %s %q", f.Workload, f.Rel, field, argv)
	if len(argv) == 0 || strings.TrimSpace(argv[0]) == "" {
		return "", fmt.Errorf("%s names no program", where)
	}
	out, err := declaredOutputCmdRunner(ctx, f.Dir, env, argv)
	if err != nil {
		return "", fmt.Errorf("%s failed: %w", where, err)
	}
	value := strings.TrimSpace(string(out))
	switch {
	case value == "":
		return "", fmt.Errorf("%s printed nothing; it must print the value on one line", where)
	case strings.ContainsAny(value, "\r\n"):
		return "", fmt.Errorf("%s printed %d lines; it must print the value on one line (got %q)", where, strings.Count(value, "\n")+1, value)
	}
	return value, nil
}
