package cli

import (
	"bufio"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
	"text/template/parse"

	"github.com/spf13/cobra"
	"golang.org/x/mod/semver"

	"github.com/reliant-labs/forge/internal/buildinfo"
	"github.com/reliant-labs/forge/internal/templates"
)

// TestScaffoldTemplatesRunOnlyReleasedForgeCommands: every forge command a
// scaffold template RUNS — a Taskfile task, a CI step, an air pre-build hook —
// exists in the forge the scaffolded project pins.
//
// The pin is not always this binary. A forge built from a checkout is on no
// module proxy, so `forge project new` pins forge_version to the newest
// release its source descends from (buildinfo.PublishedFloor: the VERSION
// file), and the project's Taskfile (`go run …/cmd/forge@<forge_version>`)
// and CI run that release. A template that calls a command newer than the
// release breaks every project such a forge scaffolds: the Taskfile once ran
// `forge project frontends`, which the pinned release did not have (#1374).
//
// So each invocation is checked twice, offline:
//
//  1. against THIS binary's command tree (NewRootCmd, hidden commands and
//     aliases included): the command exists, and a command group is given
//     one of its subcommands;
//  2. against testdata/released_commands.txt, the command tree of a release
//     (scripts/released-commands.sh writes it from the release's own source):
//     the command existed in the release a checkout build pins.
//
// The released file may name an OLDER release than VERSION (it is refreshed
// by hand, after a release a template wants to use): that only makes check 2
// stricter. It may never name a newer one.
//
// A command newer than that release may still be RUN by a template inside
// `{{if .ForgeAtLeast "vX.Y.Z"}}` (templates.BuildImagesWorkflowData), which
// renders it only for a project whose pinned forge is at least vX.Y.Z, the
// first release with the command. Such an invocation must still exist in
// this binary (check 1); check 2 is replaced by guardedInvocationProblem.
//
// Not checked here: flags (the trees record commands only); comments, which
// nothing executes; a `forge <word>` whose first word is no forge command at
// all, which in a run file is prose too (a YAML desc, a step name); and
// Markdown. The scaffolded Markdown's code is
// TestScaffoldMarkdownNamesOnlyReleasedForgeCommands', and a skill's is
// TestSkillsForgeCommandReferencesExist's (internal/templates), against the
// binary that serves it.
func TestScaffoldTemplatesRunOnlyReleasedForgeCommands(t *testing.T) {
	tree := forgeCommandTree(newTestRootCmd(t))
	releasedVersion, released := readReleasedCommands(t)

	if problem := releasedSnapshotProblem(releasedVersion, buildinfo.PublishedFloor()); problem != "" {
		t.Fatal(problem)
	}

	invocations := scaffoldTemplateForgeInvocations(t)
	if len(invocations) < 20 {
		t.Fatalf("found only %d forge invocations in the scaffold templates; the scan has stopped seeing them", len(invocations))
	}
	var problems []string
	for _, inv := range invocations {
		// A first word that is no forge command at all is prose in a
		// string ("everything forge generates", "Name: forge setup
		// client"), not an invocation. What a template gets wrong is the
		// path below a real command — `forge project frontends`.
		if _, ok := tree["forge "+inv.words[0]]; !ok {
			continue
		}
		problem := releasedInvocationProblem(inv.words, tree, released, releasedVersion)
		if inv.guard != "" {
			problem = guardedInvocationProblem(inv.words, tree, released, releasedVersion, buildinfo.PublishedFloor(), inv.guard)
		}
		if problem != "" {
			problems = append(problems, fmt.Sprintf("%s:%d: %s\n      %s", inv.file, inv.line, problem, strings.TrimSpace(inv.text)))
		}
	}
	if len(problems) > 0 {
		t.Errorf("scaffold templates run forge commands the pinned forge does not have:\n  %s", strings.Join(problems, "\n  "))
	}
}

// TestScaffoldMarkdownNamesOnlyReleasedForgeCommands is the same two checks
// for the forge commands the Markdown a scaffold writes names as code
// (scaffoldMarkdownForgeInvocations): reliant.md, the framework guide an agent
// reads every turn, tells it to run `reliant forge project shapes --grep`, and
// the agent runs that under the forge the project pins — the release a
// checkout build pins, which must have the command.
//
// Unlike a run file's, a code span's first word is checked too: `forge
// frobnicate` in code is a command that does not exist, not prose.
func TestScaffoldMarkdownNamesOnlyReleasedForgeCommands(t *testing.T) {
	tree := forgeCommandTree(newTestRootCmd(t))
	releasedVersion, released := readReleasedCommands(t)

	invocations := scaffoldMarkdownForgeInvocations(t)
	if len(invocations) < 20 {
		t.Fatalf("found only %d forge commands in the scaffold Markdown; the scan has stopped seeing them", len(invocations))
	}
	var problems []string
	for _, inv := range invocations {
		problem := releasedInvocationProblem(inv.words, tree, released, releasedVersion)
		if inv.guard != "" {
			problem = guardedInvocationProblem(inv.words, tree, released, releasedVersion, buildinfo.PublishedFloor(), inv.guard)
		}
		if problem != "" {
			problems = append(problems, fmt.Sprintf("%s:%d: %s\n      %s", inv.file, inv.line, problem, strings.TrimSpace(inv.text)))
		}
	}
	if len(problems) > 0 {
		t.Errorf("scaffold Markdown names forge commands the pinned forge does not have:\n  %s", strings.Join(problems, "\n  "))
	}
}

// The Markdown scan reads code spans and shell-fenced blocks, and nothing
// else.
func TestMarkdownCodeRegions(t *testing.T) {
	lines := []string{
		"Run `reliant forge lint --scope x` first; forge generate in prose is not read.",
		"```bash",
		"# forge frobnicate: a comment",
		"forge env up dev",
		"```",
		"after the fence, forge nothing",
		"```",
		"forge.yaml   ← forge never rewrites it",
		"```",
		"```yaml",
		"run: forge generate",
		"```",
	}
	var got []string
	extract := markdownLineCode()
	for _, l := range lines {
		got = append(got, extract(l)...)
	}
	want := []string{"reliant forge lint --scope x", "forge env up dev"}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("code regions = %q; want %q", got, want)
	}
}

func TestMarkdownTemplateInvocations(t *testing.T) {
	leaf := forgeCommand{runs: true, takesArgs: true}
	tree := map[string]forgeCommand{
		"forge project": {}, "forge project new": leaf, "forge project frontends": leaf,
	}
	released := map[string]bool{"forge project": true, "forge project new": true}
	for _, cli := range []string{"{{.CLI}}", "{{ .CLI }}", "forge", "{{.FORGE}}"} {
		for _, fence := range []bool{false, true} {
			for _, c := range []struct {
				words, guard, want string
			}{
				{"frobnicate", "", "is not a forge command"},
				{"project nope", "", "has no subcommand"},
				{"project frontends", "", "is not in forge v1.0.15"},
				{"project new demo", "", ""},
				{"project frontends", "v1.10.0", ""},
				{"frobnicate", "v1.10.0", "is not a forge command"},
			} {
				t.Run(fmt.Sprintf("%s/fence=%v/%s/guard=%s", cli, fence, c.words, c.guard), func(t *testing.T) {
					command := cli + " " + c.words
					body := "intro\n"
					if c.guard != "" {
						body += "{{if .ForgeAtLeast " + fmt.Sprintf("%q", c.guard) + "}}\n"
					}
					line := strings.Count(body, "\n") + 1
					if fence {
						body += "```sh\n" + command + "\n```\n"
						line++
					} else {
						body += "Run `" + command + "` now.\n"
					}
					if c.guard != "" {
						body += "{{end}}\n"
					}
					got := scanTemplateForgeInvocations(t, "fixture.md.tmpl", body, markdownLineCode())
					if len(got) != 1 {
						t.Fatalf("invocations = %v; want one", got)
					}
					inv := got[0]
					if inv.file != "fixture.md.tmpl" || inv.line != line || inv.guard != c.guard || !strings.Contains(inv.text, command) || strings.Join(inv.words, " ") != c.words {
						t.Fatalf("invocation = %+v; want line %d, guard %q, command %q", inv, line, c.guard, command)
					}
					problem := releasedInvocationProblem(inv.words, tree, released, "v1.0.15")
					if inv.guard != "" {
						problem = guardedInvocationProblem(inv.words, tree, released, "v1.0.15", "v1.8.0", inv.guard)
					}
					if (problem == "") != (c.want == "") || !strings.Contains(problem, c.want) {
						t.Errorf("problem = %q; want a problem containing %q", problem, c.want)
					}
				})
			}
		}
	}
}

// The resolver itself, on the case that motivated the test and its kin.
func TestResolveForgeInvocation(t *testing.T) {
	leaf, group := forgeCommand{runs: true, takesArgs: true}, forgeCommand{}
	tree := map[string]forgeCommand{
		"forge project":     {runs: true}, // runnable, but its Use declares no argument
		"forge project new": leaf, "forge generate": leaf, "forge obs": group,
		"forge obs issue": leaf, "forge obs issue resolve": leaf, // issue <id> [env] has subcommands too
		"forge cluster": group,
	}
	for _, c := range []struct {
		words      string
		path, want string // want: a substring of the problem; "" is none
	}{
		{"generate --no-cache", "forge generate", ""},
		{"project new demo", "forge project new", ""},
		{"obs issue ISS-1 prod", "forge obs issue", ""},
		{"obs issue resolve ISS-1", "forge obs issue resolve", ""},
		{"project frontends", "forge project", "has no subcommand \"frontends\""},
		{"cluster", "forge cluster", "is a command group"},
		{"obs nope", "forge obs", "has no subcommand \"nope\""},
		{"frobnicate now", "forge", "is not a forge command"},
	} {
		got, problem := resolveForgeInvocation(strings.Fields(c.words), tree)
		if got != c.path || (c.want == "") != (problem == "") || !strings.Contains(problem, c.want) {
			t.Errorf("resolve(%q) = %q, %q; want %q, a problem containing %q", c.words, got, problem, c.path, c.want)
		}
	}
}

// The release check rejects a command this binary has but the release lacks,
// and a snapshot newer than the release this source descends from.
func TestReleasedCommandChecks(t *testing.T) {
	leaf := forgeCommand{runs: true, takesArgs: true}
	tree := map[string]forgeCommand{
		"forge project": {runs: true}, "forge project new": leaf, "forge project frontends": leaf,
	}
	released := map[string]bool{"forge project": true, "forge project new": true}
	for _, c := range []struct {
		words, want string // want: a substring of the problem; "" is none
	}{
		{"project new demo", ""},
		{"project frontends", "`forge project frontends` is not in forge v1.0.15"},
		{"project nope", "has no subcommand \"nope\""}, // the resolver's problem wins
	} {
		problem := releasedInvocationProblem(strings.Fields(c.words), tree, released, "v1.0.15")
		if (c.want == "") != (problem == "") || !strings.Contains(problem, c.want) {
			t.Errorf("releasedInvocationProblem(%q) = %q; want a problem containing %q", c.words, problem, c.want)
		}
	}

	for _, c := range []struct {
		snapshot, floor string
		bad             bool
	}{
		{"v1.0.15", "v1.0.15", false},
		{"v1.0.14", "v1.0.15", false}, // older: only stricter
		{"v1.0.16", "v1.0.15", true},  // newer than the pinned release
		{"", "v1.0.15", true},
		{"1.0.15", "v1.0.15", true},
	} {
		if got := releasedSnapshotProblem(c.snapshot, c.floor); (got != "") != c.bad {
			t.Errorf("releasedSnapshotProblem(%q, %q) = %q; want a problem: %v", c.snapshot, c.floor, got, c.bad)
		}
	}
}

// A command newer than the snapshot is accepted only inside a ForgeAtLeast
// guard naming a release after the floor, and only real control flow counts
// as a guard.
func TestGuardedInvocations(t *testing.T) {
	leaf := forgeCommand{runs: true, takesArgs: true}
	tree := map[string]forgeCommand{"forge vuln": {}, "forge vuln scan": leaf, "forge env": {}, "forge env build": leaf}
	released := map[string]bool{"forge env": true, "forge env build": true}
	for _, c := range []struct {
		words, guard, want string // want: a substring of the problem; "" is none
	}{
		{"vuln scan --image x", "v1.10.0", ""},              // a release after the floor
		{"env build prod", "v1.2.0", ""},                    // released anyway
		{"vuln scan", "v1.5.0", ""},                         // at or before the floor, newer than the snapshot: unchecked
		{"vuln scan", "v1.0.10", "is not in forge v1.0.15"}, // the snapshot covers the guard and lacks it
		{"vuln nope", "v1.10.0", "has no subcommand"},       // check 1 still applies
		{"vuln scan", "latest", "not a release version"},
	} {
		problem := guardedInvocationProblem(strings.Fields(c.words), tree, released, "v1.0.15", "v1.8.0", c.guard)
		if (c.want == "") != (problem == "") || !strings.Contains(problem, c.want) {
			t.Errorf("guardedInvocationProblem(%q, guard %q) = %q; want a problem containing %q", c.words, c.guard, problem, c.want)
		}
	}

	body := "a: forge env build\n" +
		"{{- if .ForgeAtLeast \"v1.10.0\"}}\n" +
		"b: forge vuln scan\n" +
		"{{- if .ForgeAtLeast \"v1.11.0\"}}\n" +
		"c: forge vuln scan\n" +
		"{{- end}}\n" +
		"{{- else}}\n" +
		"d: trivy\n" +
		"{{- end}}\n" +
		"{{- if not (.ForgeAtLeast \"v1.10.0\")}}\n" +
		"e: forge vuln scan\n" +
		"{{- end}}\n" +
		"{{/* f: forge vuln scan */}}\n"
	got := forgeGuardedLines(t, "t", body)
	want := map[int]string{3: "v1.10.0", 5: "v1.11.0"}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("forgeGuardedLines = %v; want %v", got, want)
	}
}

// releasedSnapshotProblem reports why a snapshot of release snapshot cannot
// stand for floor, the release this source descends from: it must be a valid
// version no newer than floor.
func releasedSnapshotProblem(snapshot, floor string) string {
	if !semver.IsValid(snapshot) || (semver.IsValid(floor) && semver.Compare(snapshot, floor) > 0) {
		return fmt.Sprintf("testdata/released_commands.txt describes forge %q, but this source descends from release %q "+
			"(internal/buildinfo/VERSION): the file must describe that release or an older one. "+
			"Regenerate it: scripts/released-commands.sh", snapshot, floor)
	}
	return ""
}

// releasedInvocationProblem resolves words against this binary's tree, then
// requires the resolved command to be in released, the command paths of
// releasedVersion.
func releasedInvocationProblem(words []string, tree map[string]forgeCommand, released map[string]bool, releasedVersion string) string {
	cmdPath, problem := resolveForgeInvocation(words, tree)
	if problem == "" && !released[cmdPath] {
		problem = fmt.Sprintf("`%s` is not in forge %s, the release a forge built from this checkout pins "+
			"(buildinfo.PublishedFloor), so a project it scaffolds would run a forge without it. "+
			"Use the command in templates once a release ships it, then refresh "+
			"testdata/released_commands.txt with scripts/released-commands.sh", cmdPath, releasedVersion)
	}
	return problem
}

// guardedInvocationProblem is the release check for an invocation a template
// renders only under `{{if .ForgeAtLeast guard}}`, i.e. only for a project
// pinned to guard or later. The command must exist in this binary, and in
// guard: it does when the released snapshot already lists it, or when guard
// is a release after floor (the release this source descends from), which
// will be cut from this source or a later one and so has every command it
// has (v1 never removes a command). A guard at or before floor names a
// release this source already descends from: only a snapshot of guard or a
// later release can vouch for it, so a snapshot older than guard leaves it
// as it was accepted when it was written.
func guardedInvocationProblem(words []string, tree map[string]forgeCommand, released map[string]bool, releasedVersion, floor, guard string) string {
	cmdPath, problem := resolveForgeInvocation(words, tree)
	switch {
	case problem != "" || released[cmdPath]:
		return problem
	case !semver.IsValid(guard):
		return fmt.Sprintf("`%s` is guarded by ForgeAtLeast %q, which is not a release version", cmdPath, guard)
	case semver.IsValid(floor) && semver.Compare(guard, floor) > 0:
		return ""
	case semver.Compare(releasedVersion, guard) < 0:
		return ""
	}
	return fmt.Sprintf("`%s` is guarded by ForgeAtLeast %s, but is not in forge %s (testdata/released_commands.txt), "+
		"a release at or after the guard: name the first release that has the command", cmdPath, guard, releasedVersion)
}

// forgeGuardedLines maps each line of a template body (1-based) that only
// ever renders inside `{{if .ForgeAtLeast "vX.Y.Z"}}` to the newest such
// guard around it. It reads the body's own parse tree, so a guard is the
// template's real control flow, not a comment; a line that also carries
// text outside the guard is not guarded.
func forgeGuardedLines(t *testing.T, name, body string) map[int]string {
	t.Helper()
	tr := parse.New(name)
	tr.Mode = parse.SkipFuncCheck
	set := map[string]*parse.Tree{}
	if _, err := tr.Parse(body, "", "", set); err != nil {
		t.Fatalf("parse %s: %v", name, err)
	}
	lineOf := func(pos int) int { return strings.Count(body[:pos], "\n") + 1 }
	guarded, unguarded := map[int]string{}, map[int]bool{}
	var walk func(n parse.Node, guard string)
	walk = func(n parse.Node, guard string) {
		switch n := n.(type) {
		case *parse.ListNode:
			if n == nil {
				return
			}
			for _, c := range n.Nodes {
				walk(c, guard)
			}
		case *parse.TextNode:
			// The newline that ends an action's own line is not on the
			// lines the text carries.
			text := strings.TrimLeft(string(n.Text), "\n")
			start := int(n.Pos) + len(n.Text) - len(text)
			for l := lineOf(start); l <= lineOf(start+len(text)); l++ {
				if guard == "" {
					unguarded[l] = true
				} else if g, ok := guarded[l]; !ok || semver.Compare(guard, g) > 0 {
					guarded[l] = guard
				}
			}
		case *parse.IfNode:
			inner := guard
			if g := forgeAtLeastGuard(n.Pipe); g != "" && (inner == "" || semver.Compare(g, inner) > 0) {
				inner = g
			}
			walk(n.List, inner)
			walk(n.ElseList, guard)
		case *parse.RangeNode:
			walk(n.List, guard)
			walk(n.ElseList, guard)
		case *parse.WithNode:
			walk(n.List, guard)
			walk(n.ElseList, guard)
		}
	}
	for _, tree := range set {
		walk(tree.Root, "")
	}
	for l := range unguarded {
		delete(guarded, l)
	}
	return guarded
}

// forgeAtLeastGuard returns vX.Y.Z when pipe is exactly `.ForgeAtLeast
// "vX.Y.Z"`, and "" for anything else (a negation, an `or`, a variable).
func forgeAtLeastGuard(pipe *parse.PipeNode) string {
	if pipe == nil || len(pipe.Decl) != 0 || len(pipe.Cmds) != 1 || len(pipe.Cmds[0].Args) != 2 {
		return ""
	}
	field, ok := pipe.Cmds[0].Args[0].(*parse.FieldNode)
	if !ok || len(field.Ident) != 1 || field.Ident[0] != "ForgeAtLeast" {
		return ""
	}
	if release, ok := pipe.Cmds[0].Args[1].(*parse.StringNode); ok {
		return release.Text
	}
	return ""
}

// forgeCommand is what the resolver needs to know of one command.
type forgeCommand struct {
	// runs: invoked alone, it does something (a group with no Run prints
	// its help and exits).
	runs bool
	// takesArgs: a word after it that is no subcommand is its argument.
	// A command with subcommands takes arguments only when its Use
	// declares them ("issue <id> [env]"); otherwise cobra takes the word
	// for a subcommand it does not have.
	takesArgs bool
}

// forgeCommandTree is every command path of root ("forge a b", aliases
// included, help and completion left out).
func forgeCommandTree(root *cobra.Command) map[string]forgeCommand {
	tree := map[string]forgeCommand{}
	var walk func(c *cobra.Command, prefix string)
	walk = func(c *cobra.Command, prefix string) {
		for _, child := range c.Commands() {
			if child.Name() == "help" || child.Name() == "completion" {
				continue
			}
			takesArgs := child.Runnable() && (!child.HasSubCommands() || len(strings.Fields(child.Use)) > 1)
			for _, name := range append([]string{child.Name()}, child.Aliases...) {
				p := prefix + " " + name
				tree[p] = forgeCommand{runs: child.Runnable(), takesArgs: takesArgs}
				walk(child, p)
			}
		}
	}
	walk(root, "forge")
	return tree
}

// resolveForgeInvocation walks words (what follows `forge`) down tree as far
// as they name commands; the rest are the command's arguments. It reports a
// problem when the first word is no command, when the walk stops on a command
// whose next word can be neither a subcommand nor an argument, and when it
// ends on a group that does nothing when run alone.
func resolveForgeInvocation(words []string, tree map[string]forgeCommand) (cmdPath, problem string) {
	cmdPath = "forge"
	i := 0
	for ; i < len(words); i++ {
		if _, ok := tree[cmdPath+" "+words[i]]; !ok {
			break
		}
		cmdPath += " " + words[i]
	}
	cmd := tree[cmdPath]
	switch {
	case cmdPath == "forge":
		return cmdPath, fmt.Sprintf("`forge %s` is not a forge command", words[0])
	case i < len(words) && !cmd.takesArgs:
		return cmdPath, fmt.Sprintf("`%s %s`: %s has no subcommand %q", cmdPath, words[i], cmdPath, words[i])
	case i == len(words) && !cmd.runs:
		return cmdPath, fmt.Sprintf("`%s` is a command group, not a command", cmdPath)
	}
	return cmdPath, ""
}

// readReleasedCommands reads testdata/released_commands.txt: the release it
// describes (its first line, "# forge vX.Y.Z: …") and its command paths.
func readReleasedCommands(t *testing.T) (string, map[string]bool) {
	t.Helper()
	f, err := os.Open(filepath.Join("testdata", "released_commands.txt"))
	if err != nil {
		t.Fatalf("%v: write it with scripts/released-commands.sh", err)
	}
	defer f.Close()
	var version string
	paths := map[string]bool{}
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		switch {
		case line == "":
		case strings.HasPrefix(line, "#"):
			if version == "" {
				if rest, ok := strings.CutPrefix(line, "# forge "); ok {
					version, _, _ = strings.Cut(rest, ":")
				}
			}
		default:
			paths[line] = true
		}
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}
	return version, paths
}

// forgeInvocation is one `forge …` a template runs.
type forgeInvocation struct {
	file  string
	line  int
	text  string
	words []string
	// guard is the ForgeAtLeast release the invocation renders under, or
	// "" (forgeGuardedLines).
	guard string
}

// forgeInvocationRE finds `forge <words>` (or the Taskfile's {{.FORGE}} or
// framework guide's {{.CLI}}) as a command, not as part of a path or a longer
// name (cmd/forge@…, forge.yaml, forge-deploy).
var forgeInvocationRE = regexp.MustCompile("(?:^|[\\s;|&(`\"'=])(?:forge|\\{\\{\\s*\\.(?:FORGE|CLI)\\s*\\}\\})((?:[ \\t]+[a-z][a-z0-9-]*)+)")

// templateRawAction is a Go-template action that prints a raw string — how a
// template whose output is itself templated (a Taskfile) writes a literal
// {{…}}: {{`{{.FORGE}}`}} renders as {{.FORGE}}.
var templateRawAction = regexp.MustCompile("\\{\\{-?\\s*`([^`]*)`\\s*-?\\}\\}")

// scaffoldTemplateForgeInvocations scans the templates whose content is RUN
// — Taskfiles, CI workflows and actions, compose and air configs, shell
// scripts, Dockerfiles — for forge invocations, skipping comment lines.
// Templates whose forge mentions are prose (Go, KCL, TypeScript, skills) are
// not scanned; Markdown's commands are scaffoldMarkdownForgeInvocations'.
func scaffoldTemplateForgeInvocations(t *testing.T) []forgeInvocation {
	t.Helper()
	return scanScaffoldTemplates(t, templateIsRun, func() func(string) []string {
		return func(line string) []string {
			if strings.HasPrefix(strings.TrimSpace(line), "#") {
				return nil
			}
			return []string{line}
		}
	})
}

// scaffoldMarkdownForgeInvocations scans the Markdown a scaffold writes into a
// project — reliant.md (the framework guide agents read every turn), the
// README, CONTRIBUTING, runbooks, agent pointers — for the forge commands it
// names as code: inline code spans and the lines of shell-fenced blocks
// (```bash, sh, shell, console, zsh), never the prose around them, which
// nothing runs and which a parser would misread. A fence of another language,
// or none, is a diagram or a file's contents (reliant.md's layout tree says
// "forge never rewrites it"), and a line that starts with # in a shell fence
// is a comment: neither is read.
// Skills are not scanned: the binary serves them (`forge skill load`), so
// they describe that binary's commands, which TestSkillsForgeCommandReferencesExist
// (internal/templates) checks; the project's Markdown is rendered once and
// read under whatever forge the project pins.
func scaffoldMarkdownForgeInvocations(t *testing.T) []forgeInvocation {
	t.Helper()
	return scanScaffoldTemplates(t, templateIsMarkdown, markdownLineCode)
}

// markdownLineCode returns the code-region reader of one Markdown document:
// called on each line in order, it returns the line's code spans, or the
// line itself inside a shell-fenced block (a comment line there: nothing).
func markdownLineCode() func(line string) []string {
	inFence, shell := false, false
	return func(line string) []string {
		trimmed := strings.TrimSpace(line)
		if info, ok := strings.CutPrefix(trimmed, "```"); ok {
			inFence = !inFence
			lang, _, _ := strings.Cut(strings.TrimSpace(info), " ")
			shell = inFence && markdownShellFences[lang]
			return nil
		}
		if inFence {
			if !shell || strings.HasPrefix(trimmed, "#") {
				return nil
			}
			return []string{line}
		}
		var spans []string
		for _, m := range markdownCodeSpanRE.FindAllStringSubmatch(line, -1) {
			spans = append(spans, m[1])
		}
		return spans
	}
}

// markdownShellFences are the fence languages whose lines are commands.
var markdownShellFences = map[string]bool{"bash": true, "sh": true, "shell": true, "console": true, "zsh": true}

// markdownCodeSpanRE is an inline code span on one line.
var markdownCodeSpanRE = regexp.MustCompile("`([^`\\n]+)`")

// scanScaffoldTemplates finds the forge invocations in every scaffold template
// include accepts (by name, .tmpl and all), in the parts of each line that
// code returns: the text a template runs, or the code a document shows. Each
// file gets a fresh code() and calls it on every line in order, so it may
// carry state across lines (a fenced block).
func scanScaffoldTemplates(t *testing.T, include func(name string) bool, newCode func() func(line string) []string) []forgeInvocation {
	t.Helper()
	categories := map[string]templates.TemplateCategory{
		"project": templates.ProjectTemplates(), "frontend": templates.FrontendTemplates(),
		"deploy": templates.DeployTemplates(), "ingress": templates.IngressTemplates(),
		"test": templates.TestTemplates(), "internal-package": templates.InternalPkgTemplates(),
		"service": templates.ServiceTemplates(), "webhook": templates.WebhookTemplates(),
		"worker": templates.WorkerTemplates(), "worker-cron": templates.WorkerCronTemplates(),
		"operator": templates.OperatorTemplates(), "ci/github": templates.CITemplates("github"),
	}
	var out []forgeInvocation
	names := make([]string, 0, len(categories))
	for n := range categories {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, category := range names {
		cat := categories[category]
		files, err := cat.List("")
		if err != nil {
			t.Fatalf("list %s templates: %v", category, err)
		}
		for _, name := range files {
			if !include(name) {
				continue
			}
			body, err := cat.Get(name)
			if err != nil {
				t.Fatalf("read %s/%s: %v", category, name, err)
			}
			out = append(out, scanTemplateForgeInvocations(t, path.Join("internal/templates", category, name), string(body), newCode())...)
		}
	}
	return out
}

// scanTemplateForgeInvocations scans one template, retaining its source lines
// and guards for diagnostics and release checks.
func scanTemplateForgeInvocations(t *testing.T, name, body string, code func(string) []string) []forgeInvocation {
	t.Helper()
	unescape := strings.NewReplacer(`{{"{{"}}`, "{{", `{{"}}"}}`, "}}", `{{ "{{" }}`, "{{", `{{ "}}" }}`, "}}")
	text := templateRawAction.ReplaceAllString(unescape.Replace(body), "$1")
	if strings.Count(text, "\n") != strings.Count(body, "\n") {
		t.Fatalf("%s: unescaping changed its line count, so guarded lines cannot be mapped", name)
	}
	guards := forgeGuardedLines(t, name, body)
	var out []forgeInvocation
	for i, line := range strings.Split(text, "\n") {
		for _, part := range code(line) {
			for _, m := range forgeInvocationRE.FindAllStringSubmatch(part, -1) {
				out = append(out, forgeInvocation{
					file: name, line: i + 1, text: line,
					words: strings.Fields(m[1]), guard: guards[i+1],
				})
			}
		}
	}
	return out
}

// templateIsRun reports whether a template's content is executed in the
// scaffolded project, by its file name with any .tmpl suffix removed.
func templateIsRun(name string) bool {
	base := path.Base(strings.TrimSuffix(name, ".tmpl"))
	switch ext := path.Ext(base); {
	case ext == ".yml" || ext == ".yaml" || ext == ".toml" || ext == ".sh":
		return true
	case strings.HasPrefix(base, "Dockerfile") || base == "Makefile":
		return true
	}
	return false
}

// templateIsMarkdown reports whether a template is a Markdown document a
// scaffold writes into a project, skills aside (scaffoldMarkdownForgeInvocations).
func templateIsMarkdown(name string) bool {
	if strings.HasPrefix(name, "skills/") {
		return false
	}
	switch path.Ext(strings.TrimSuffix(name, ".tmpl")) {
	case ".md", ".mdc":
		return true
	}
	return false
}
