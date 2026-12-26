package codemod

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/reliant-labs/forge/internal/atomicfile"
	"github.com/reliant-labs/forge/internal/checksums"
	"github.com/reliant-labs/forge/internal/templates"
)

// templatefix_forgesh.go — the fixes that stop a project compiling forge
// from source to run its pin.
//
// Until v1.20.0 the Taskfile's FORGE was `go run …/cmd/forge@<pin>` and each
// scaffolded workflow ran `go install …/cmd/forge@<version>`: on a fresh
// machine or runner that downloads about 1.5 GB of modules and links a
// 250 MB forge. Since v1.20.0 both run scripts/forge.sh, which fetches the
// pin's signed release binary (about 60 MB), verifies it and caches it, and
// builds from source only a version no release serves. Both files are the
// project's (the Taskfile a Tier-2 starter, the workflows scaffold-once), so
// these carry the change into a project scaffolded earlier, and write
// scripts/forge.sh beside the file they rewrite when it is missing.

// ForgeScriptPath is the launcher the rewritten Taskfile and workflows run.
const ForgeScriptPath = "scripts/forge.sh"

// forgeScriptTemplate is its project template.
const forgeScriptTemplate = "forge.sh"

func init() {
	registerTemplateFix(templateFix{
		name:    "taskfile-forge-release-binary",
		version: "v1.24.0",
		short:   "Make the Taskfile's FORGE run the pinned forge's signed release binary through scripts/forge.sh instead of compiling forge with go run",
		long: `Point an edited Taskfile.yml's FORGE at scripts/forge.sh.

Until v1.20.0 FORGE ran 'go run github.com/reliant-labs/forge/cmd/forge@<pin>',
which on a fresh machine downloads about 1.5 GB of modules and compiles a
250 MB forge before the first task runs. Since v1.20.0 it runs
'sh scripts/forge.sh', which downloads the pin's signed release binary (about
60 MB), verifies it against the checksums signed for that release, caches it
where forge keeps pinned forges, and builds from source only a version no
release serves. Windows, which has no sh, keeps 'go run'.

This rewrites FORGE when its last branch is still the template's
'go run …@{{$pin}}', updates the comment above it when that is still the
template's, and writes scripts/forge.sh when the project has none. A FORGE
edited past that shape is listed, not rewritten.`,
		candidates: globCandidates("Taskfile.yml"),
		ready:      templateContains(templates.ProjectTemplates(), "Taskfile.yml.tmpl", `sh "{{.ROOT_DIR}}/scripts/forge.sh"`),
		tier2:      true,
		rewrite:    rewriteTaskfileForgeReleaseBinary,
		companions: []string{ForgeScriptPath},
	})
	registerTemplateFix(templateFix{
		name:    "ci-forge-release-binary",
		version: "v1.24.0",
		short:   "Make the scaffolded workflows install forge's signed release binary through scripts/forge.sh instead of compiling it with go install",
		long: `Replace the workflows' 'go install "$forge/cmd/forge@${v}"'.

Every scaffolded workflow that runs forge (ci.yml, deploy.yml, release.yml,
build-images.yml, e2e.yml, pgo-refresh.yml) installed the version it chose by
compiling it, about 1.5 GB of modules per cold runner. Since v1.20.0 it runs
scripts/forge.sh, which downloads that version's signed release binary (about
60 MB), verifies it, and builds from source only a version no release serves,
then copies it to where 'go install' put forge.

This replaces each such line in .github/workflows/*.yml, keeping its indent,
and writes scripts/forge.sh when the project has none.`,
		candidates: globCandidates(".github/workflows/*.yml", ".github/workflows/*.yaml"),
		ready:      func() bool { return strings.Contains(templates.InstallForgeRelease, ForgeScriptPath) },
		rewrite:    rewriteCIForgeReleaseBinary,
		companions: []string{ForgeScriptPath},
	})
	registerTemplateFix(templateFix{
		name:    "forge-script-failed-download",
		version: "v1.50.0",
		short:   "Make scripts/forge.sh notice a failed download that curl reports as a success, and build the pin from source",
		long: `Check the downloaded file, not only curl's exit code, in scripts/forge.sh.

curl 8.14.1, which macOS ships, exits 0 on a failed download (a 404, a refused
connection) when --retry is set. scripts/forge.sh then went on without the file
and stopped at "checksums.txt has no entry for forge_<os>_<arch>.tar.gz" instead
of building the pin from source. Nothing unverified was ever installed.

This rewrites the script's curl line when it is still the template's. One edited
past that shape is listed, not rewritten.`,
		candidates: globCandidates(ForgeScriptPath),
		ready:      templateContains(templates.ProjectTemplates(), forgeScriptTemplate, forgeScriptFetchChecked),
		tier2:      true,
		rewrite:    rewriteForgeScriptFetch,
	})
}

// scripts/forge.sh's curl download before and after v1.50.0.
const (
	forgeScriptFetchUnchecked = `    curl -fsSL --proto-redir =https --retry 3 -o "$2" "$1"` + "\n"
	forgeScriptFetchChecked   = `    # curl 8.14.1 (macOS ships it) exits 0 on a failed download when --retry
    # is set, so the file is the proof, not the exit code.
    curl -fsSL --proto-redir =https --retry 3 -o "$2" "$1" && [ -s "$2" ]` + "\n"
)

// forgeScriptCurlRetry is a curl download with --retry that nothing on its
// line checks.
var forgeScriptCurlRetry = regexp.MustCompile(`(?m)^[ \t]*curl [^\n&|]*--retry [^\n&|]*$`)

func rewriteForgeScriptFetch(_ string, src []byte) (out []byte, note, next string) {
	s := string(src)
	if strings.Count(s, forgeScriptFetchUnchecked) == 1 {
		return []byte(strings.Replace(s, forgeScriptFetchUnchecked, forgeScriptFetchChecked, 1)),
			"a download curl wrongly reports as a success (8.14.1 with --retry) is a failed one", ""
	}
	if forgeScriptCurlRetry.MatchString(s) {
		return nil, "", "its curl download uses --retry, with which curl 8.14.1 exits 0 on a failure; " +
			"check the file as well: append `&& [ -s \"$2\" ]` to that line"
	}
	return nil, "", ""
}

// The FORGE var's last branch before and after v1.20.0, as all three
// Taskfile templates (service, cli, library) render it.
const (
	taskfileForgeGoRun   = `{{else}}go run github.com/reliant-labs/forge/cmd/forge@{{$pin}}{{end}}'`
	taskfileForgeRelease = `{{else if eq OS "windows"}}go run github.com/reliant-labs/forge/cmd/forge@{{$pin}}{{else}}sh "{{.ROOT_DIR}}/scripts/forge.sh"{{end}}'`
)

// taskfileForgeNote is the paragraph the templates now carry about how FORGE
// gets the pin.
const taskfileForgeNote = `  #
  # scripts/forge.sh runs the pin's signed release binary, downloaded and
  # verified once per machine (about 60 MB), and builds the pin from source
  # only when no release serves it (a pseudo-version). Windows has no sh, so
  # there FORGE is ` + "`go run module@version`" + `, which builds the pinned forge once
  # (about 1.5 GB of modules) and then reuses the cached executable.
`

// taskfileForgeComments maps the comment lines each Taskfile template ended
// its FORGE paragraph with before v1.20.0 (the service template wraps them
// differently from the cli and library ones) to what replaces them.
var taskfileForgeComments = [][2]string{
	{
		"  # templates the project did not pin. `go run module@version` builds the\n  # pinned forge once and then reuses the cached executable.\n",
		"  # templates the project did not pin.\n" + taskfileForgeNote,
	},
	{
		"  # with templates the project did not pin. `go run module@version` builds\n  # the pinned forge once and then reuses the cached executable.\n",
		"  # with templates the project did not pin.\n" + taskfileForgeNote,
	},
}

const taskfileCaptureLegacy = `        sh: 'case "{{.FORGE}}" in "go run "*) forge test capture --no-record --help >/dev/null 2>&1 && echo forge || echo "{{.FORGE}}";; *) echo "{{.FORGE}}";; esac'` + "\n"

const taskfileCaptureQuoted = "        sh: >-\n" +
	`          f={{.FORGE | shellQuote}}; case "$f" in "go run "*) forge test capture --no-record --help >/dev/null 2>&1 && echo forge || printf "%s\n" "$f";; *) printf "%s\n" "$f";; esac` + "\n"

var taskfileForgeLine = regexp.MustCompile(`(?m)^  FORGE: .*$`)

func rewriteTaskfileForgeReleaseBinary(_ string, src []byte) (out []byte, note, next string) {
	s := string(src)
	loc := taskfileForgeLine.FindStringIndex(s)
	if loc == nil {
		return nil, "", ""
	}
	line := s[loc[0]:loc[1]]
	if strings.Contains(line, "scripts/forge.sh") {
		if strings.Contains(s, taskfileCaptureLegacy) {
			return []byte(strings.Replace(s, taskfileCaptureLegacy, taskfileCaptureQuoted, 1)), "preserve FORGE's shell quoting in test:short's CAPTURE", ""
		}
		return nil, "", ""
	}
	if !strings.Contains(line, "go run github.com/reliant-labs/forge/cmd/forge@") {
		return nil, "", ""
	}
	if !strings.HasSuffix(line, taskfileForgeGoRun) {
		return nil, "", "FORGE runs `go run github.com/reliant-labs/forge/cmd/forge@<pin>`, in a shape this fix does not recognise; " +
			"make its `go run …@{{$pin}}` branch `{{if eq OS \"windows\"}}go run …@{{$pin}}{{else}}sh \"{{.ROOT_DIR}}/scripts/forge.sh\"{{end}}` " +
			"(`forge project upgrade --check Taskfile.yml` shows the template's whole FORGE)"
	}
	s = s[:loc[0]] + strings.TrimSuffix(line, taskfileForgeGoRun) + taskfileForgeRelease + s[loc[1]:]
	s = strings.Replace(s, taskfileCaptureLegacy, taskfileCaptureQuoted, 1)
	for _, c := range taskfileForgeComments {
		if strings.Count(s, c[0]) == 1 {
			s = strings.Replace(s, c[0], c[1], 1)
			break
		}
	}
	return []byte(s), "FORGE runs the pinned forge's signed release binary through scripts/forge.sh instead of `go run …@<pin>` (Windows keeps go run)", ""
}

func rewriteCIForgeReleaseBinary(_ string, src []byte) (out []byte, note, next string) {
	out, ok := templates.UpgradeForgeInstall(src)
	if !ok {
		return nil, "", ""
	}
	return out, "installs forge's signed release binary through scripts/forge.sh instead of `go install …/cmd/forge@${v}`", ""
}

// ensureCompanions writes each companion (a project template, at its
// project-relative path) a rewrite now depends on, when the project lacks it.
// A companion the project disowned, or one outside the run's scope, is listed
// for the user rather than written.
func ensureCompanions(root string, opts Options, rels []string, rep *Report) error {
	cs, err := checksums.Load(root)
	if err != nil {
		return fmt.Errorf("read forge's ownership state: %w", err)
	}
	for _, rel := range rels {
		note, next, err := ensureCompanion(root, rel, opts.Write, !opts.Scope.Contains(rel) || cs.IsDisowned(rel))
		if err != nil {
			return err
		}
		if note != "" {
			rep.Rewrites = append(rep.Rewrites, rel+": "+note)
		}
		if next != "" {
			rep.Next = append(rep.Next, rel+": "+next)
		}
	}
	return nil
}

// EnsureForgeScript writes scripts/forge.sh into the project at root when it
// has none, for a codemod outside this package whose rewrite runs it. note is
// the report line ("" when the file was already there).
func EnsureForgeScript(root string, write bool) (note string, err error) {
	note, _, err = ensureCompanion(root, ForgeScriptPath, write, false)
	if note != "" {
		note = ForgeScriptPath + ": " + note
	}
	return note, err
}

func ensureCompanion(root, rel string, write, listOnly bool) (note, next string, err error) {
	local := filepath.FromSlash(rel)
	if !filepath.IsLocal(local) {
		return "", "", fmt.Errorf("companion %s: path is not project-local", rel)
	}
	root, err = filepath.EvalSymlinks(root)
	if err != nil {
		return "", "", err
	}
	// Like templateFixFile, do not follow a symlink beneath the resolved
	// project root. Missing parents are safe to create; existing ones must
	// be directories owned by this project.
	parent := root
	parts := strings.Split(filepath.Clean(local), string(filepath.Separator))
	for _, part := range parts[:len(parts)-1] {
		parent = filepath.Join(parent, part)
		info, statErr := os.Lstat(parent)
		if os.IsNotExist(statErr) {
			break
		}
		if statErr != nil {
			return "", "", statErr
		}
		if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			return "", "", fmt.Errorf("companion %s: refusing non-directory or symlinked parent %s", rel, parent)
		}
	}
	abs := filepath.Join(root, local)
	if _, err := os.Lstat(abs); err == nil || !os.IsNotExist(err) {
		return "", "", err
	}
	if listOnly {
		return "", "the rewritten files run it and it is missing: `forge project rescaffold " + rel + "` adds it", nil
	}
	tmpl := rel
	if rel == ForgeScriptPath {
		tmpl = forgeScriptTemplate
	}
	body, err := templates.ProjectTemplates().Get(tmpl)
	if err != nil {
		return "", "", fmt.Errorf("companion %s: %w", rel, err)
	}
	if stamped, ok := checksums.Stamp(rel, body); ok {
		body = stamped
	}
	if write {
		if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
			return "", "", err
		}
		if err := atomicfile.WriteFile(abs, body, 0o755); err != nil {
			return "", "", err
		}
		checksums.MarkWrittenThisRun(rel)
	}
	return "added (the rewritten files run it)", "", nil
}
