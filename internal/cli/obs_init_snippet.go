package cli

// `forge obs init --lang <language> [--write]`: the OpenTelemetry bootstrap
// file for an app forge did not build (internal/obssnippet). The variables
// `obs init` prints get traces in; this file adds what issues and release
// verdicts need on top — service.version, deployment.environment.name and the
// language's logger bridged to OTLP logs.
//
// With no env the verb is offline: no sign-in, no token, nothing registered.
// With an env the registration runs first and the file follows, so a bad
// --lang or a file in the way is refused before a one-time token is minted.

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/reliant-labs/forge/internal/atomicfile"
	"github.com/reliant-labs/forge/internal/obsbackend"
	"github.com/reliant-labs/forge/internal/obsout"
	"github.com/reliant-labs/forge/internal/obssnippet"
)

// obsInitSnippet is the --json "snippet" object and the plan --write follows.
type obsInitSnippet struct {
	Lang string `json:"lang"`
	// Detected says --lang was omitted and the repo's manifests named it.
	Detected bool `json:"detected,omitempty"`
	// Path is where the file goes (or went), relative to the directory init
	// ran in.
	Path string `json:"path"`
	// Written says --write wrote Path.
	Written bool `json:"written"`
	// Replaced says --force overwrote an existing file.
	Replaced bool   `json:"replaced,omitempty"`
	Install  string `json:"install"`
	Use      string `json:"use"`
	// Then is what to configure next when it is not the OTEL_* variables
	// (an app on a phone sends to a relay).
	Then string `json:"then,omitempty"`
	// Source is the file's contents.
	Source string `json:"source"`

	dir        string
	executable bool
}

// planInitSnippet resolves --lang / --write into the file to print or write,
// or nil when neither flag was given. It touches nothing.
func planInitSnippet(d obsInitDeps, o obsInitOpts) (*obsInitSnippet, error) {
	if o.lang == "" && !o.write {
		return nil, nil
	}
	dir, err := d.Getwd()
	if err != nil {
		return nil, err
	}
	name, detected := obssnippet.Canonical(o.lang), false
	if name == "" {
		if name, err = obssnippet.Detect(dir); err != nil {
			return nil, obsbackend.Wrong("--write needs --lang: %v", err)
		}
		if name == "" {
			return nil, obsbackend.Wrong("--write needs --lang: no language manifest (go.mod, package.json, pyproject.toml, Gemfile, *.csproj, pom.xml, build.gradle, Package.swift, *.xcodeproj, deno.json, supabase/functions) is in %s; use --lang %s", dir, strings.Join(obssnippet.Languages(), "|"))
		}
		detected = true
	}
	lang, ok := obssnippet.Get(name)
	if !ok {
		if why, known := obssnippet.Unsupported(name); known {
			return nil, obsbackend.Wrong("--lang %s: %s", name, why)
		}
		return nil, obsbackend.Wrong("--lang %q has no snippet: use one of %s", o.lang, strings.Join(obssnippet.Languages(), ", "))
	}
	service := o.service
	if service == "" {
		service = projectNameFromDir(filepath.Base(dir))
	}
	if service == "" {
		service = "my-service"
	}
	src, err := lang.Render(service)
	if err != nil {
		return nil, obsbackend.Wrong("--service: %v", err)
	}
	path := lang.PathIn(dir)
	s := &obsInitSnippet{Lang: lang.Name, Detected: detected, Path: path, Install: lang.Install, Use: lang.UseFor(path), Then: lang.Then, Source: string(src), dir: dir, executable: lang.Executable}
	if o.write {
		if _, err := os.Stat(filepath.Join(dir, path)); err == nil {
			if !o.force {
				return nil, obsbackend.Wrong("%s already exists: --force replaces it, or run without --write to print the file and merge it by hand", path)
			}
			s.Replaced = true
		}
	}
	return s, nil
}

// writeInitSnippet writes the planned file.
func writeInitSnippet(s *obsInitSnippet) error {
	full := filepath.Join(s.dir, s.Path)
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		return err
	}
	perm := os.FileMode(0o644)
	if s.executable {
		perm = 0o755
	}
	if err := atomicfile.WriteFile(full, []byte(s.Source), perm); err != nil {
		return err
	}
	s.Written = true
	return nil
}

// runObsInitSnippetOnly is `forge obs init --lang X [--write]` with no env.
func runObsInitSnippetOnly(d obsInitDeps, s *obsInitSnippet, o obsInitOpts) error {
	if o.write {
		if err := writeInitSnippet(s); err != nil {
			return err
		}
	}
	doc := obsInitDoc{Schema: obsInitSchema, Envs: []obsInitEnv{}, Snippet: s}
	if o.jsonOut {
		return writeObsInit(d, doc, o, "")
	}
	if s.Written {
		fmt.Fprintf(d.Stdout, "wrote %s\n", s.Path)
		writeSnippetNotes(d.Stdout, s, "")
		return nil
	}
	fmt.Fprint(d.Stdout, s.Source)
	fmt.Fprintf(d.Stderr, "\n# save as %s (or rerun with --write)\n", s.Path)
	writeSnippetNotes(d.Stderr, s, "")
	return nil
}

// finishObsInit writes the snippet when asked and prints init's result.
func finishObsInit(d obsInitDeps, doc obsInitDoc, o obsInitOpts, selfHosted string, s *obsInitSnippet) error {
	if s != nil {
		if o.write {
			if err := writeInitSnippet(s); err != nil {
				return err
			}
		}
		doc.Snippet = s
	}
	if err := writeObsInit(d, doc, o, selfHosted); err != nil || s == nil || o.jsonOut {
		return err
	}
	env := ""
	if len(doc.Envs) > 0 {
		env = doc.Envs[0].Env
	}
	w := d.Stdout
	if s.Written {
		fmt.Fprintf(w, "\nwrote %s\n", s.Path)
	} else {
		fmt.Fprintf(w, "\n# ---- %s (save it as %s, or rerun with --write) ----\n%s", s.Path, s.Path, s.Source)
	}
	writeSnippetNotes(w, s, env)
	return nil
}

// writeSnippetNotes says what the file needs and what to run next. env is the
// registered env, or "" when init registered none.
func writeSnippetNotes(w io.Writer, s *obsInitSnippet, env string) {
	vars := "the OTEL_* variables `forge obs init <env>` prints"
	check := "forge obs doctor <env> --since 15m"
	if env != "" {
		vars = "the OTEL_* variables above"
		check = obsout.Command("forge", "obs", "doctor", env, "--since", "15m")
	}
	then := fmt.Sprintf("set %s, and SERVICE_VERSION (or GIT_SHA) from CI", vars)
	if s.Then != "" {
		then = s.Then
	}
	fmt.Fprintf(w, "  install: %s\n  use:     %s\n  then:    %s; run `%s`\n", s.Install, s.Use, then, check)
}
