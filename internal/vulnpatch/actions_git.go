package vulnpatch

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"regexp"
	"strings"

	"github.com/reliant-labs/forge/internal/vulnscan"
)

// ActionTags is what bumping a GitHub Action asks of its repository: the
// commit a release tag names. A SHA-pinned `uses:` is bumped to the commit
// of the fixed release, and a tag-style one is checked against the repository
// before it is written, so forge never writes a ref that does not exist.
type ActionTags interface {
	// CommitOf is the commit tag names in the GitHub repository owner/name:
	// an annotated tag's target, not the tag object. ErrTagNotFound when the
	// repository has no such tag.
	CommitOf(ctx context.Context, repo, tag string) (string, error)
}

// ErrTagNotFound is an ActionTags' answer for a tag the repository lacks.
var ErrTagNotFound = errors.New("tag not found")

// LiveActions is the ActionTags that reads the repository with `git
// ls-remote https://github.com/<owner>/<repo>`, run through run (nil is
// vulnscan.Exec). It needs git and whatever credentials git already has for a
// private repository; it clones nothing and prompts for nothing.
func LiveActions(run vulnscan.Runner) ActionTags {
	if run == nil {
		run = vulnscan.Exec
	}
	return liveActions{run: run}
}

type liveActions struct{ run vulnscan.Runner }

var (
	repoName = regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$`)
	tagName  = regexp.MustCompile(`^[A-Za-z0-9_.+/-]+$`)
)

func (l liveActions) CommitOf(ctx context.Context, repo, tag string) (string, error) {
	if !repoName.MatchString(repo) || !tagName.MatchString(tag) || strings.HasPrefix(tag, "-") {
		return "", fmt.Errorf("%w: %q is not a tag of %q forge will read", ErrTagNotFound, tag, repo)
	}
	ref := "refs/tags/" + tag
	var out, errOut bytes.Buffer
	err := l.run(ctx, vulnscan.Command{
		Path:   "git",
		Args:   []string{"ls-remote", "https://github.com/" + repo, ref, ref + "^{}"},
		Env:    append(os.Environ(), "GIT_TERMINAL_PROMPT=0"),
		Stdout: &out, Stderr: &errOut,
	})
	if err != nil {
		return "", fmt.Errorf("git ls-remote https://github.com/%s %s: %v: %s", repo, ref, err, Tail(errOut.String(), 400))
	}
	return parseLsRemote(out.String(), ref)
}

// parseLsRemote picks the commit of ref from `git ls-remote` output: the
// peeled line (ref^{}) of an annotated tag, else the ref's own.
func parseLsRemote(out, ref string) (string, error) {
	var direct, peeled string
	for _, line := range strings.Split(out, "\n") {
		sha, name, ok := strings.Cut(strings.TrimSpace(line), "\t")
		if !ok || !isSHA(sha) {
			continue
		}
		switch name {
		case ref:
			direct = sha
		case ref + "^{}":
			peeled = sha
		}
	}
	switch {
	case peeled != "":
		return strings.ToLower(peeled), nil
	case direct != "":
		return strings.ToLower(direct), nil
	}
	return "", fmt.Errorf("%w: %s", ErrTagNotFound, ref)
}

var shaRef = regexp.MustCompile(`^[0-9a-fA-F]{40}$`)

// isSHA reports whether ref is a full commit id, the way a pinned `uses:`
// spells one.
func isSHA(ref string) bool { return shaRef.MatchString(ref) }
