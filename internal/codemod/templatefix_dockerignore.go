package codemod

import (
	"bytes"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/reliant-labs/forge/internal/releasekey"
	"github.com/reliant-labs/forge/internal/templates"
)

// templatefix_dockerignore.go — keep nested frontend caches, nested env files
// and the local secret store out of the backend image's build context, in a
// project whose .dockerignore an earlier forge wrote.

func init() {
	registerTemplateFix(templateFix{
		name:    "dockerignore-nested",
		version: releasekey.Next,
		short:   "Keep frontends' node_modules and caches, nested .env files and secrets/ out of the backend's build context",
		long: `Make the scaffolded .dockerignore reach below the project's root.

A .dockerignore pattern without **/ matches at the root alone, so
'node_modules/' never covered frontends/<name>/node_modules: a backend image
build sent every frontend's dependencies and caches to docker, and a nested
.env file with them. secrets/, forge's local secret store, was not listed.

This replaces the env-file and frontend sections of .dockerignore where they
are as forge wrote them, and lists a section you changed with the lines to add.
A project whose Dockerfile copies one of those directories from the build
context is listed too, never rewritten: its image needs them.`,
		candidates: globCandidates(".dockerignore"),
		ready:      templateContains(templates.ProjectTemplates(), ".dockerignore", dockerignoreFrontendNew),
		rewriteIn: func(dir, rel string, src []byte) ([]byte, string, string) {
			out, note, next := rewriteDockerignoreNested(rel, src)
			if out == nil {
				return nil, note, next
			}
			if line := dockerfileCopiesIgnored(dir); line != "" {
				return nil, "", "the Dockerfile's `" + line + "` copies a directory forge now ignores; take the lines you want from " +
					"forge's .dockerignore: **/node_modules/, **/.next/, **/.turbo/, frontends/*/out/, **/.pnpm-store/, **/.env, **/.env.*, !**/.env.example, secrets/"
			}
			return out, note, next
		},
	})
}

// dockerignoreCopy matches a COPY or ADD instruction, dockerignoreFromStage
// the flag of one that copies from another stage or image, not the build
// context, and dockerignoreExcluded a directory or env file the new patterns
// exclude.
var (
	dockerignoreCopy      = regexp.MustCompile(`(?i)^(?:COPY|ADD)[ \t]`)
	dockerignoreFromStage = regexp.MustCompile(`[ \t]--from=`)
	dockerignoreExcluded  = regexp.MustCompile(`(?:^|[ \t"/])(?:node_modules|\.next|\.turbo|out|\.pnpm-store|secrets|\.env[^/ \t"]*)(?:[/ \t"]|$)`)
)

// dockerfileCopiesIgnored is the first instruction of dir's Dockerfile that
// copies such a path from the build context, "" for none.
func dockerfileCopiesIgnored(dir string) string {
	src, err := os.ReadFile(filepath.Join(dir, "Dockerfile"))
	if err != nil {
		return ""
	}
	for _, in := range dockerfileInstructions(string(src)) {
		if dockerignoreCopy.MatchString(in) && !dockerignoreFromStage.MatchString(in) && dockerignoreExcluded.MatchString(in) {
			return in
		}
	}
	return ""
}

// dockerfileBacktickEscape matches the parser directive, in the comments at
// the top of a Dockerfile, that makes ` the line continuation instead of \.
var dockerfileBacktickEscape = regexp.MustCompile("(?i)\\A(?:[ \\t]*#.*\n)*?[ \\t]*#[ \\t]*escape[ \\t]*=[ \\t]*`")

// dockerfileInstructions is a Dockerfile's instructions, each on one line as
// docker reads it: continued lines joined, and comments and empty lines
// dropped, also between continued lines.
func dockerfileInstructions(src string) []string {
	src = strings.ReplaceAll(src, "\r\n", "\n")
	escape := `\`
	if dockerfileBacktickEscape.MatchString(src) {
		escape = "`"
	}
	var out []string
	continued := false
	for _, line := range strings.Split(src, "\n") {
		if trimmed := strings.TrimSpace(line); trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		line = strings.TrimRight(line, " \t")
		if !continued {
			line = strings.TrimLeft(line, " \t")
		}
		part, more := strings.CutSuffix(line, escape)
		if continued {
			// Docker removes the escape and newline, not the surrounding
			// whitespace. A continuation can be inside a source path.
			out[len(out)-1] += part
		} else {
			out = append(out, part)
		}
		continued = more
	}
	return out
}

const (
	dockerignoreEnvOld = "# Local env files should not affect image builds.\n" +
		".env\n.env.*\n!.env.example\n"
	dockerignoreEnvNew = "# Local environment files and Forge's secret store do not belong in images.\n" +
		"**/.env\n**/.env.*\n!**/.env.example\nsecrets/\n"

	dockerignoreFrontendOld = "# Frontend\nnode_modules/\n.next/\n.turbo/\nout/\n"
	dockerignoreFrontendNew = "# Frontend\n**/node_modules/\n**/.next/\n**/.turbo/\nout/\nfrontends/*/out/\n**/.pnpm-store/\n"
)

// rewriteDockerignoreNested replaces each of the two sections it finds as
// forge wrote it. A forge header over other lines is a section the project
// edited: listed, unless it already has the nested patterns.
func rewriteDockerignoreNested(_ string, src []byte) (out []byte, note, next string) {
	out = src
	for _, s := range []struct{ old, now, header, has string }{
		{dockerignoreEnvOld, dockerignoreEnvNew, "# Local env files should not affect image builds.\n", "**/.env\n"},
		{dockerignoreFrontendOld, dockerignoreFrontendNew, "# Frontend\n", "**/node_modules"},
	} {
		switch {
		case bytes.Contains(out, []byte(s.old)):
			out = bytes.Replace(out, []byte(s.old), []byte(s.now), 1)
		case bytes.Contains(out, []byte(s.header)) && !bytes.Contains(out, []byte(s.has)):
			next = "a section you changed matches at the project's root alone; add **/node_modules/, **/.next/, **/.turbo/, " +
				"frontends/*/out/, **/.pnpm-store/, **/.env, **/.env.*, !**/.env.example and secrets/"
		}
	}
	if bytes.Equal(out, src) {
		return nil, "", next
	}
	return out, "keep nested frontend caches, env files and secrets/ out of the image's build context", next
}
