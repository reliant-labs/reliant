package cli

import (
	"fmt"
	"io"
	"path/filepath"
	"regexp"
	"strings"
)

// fullBaseImage matches an official image whose default (non-slim) variant
// is built on buildpack-deps: a full Debian with compilers and headers, one
// layer of which inflates past 500 MiB (node:22, python:3.12, ruby:3.4).
// golang, rust and gcc are build images: a final stage on one ships the
// whole toolchain.
var fullBaseImage = regexp.MustCompile(`^(?:docker\.io/)?(?:library/)?(node|python|ruby|perl|elixir|erlang|golang|rust|gcc|haskell|buildpack-deps)(?::([^@]*))?(?:@.*)?$`)

// leanVariant names a tag that is not the full variant.
var leanVariant = regexp.MustCompile(`(?:^|-)(?:slim|alpine|distroless)(?:-|$)`)

// warnFullBaseImages warns, before a claimable deploy builds anything, about
// each Dockerfile whose FINAL stage is a full official image (owner decision
// 2026-12-17). The image is not refused: the platform trusts official base
// layers by digest. It is an image several hundred MiB larger than it needs
// to be, against the plan's 1 GiB registry allowance and its pull at every
// cold start, and the fix is one word in the Dockerfile.
func warnFullBaseImages(out io.Writer, projectDir string, e *KCLEntities) {
	for _, w := range e.Workloads {
		if !w.OnRuntime(RuntimeHosted) || w.Build.Type != "docker" || w.Build.Docker == nil {
			continue
		}
		b := w.Build.Docker
		dockerfile := b.Dockerfile
		if dockerfile == "" {
			dockerfile = filepath.Join(b.Context, "Dockerfile")
		}
		facts, err := parseDockerfile(filepath.Join(projectDir, dockerfile), b.Target)
		if err != nil {
			continue
		}
		if hint := fullBaseHint(facts.base); hint != "" {
			fmt.Fprintf(out, "  warning: %s's image is FROM %s, a full image (%s); %s keeps it small.\n", w.Name, facts.base, dockerfile, hint)
		}
	}
}

// fullBaseHint is what to use instead of the full official image base, or
// "" when base is not one.
func fullBaseHint(base string) string {
	m := fullBaseImage.FindStringSubmatch(base)
	if m == nil || strings.Contains(base, "$") || leanVariant.MatchString(m[2]) {
		return ""
	}
	name, tag := m[1], m[2]
	switch name {
	case "golang", "rust", "gcc", "haskell":
		return "building in that stage and copying the binary into a small final stage (debian:bookworm-slim, alpine, distroless)"
	case "buildpack-deps":
		return "debian:bookworm-slim (adding only the packages it needs)"
	}
	slim := "slim"
	if tag != "" && tag != "latest" {
		slim = tag + "-slim"
	}
	return fmt.Sprintf("%s:%s", name, slim)
}
