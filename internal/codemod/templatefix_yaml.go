package codemod

import (
	"regexp"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/reliant-labs/forge/internal/templates"
)

// templatefix_yaml.go — the template fixes to the Tier-2 YAML starters
// (Taskfile.yml, .golangci.yml). `forge project upgrade` replaces an unedited
// one whole; these carry the one fix into a copy the project has edited.

func init() {
	registerTemplateFix(templateFix{
		name:    "golangci-append-assign",
		version: "v1.24.0",
		short:   "Stop .golangci.yml flagging the append(buf[:0], src...) buffer-reuse idiom as gocritic appendAssign (forge#2920)",
		long: `Add the scaffolded .golangci.yml's appendAssign exclusion to an edited copy.

gocritic's appendAssign finds 'a = append(b, x)' typos, and its one false
positive is the buffer-reuse copy 'dst = append(buf[:0], src...)'. Since
v1.12.0 the scaffolded config excludes exactly that shape (a [:0] base and a
single spread argument), scoped to the check and the line, never a path.

This adds the rule after the '- path: _test\.go' exclusion rule. A config whose
exclusions already name appendAssign is left alone; one with no '- path: _test\.go'
rule under linters.exclusions.rules is listed with the rule to add.`,
		candidates: globCandidates(".golangci.yml"),
		tier2:      true,
		rewrite:    rewriteGolangciAppendAssign,
	})
	registerTemplateFix(templateFix{
		name:    "taskfile-short-skip-summary",
		version: "v1.24.0",
		short:   "Make task test:short report the tests testkit.Slow skipped, through forge test capture --no-record (forge#2922)",
		long: `Route an edited Taskfile.yml's test:short through forge test capture.

'go test -short' shows a package whose testkit.Slow tests all skipped as the
same green 'ok' as one where they ran. Since v1.12.0 the scaffolded test:short
runs 'go test -short -json' under 'forge test capture --no-record', which prints
what go test prints, exits with its status, records nothing, and ends with a
line counting the skipped tests.

This replaces test:short's command when it is still the template's
'go test -short -timeout 60s ...' line, and adds the CAPTURE var it reads. A
Taskfile with no top-level FORGE var (one older than the pinned-forge
Taskfile), or whose test:short command was edited, is listed, not rewritten.`,
		candidates: globCandidates("Taskfile.yml"),
		ready:      templateContains(templates.ProjectTemplates(), "Taskfile.yml.tmpl", "test capture --no-record"),
		tier2:      true,
		rewrite:    rewriteTaskfileShortSkipSummary,
	})
	registerTemplateFix(templateFix{
		name:    "golangci-govet-findcall",
		version: "v1.36.0",
		short:   "Stop govet's enable-all running findcall, a demo analyzer that never reports but computes facts over every dependency on a cold lint",
		long: `Add findcall to an edited .golangci.yml's govet disable list.

govet's enable-all turns on findcall, golang.org/x/tools' demo analyzer: it
reports calls to the function its -name flag names, and that flag is empty
by default, so by default it cannot report anything. It declares facts,
though, so a cold-cache lint runs it over every dependency package. Since
v1.36.0 the scaffolded config disables it.

This appends findcall to settings.govet.disable when govet has enable-all:
true. A config that already names findcall (including explicit analyzer
settings), or whose govet does not enable all, is left alone; one with no
block-style disable list is listed with the item to add.`,
		candidates: globCandidates(".golangci.yml"),
		ready:      templateContains(templates.ProjectTemplates(), "golangci.yml.tmpl", "- findcall\n"),
		tier2:      true,
		rewrite:    rewriteGolangciGovetFindcall,
	})
}

// golangciFindcallItem is the govet disable item golangci.yml.tmpl writes,
// at eight spaces of indent.
const golangciFindcallItem = "        # `findcall` is a demo analyzer: it reports calls to the function its\n" +
	"        # -name flag names, and that flag is empty, so it can never report.\n" +
	"        # It still computes facts over every dependency package on a cold cache.\n" +
	"        - findcall\n"

var (
	golangciGovetKey    = regexp.MustCompile(`(?m)^( *)govet:[ \t]*(#.*)?$`)
	golangciEnableAll   = regexp.MustCompile(`(?m)^ *enable-all:[ \t]*true[ \t]*(#.*)?$`)
	golangciFindcallRef = regexp.MustCompile(`(?m)^[ \t]*-[ \t]*["']?findcall\b|\bfindcall[ \t]*[,\]]`)
	golangciDisableKey  = regexp.MustCompile(`(?m)^( *)disable:[ \t]*(\S.*)?$`)
)

func rewriteGolangciGovetFindcall(_ string, src []byte) (out []byte, note, next string) {
	// Read settings as YAML so quoted keys, flow mappings and aliases also
	// preserve an explicitly configured analyzer. Only the default is inert.
	var config map[string]any
	if err := yaml.Unmarshal(src, &config); err != nil {
		return nil, "", "could not parse .golangci.yml; review govet's findcall settings before disabling it"
	}
	settings := config
	for _, key := range []string{"linters", "settings", "govet", "settings"} {
		settings, _ = settings[key].(map[string]any)
	}
	if _, configured := settings["findcall"]; configured {
		return nil, "", ""
	}
	s := string(src)
	loc := golangciGovetKey.FindStringSubmatchIndex(s)
	if loc == nil {
		return nil, "", ""
	}
	// govet's block runs to the next line indented no deeper than its key.
	start := min(loc[1]+1, len(s))
	end := yamlBlockEnd(s, start, loc[3]-loc[2])
	block := s[start:end]
	if !golangciEnableAll.MatchString(block) || golangciFindcallRef.MatchString(block) {
		return nil, "", ""
	}
	const hint = "add `findcall` to settings.govet.disable (govet's enable-all runs it; it never reports but computes facts over every dependency package)"
	d := golangciDisableKey.FindStringSubmatchIndex(block)
	if d == nil {
		return nil, "", hint
	}
	if value := d[4]; value >= 0 && block[value] != '#' {
		// A flow-style list: there is no item line to add one after.
		return nil, "", hint
	}
	// The list runs to the next line indented no deeper than disable:,
	// bar the "- " items YAML allows at the key's own indent.
	keyIndent := d[3] - d[2]
	listStart := min(start+d[1]+1, len(s))
	at, itemIndent := listStart, ""
	for cur := listStart; cur < end; {
		nl := strings.IndexByte(s[cur:end], '\n')
		lineEnd := end
		if nl >= 0 {
			lineEnd = cur + nl + 1
		}
		line := strings.TrimRight(s[cur:lineEnd], "\n")
		trimmed := strings.TrimLeft(line, " ")
		indent := len(line) - len(trimmed)
		if trimmed != "" && !strings.HasPrefix(trimmed, "#") {
			isItem := strings.HasPrefix(trimmed, "- ")
			if indent < keyIndent || indent == keyIndent && !isItem {
				break
			}
			if isItem && itemIndent == "" {
				itemIndent = line[:indent]
			}
			at = lineEnd
		}
		cur = lineEnd
	}
	if itemIndent == "" {
		return nil, "", hint
	}
	item := golangciFindcallItem
	if itemIndent != "        " {
		item = reindent(item, "        ", itemIndent)
	}
	if at == len(s) && !strings.HasSuffix(s, "\n") {
		s += "\n"
		at = len(s)
	}
	return []byte(s[:at] + item + s[at:]), "disabled govet's findcall, which never reports but analyzes every dependency package", ""
}

// yamlBlockEnd returns the offset of the first line at or after from, other
// than a blank or comment line, indented no deeper than indent: the end of
// the block a key at that indent opened.
func yamlBlockEnd(s string, from, indent int) int {
	for cur := from; cur < len(s); {
		nl := strings.IndexByte(s[cur:], '\n')
		line := s[cur:]
		if nl >= 0 {
			line = s[cur : cur+nl]
		}
		trimmed := strings.TrimLeft(line, " ")
		if trimmed != "" && !strings.HasPrefix(trimmed, "#") && len(line)-len(trimmed) <= indent {
			return cur
		}
		if nl < 0 {
			return len(s)
		}
		cur += nl + 1
	}
	return len(s)
}

// golangciAppendAssignRule is the exclusion rule golangci.yml.tmpl writes
// under linters.exclusions.rules, at six spaces of indent.
const golangciAppendAssignRule = `      # appendAssign finds ` + "`a = append(b, x)`" + ` typos, so it stays on. Its one
      # false positive is the buffer-reuse copy — ` + "`dst = append(buf[:0],\n      # src...)`" + `, copying a whole slice into another slice's backing array on
      # purpose. Only that exact shape is excluded: a ` + "`[:0]`" + ` base AND a single
      # spread argument. ` + "`a = append(b[:0], x)`" + ` is still reported. Scoped to
      # the check and the line's shape, never to a path.
      - linters:
          - gocritic
        text: "appendAssign"
        source: 'append\(\s*[^,()]+\[:0\]\s*,\s*[^,()]+\.\.\.\s*\)'
`

// golangciExcludesAppendAssign matches an exclusion rule already naming the
// check (a comment that mentions it does not count).
var golangciExcludesAppendAssign = regexp.MustCompile(`(?m)^\s*text:\s*["']?appendAssign`)

var golangciTestRule = regexp.MustCompile(`(?m)^(\s*)- path: _test\\\.go\s*$`)

func rewriteGolangciAppendAssign(_ string, src []byte) (out []byte, note, next string) {
	s := string(src)
	if golangciExcludesAppendAssign.MatchString(s) {
		return nil, "", ""
	}
	if !strings.Contains(s, "gocritic") {
		// gocritic is not enabled here: nothing to exclude.
		return nil, "", ""
	}
	loc := golangciTestRule.FindStringSubmatchIndex(s)
	if loc == nil {
		return nil, "", "no `- path: _test\\.go` rule under linters.exclusions.rules to place it after; add this rule there:\n" + golangciAppendAssignRule
	}
	indent := s[loc[2]:loc[3]]
	indent = indent[strings.LastIndexByte(indent, '\n')+1:]
	// The rule's item runs to the next line indented no deeper than its
	// "- " (a sibling rule, or the end of the list); the new rule goes
	// after its last non-blank line.
	at := loc[1]
	if at < len(s) && s[at] == '\n' {
		at++
	}
	for cur := at; cur < len(s); {
		end := strings.IndexByte(s[cur:], '\n')
		line := s[cur:]
		if end >= 0 {
			line = s[cur : cur+end]
		}
		trimmed := strings.TrimLeft(line, " ")
		if trimmed != "" && len(line)-len(trimmed) <= len(indent) {
			break
		}
		if end < 0 {
			cur = len(s)
		} else {
			cur += end + 1
		}
		if trimmed != "" {
			at = cur
		}
	}
	rule := golangciAppendAssignRule
	if indent != "      " {
		rule = reindent(rule, "      ", indent)
	}
	if at == len(s) && !strings.HasSuffix(s, "\n") {
		s += "\n"
		at = len(s)
	}
	return []byte(s[:at] + rule + s[at:]), "added the appendAssign exclusion for append(buf[:0], src...) buffer reuse", ""
}

// reindent swaps each line's leading from for to.
func reindent(block, from, to string) string {
	lines := strings.SplitAfter(block, "\n")
	for i, l := range lines {
		if strings.HasPrefix(l, from) {
			lines[i] = to + strings.TrimPrefix(l, from)
		}
	}
	return strings.Join(lines, "")
}

// The test:short command Taskfile.yml.tmpl wrote before v1.12.0, and what
// replaces it (the CAPTURE var and the capture command).
const (
	taskfileShortOld = "    cmds:\n      - go test -short -timeout 60s {{if .CLI_ARGS}}{{.CLI_ARGS}}{{else}}./...{{end}}\n"
	taskfileShortNew = "    vars:\n" +
		"      # CAPTURE is the forge that prints this run: FORGE, unless FORGE is a\n" +
		"      # `go run` of the pin (about a second per call, even cached) and the\n" +
		"      # forge on PATH has `test capture --no-record` (a tenth of that). `test\n" +
		"      # capture` is the same plumbing in every forge that has it and never\n" +
		"      # hands off to the pin, so which one prints the run changes nothing but\n" +
		"      # what the inner loop waits for.\n" +
		"      CAPTURE:\n" +
		taskfileCaptureQuoted +
		"    cmds:\n" +
		`      - '{{.CAPTURE}} test capture --no-record{{if contains "-json" .CLI_ARGS}} --render raw{{end}} -- go test -short {{if not (regexMatch "(^|[[:space:]])--?json(=true)?([[:space:]]|$)" .CLI_ARGS)}}-json {{end}}-timeout 60s {{if .CLI_ARGS}}{{.CLI_ARGS}}{{else}}./...{{end}}'` + "\n"
)

var taskfileForgeVar = regexp.MustCompile(`(?m)^  FORGE:`)

func rewriteTaskfileShortSkipSummary(_ string, src []byte) (out []byte, note, next string) {
	s := string(src)
	i := strings.Index(s, "\n  test:short:\n")
	if i < 0 {
		return nil, "", ""
	}
	// The task's body runs to the next task (two-space indent).
	body := s[i+len("\n  test:short:\n"):]
	if j := regexp.MustCompile(`(?m)^  \S`).FindStringIndex(body); j != nil {
		body = body[:j[0]]
	}
	if !strings.Contains(body, taskfileShortOld) {
		return nil, "", ""
	}
	if !taskfileForgeVar.MatchString(s) {
		return nil, "", "test:short would run `{{.FORGE}} test capture`, but this Taskfile declares no top-level FORGE var; " +
			"run `forge project upgrade --check Taskfile.yml` to see the whole template diff"
	}
	start := i + len("\n  test:short:\n")
	newBody := strings.Replace(body, taskfileShortOld, taskfileShortNew, 1)
	return []byte(s[:start] + newBody + s[start+len(body):]),
		"test:short runs under `forge test capture --no-record`, which counts the tests testkit.Slow skipped", ""
}
