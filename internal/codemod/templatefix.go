package codemod

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/reliant-labs/forge/internal/atomicfile"
	"github.com/reliant-labs/forge/internal/checksums"
	"github.com/reliant-labs/forge/internal/generator"
	"github.com/reliant-labs/forge/internal/templates"
)

// templatefix.go — the codemods that carry a fix to a template whose output
// the project OWNS.
//
// A scaffold-once file (an internal package's observe_chain.go, the command
// tree's serve.go) is the project's from birth: forge writes it once and
// never again. A Tier-2 starter (Taskfile.yml, .golangci.yml) is updated by
// `forge project upgrade` only while it is an unedited render; once edited it
// is the project's too. So when forge fixes one of those templates, every
// project scaffolded before the fix keeps the old shape forever, and before
// these codemods nothing told it.
//
// A template fix therefore ships as a codemod here, its version releasekey.Next:
// the release that ships it fills in which one that is. It reaches existing
// projects three ways:
//
//   - `forge project upgrade` runs it on the crossing (Upgrade), and `forge
//     generate` holds the pin back until it has (pinHopNeedsUpgrade);
//   - `forge generate` dry-runs it on every uncached run, whatever the pin, and names
//     the files that still have the old shape (Advise), so a project that
//     moved its pin some other way still hears about it;
//   - `forge fix <name>` applies it on request.
//
// Each rewrite matches the old template output exactly and replaces it with
// the new template output. A file whose old shape was edited past
// recognition is not guessed at: the run lists it under Next with the edit to
// make. A disowned file (`forge project disown`) is the project's decision and
// is left alone; a Tier-2 file that is still an unedited render is left to
// upgrade's template phase, which replaces it whole.

// templateFix is one fix to an owned template.
type templateFix struct {
	// name, version, short and long are the Codemod's.
	name, version, short, long string
	// candidates lists the project-relative files that may carry the old
	// shape, in lexical order.
	candidates func(dir string) ([]string, error)
	// candidatesFor, when set, replaces candidates for a fix whose files
	// depend on each other: one may be rewritten only when another is, or
	// already has been, in THIS run — which opts (its Scope) decides.
	candidatesFor func(dir string, opts Options) ([]string, error)
	// ready ties the codemod to the template feature it carries. A fix
	// registered before its scaffold change is merged cannot yet advise or
	// rewrite a project's starter, and a future template can retire a fix
	// by removing the feature. Nil means the fix is always available.
	ready func() bool
	// tier2 marks a forge-managed starter `forge project upgrade` replaces
	// whole while it is an unedited render (a verifying forge:hash marker, or
	// the hash the scaffold ledger recorded at birth).
	tier2 bool
	// rewrite returns src in the new shape and a one-line note of what
	// changed; out nil means src does not need this fix. next, when set,
	// says src has the old shape in a form rewrite cannot place, and the
	// edit to make by hand.
	rewrite func(rel string, src []byte) (out []byte, note, next string)
	// rewriteIn is rewrite for a fix whose decision reads another file of the
	// project (the Expo SDK a package.json pins): it is handed the project
	// directory. Set only one rewrite callback.
	rewriteIn func(dir, rel string, src []byte) (out []byte, note, next string)
	// rewriteProject is for fixes that also need package declarations on disk.
	rewriteProject func(dir, rel string, src []byte) (out []byte, note, next string)
	// companions are project-relative paths of project templates the new
	// shape runs (the Taskfile's FORGE runs scripts/forge.sh). A run that
	// rewrites a candidate writes each one the project lacks, so the fix
	// never leaves a reference to a missing file.
	companions []string
}

// registerTemplateFix registers f as an Upgrade, Advise, Scoped codemod.
func registerTemplateFix(f templateFix) {
	register(Codemod{
		Name:    f.name,
		Version: f.version,
		Short:   f.short,
		Long:    f.long,
		Upgrade: true,
		Advise:  true,
		Scoped:  true,
		Run: func(dir string, opts Options) (Report, error) {
			if f.ready != nil && !f.ready() {
				return Report{}, nil
			}
			return runTemplateFix(dir, opts, f)
		},
	})
}

func runTemplateFix(dir string, opts Options, f templateFix) (Report, error) {
	var rep Report
	var files []string
	var err error
	if f.candidatesFor != nil {
		files, err = f.candidatesFor(dir, opts)
	} else {
		files, err = f.candidates(dir)
	}
	if err != nil {
		return rep, err
	}
	if len(files) == 0 {
		return rep, nil
	}
	cs, err := checksums.Load(dir)
	if err != nil {
		return rep, fmt.Errorf("read forge's ownership state: %w", err)
	}
	root, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return rep, err
	}
	for _, rel := range files {
		if !opts.Scope.Contains(rel) || cs.IsDisowned(rel) {
			continue
		}
		abs, info, err := templateFixFile(root, rel)
		if err != nil {
			return rep, err
		}
		if info == nil {
			continue
		}
		src, err := os.ReadFile(abs)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return rep, err
		}
		if strings.HasSuffix(rel, ".go") && isGenerated(src) || f.tier2 && opts.LeavePristineTemplates && (checksums.Verify(src) == checksums.Pristine || generator.RefreshedByUpgrade(root, rel)) {
			continue
		}
		var out []byte
		var note, next string
		if f.rewriteIn != nil {
			out, note, next = f.rewriteIn(root, rel, src)
		} else if f.rewriteProject != nil {
			out, note, next = f.rewriteProject(root, rel, src)
		} else {
			out, note, next = f.rewrite(rel, src)
		}
		if next != "" {
			rep.Next = append(rep.Next, rel+": "+next)
		}
		if out == nil || bytes.Equal(out, src) {
			continue
		}
		rep.Rewrites = append(rep.Rewrites, rel+": "+note)
		if opts.Write {
			if err := atomicfile.WriteFile(abs, out, info.Mode().Perm()); err != nil {
				return rep, err
			}
		}
	}
	if rep.Changed() && len(f.companions) > 0 {
		if err := ensureCompanions(root, opts, f.companions, &rep); err != nil {
			return rep, err
		}
	}
	return rep, nil
}

// templateFixFile checks every component beneath the resolved project root.
// A regular file reached through a symlinked directory is not project-owned.
func templateFixFile(root, rel string) (string, os.FileInfo, error) {
	rel = filepath.FromSlash(rel)
	if !filepath.IsLocal(rel) {
		return "", nil, nil
	}
	parts := strings.Split(filepath.Clean(rel), string(filepath.Separator))
	path := root
	for i, part := range parts {
		path = filepath.Join(path, part)
		info, err := os.Lstat(path)
		if os.IsNotExist(err) {
			return "", nil, nil
		}
		if err != nil {
			return "", nil, err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return "", nil, nil
		}
		if i == len(parts)-1 {
			if info.Mode().IsRegular() {
				return path, info, nil
			}
		} else if !info.IsDir() {
			return "", nil, nil
		}
	}
	return "", nil, nil
}

// globCandidates returns the project-relative files matching each pattern
// (filepath.Glob syntax, slash-separated, relative to dir), sorted.
func globCandidates(patterns ...string) func(dir string) ([]string, error) {
	return func(dir string) ([]string, error) {
		seen := map[string]bool{}
		var out []string
		for _, p := range patterns {
			matches, err := filepath.Glob(filepath.Join(dir, filepath.FromSlash(p)))
			if err != nil {
				return nil, err
			}
			for _, m := range matches {
				rel, err := filepath.Rel(dir, m)
				if err != nil {
					return nil, err
				}
				rel = filepath.ToSlash(rel)
				if !seen[rel] {
					seen[rel] = true
					out = append(out, rel)
				}
			}
		}
		sort.Strings(out)
		return out, nil
	}
}

// ownedGoFilesNamed returns every owned Go file whose base name is name.
func ownedGoFilesNamed(name string) func(dir string) ([]string, error) {
	return func(dir string) ([]string, error) {
		var out []string
		err := walkOwnedGo(dir, func(rel string) error {
			if filepath.Base(rel) == name {
				out = append(out, rel)
			}
			return nil
		})
		return out, err
	}
}

// templateContains enables a patch only in a binary that ships the capability.
func templateContains(category templates.TemplateCategory, name, fragment string) func() bool {
	return func() bool {
		src, err := category.Get(name)
		return err == nil && bytes.Contains(src, []byte(fragment))
	}
}
