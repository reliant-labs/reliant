// Package skillcatalog lists, resolves and renders forge's skills: the ones
// embedded in the binary (internal/templates/project/skills), a project's
// .forge/skills and the user's ~/.forge/skills.
//
// It is the one implementation behind `forge skill list|load|search`
// (internal/cli) and the public pkg/skills, and it is kept light on purpose:
// a host that renders a skill (reliant's skill catalog) imports pkg/skills and
// links this package's small closure, not the forge CLI's ~2,000 packages.
// pkg/skills' TestImportsStayLight holds that line, so a new import here that
// reaches internal/cli, internal/codegen, pkg/deploy or a cloud SDK fails it.
//
//forge:exclude-contract: skill files (embedded, the project's and the user's) read and rendered by free functions; its one exported method is the SkillMeta record's Body accessor, and nothing substitutes it
package skillcatalog

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime/debug"
	"sort"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"gopkg.in/yaml.v3"

	"github.com/reliant-labs/forge/internal/buildinfo"
	"github.com/reliant-labs/forge/internal/templates"
)

// forgeCmdRE matches "forge" used as a CLI command — i.e. followed by a space.
// Duplicated from generator/project.go to avoid a cross-package dependency.
var forgeCmdRE = regexp.MustCompile(`\bforge( )`)

// SkillScope identifies where a skill was discovered from.
type SkillScope string

const (
	// SkillScopeForge is a skill bundled with the forge binary (templates/project/skills).
	SkillScopeForge SkillScope = "forge"
	// SkillScopeProject is a skill discovered under <project_root>/.forge/skills/.
	SkillScopeProject SkillScope = "project"
	// SkillScopeUser is a skill discovered under ~/.forge/skills/.
	SkillScopeUser SkillScope = "user"
)

// SkillEmit declares which audience(s) a skill is authored for. Read from
// the YAML frontmatter `emit:` field. Drives the dual-audience compile
// path: a single SKILL.md source can target general consumers, forge
// consumers, or both — with `<!-- @forge-only:start/end -->` blocks
// stripped from the body when emitting to a general audience.
//
// An empty value is treated as SkillEmitForge by [emitMatchesAudience] —
// legacy skills shipped under templates/project/skills/forge/ pre-date
// the field and are framework-specific by default.
type SkillEmit string

const (
	// SkillEmitForge — framework skills (proto, db, api, etc.) that only
	// make sense in a forge project. The legacy default.
	SkillEmitForge SkillEmit = "forge"
	// SkillEmitGeneral — methodology skills (debug, code-review, etc.)
	// that apply to any project, forge or not.
	SkillEmitGeneral SkillEmit = "general"
	// SkillEmitBoth — the body has both general and framework content,
	// with the latter inside `@forge-only` blocks. The renderer keeps the
	// whole body for forge audiences and strips the blocks for general.
	SkillEmitBoth SkillEmit = "both"
)

// SkillRelevance classifies WHEN a skill is worth surfacing, read from the
// YAML frontmatter `relevance:` field. It is orthogonal to [SkillEmit]
// (which audience) — relevance says "is this skill applicable to the
// steady-state of a project, or only during a specific transition?".
//
// An empty value means "always relevant" — the default for every skill
// that predates the field.
//
// Why relevance-class gating instead of version-range gating: forge
// binaries very commonly run as dev builds or Go pseudo-versions
// (see [IsForgeVersionSkew], which treats those as non-comparable), so a
// listing-time version comparison would silently degrade to "include
// everything" for most real installs. Proper per-project version-range +
// detection-script gating for migration skills already exists in
// `forge project upgrade list` (applies-from/applies-to frontmatter,
// upgrade_migrations.go); listings only need the coarse class. The
// applies-from/applies-to bounds are still parsed and exposed on the
// metadata so consumers (e.g. reliant) can make their own call.
type SkillRelevance string

const (
	// SkillRelevanceMigration — one-time upgrade-transition playbooks
	// (skills/forge/migrations/*). Noise for any project that is already
	// past (or before) the transition, so DEFAULT listings and the
	// project-skill regeneration exclude them. They remain loadable by
	// exact path (`forge skill load migrations/...`) and are surfaced
	// with proper version-range gating by `forge project upgrade list`.
	SkillRelevanceMigration SkillRelevance = "migration"
)

// SkillApplies says where a skill is useful, read from the YAML frontmatter
// `applies:` field. Empty (the default) means a forge project: the skill
// teaches forge's own layout, codegen or deploy model. SkillAppliesAny means
// the skill is worth reading in ANY repo, with no forge.yaml: a playbook
// (debug, testing tiers), a lint lane that runs standalone, a runtime library,
// or the adopt path itself. In a directory with no forge.yaml, `forge skill
// list` shows these first ("APPLIES TO YOUR REPO"), so an agent meeting forge
// in an existing app sees what it can use there before forge's architecture.
//
// It is orthogonal to [SkillEmit] (which audience the BODY is rendered for:
// a skill can be applies: any and still carry forge-only blocks) and to
// [SkillRelevance] (when in a project's life it matters). The frontmatter is
// the declaration; there is no hard-coded list.
type SkillApplies string

// SkillAppliesAny marks a skill useful in any repo, forge project or not.
const SkillAppliesAny SkillApplies = "any"

// SkillMeta holds parsed YAML frontmatter from a SKILL.md file plus the scope
// the skill was loaded from.
type SkillMeta struct {
	Path        string // e.g. "db", "frontend/state", "debug/investigate"
	Name        string
	Description string
	Scope       SkillScope     // forge | project | user (inferred from source)
	Emit        SkillEmit      // forge | general | both (from frontmatter; empty == legacy forge default)
	Relevance   SkillRelevance // "" (always) | migration (from frontmatter; dir-derived default for migrations/)
	Applies     SkillApplies   // "" (a forge project) | any (from frontmatter)

	// Version mirrors the migration-skill `version:` frontmatter — the
	// release that introduced the breaking change. Informational on
	// listings; the authoritative applicability gate (baseline below the
	// release AND detection matching) lives in
	// `forge project upgrade list`.
	Version string

	// Aliases are the skill's former paths, from the frontmatter `aliases:`
	// list: a renamed forge-shipped skill keeps every old name loading.
	// Honored for forge-shipped skills only; a project or user skill is
	// renamed by its own author.
	Aliases []string
	// Keywords are the frontmatter `keywords:` list: the phrases a reader
	// types when they want this skill but its path and description do not
	// say them (a third-party product it replaces, a synonym, a question).
	// `skill search` scores a query word found in one like a word of the
	// path. Listing-only metadata; the body never depends on it.
	Keywords []string
	// AliasOf is set on the listing entry an alias gets: the path of the
	// skill it now loads (with a deprecation note after the frontmatter).
	// Empty for a real skill.
	AliasOf string

	// fsPath is non-empty for project/user-scope skills and points at the
	// SKILL.md on disk. For forge-shipped skills it is empty (content is
	// fetched from the embedded templates FS instead).
	fsPath string
}

// Body returns the SKILL.md content for this skill.
//
// Forge-shipped skills load from the embedded templates FS; project/user
// skills load from disk via fsPath. Errors propagate to the caller.
func (m SkillMeta) Body() ([]byte, error) {
	if m.fsPath != "" {
		return os.ReadFile(m.fsPath)
	}
	return LoadShipped(m.Path)
}

// FilterDefaultRelevance drops skills that are not relevant to a project's
// steady state (currently: relevance=migration). Used by every DEFAULT
// listing surface; opt-in flags/params bypass it.
func FilterDefaultRelevance(skills []SkillMeta) []SkillMeta {
	out := make([]SkillMeta, 0, len(skills))
	for _, s := range skills {
		if s.Relevance == SkillRelevanceMigration {
			continue
		}
		out = append(out, s)
	}
	return out
}

// SkillMetaPublic is the cross-package view of a skill returned from
// [ListSkillsAt]. Only metadata is included; bodies are fetched separately
// via [ResolveSkillContentAt] to keep enumeration cheap.
type SkillMetaPublic struct {
	Path        string
	Name        string
	Description string
	Scope       SkillScope
	Emit        SkillEmit

	// Relevance classifies when the skill is worth surfacing: "" (always —
	// the default) or "migration" (one-time upgrade transition; excluded
	// from default listings, included via SkillListOptions.IncludeMigrations).
	Relevance SkillRelevance
	// Applies is the frontmatter `applies:`: "any" when the skill is useful
	// in a repo with no forge.yaml, "" when it needs a forge project.
	Applies SkillApplies
	// Version is the migration skill's frontmatter `version:` — the release
	// that introduced the breaking change — passed through verbatim for
	// consumers that want to do their own version gating. A project
	// applies the migration when its baseline is below this version.
	// Empty for non-migration skills.
	Version string

	// SkillForgeVersion is the forge version the skill content ships with —
	// i.e. the version of the forge module/binary serving this listing.
	// Empty for project/user-scope skills (their content is user-owned and
	// not tied to a forge release).
	SkillForgeVersion string
	// ProjectForgeVersion is the forge_version pinned in the project's
	// forge.yaml ("" when no project root was given, no pin exists, or the
	// config could not be read).
	ProjectForgeVersion string
	// VersionSkew is true when SkillForgeVersion and ProjectForgeVersion
	// are both known, comparable release versions and differ — i.e. the
	// skill content served here comes from a different forge version than
	// the one the project was generated with.
	VersionSkew bool

	// AliasOf is set when Path is a renamed skill's former name: the path the
	// skill now has. Loading Path still works, and returns that skill's body
	// headed by a deprecation note naming the new path. Empty for a skill
	// listed under its own name.
	AliasOf string
}

// SkillListOptions tunes [ListSkillsAtWithOptions]. The zero value is the
// default-listing behavior (migration skills excluded).
type SkillListOptions struct {
	// IncludeMigrations opts one-time migration skills
	// (relevance: migration) back into the listing. Default listings
	// exclude them — they only matter while crossing a specific forge
	// version transition.
	IncludeMigrations bool
}

// ListSkillsAt is the exported wrapper around [List], intended for
// consumers in sibling packages (e.g. forge/cli's public shim). It hides the
// unexported SkillMeta type behind a stable struct.
//
// Migration skills (relevance: migration) are excluded — this is the
// DEFAULT listing surface. Use [ListSkillsAtWithOptions] with
// IncludeMigrations to opt them in.
func ListSkillsAt(projectRoot string) ([]SkillMetaPublic, error) {
	return ListSkillsAtWithOptions(projectRoot, SkillListOptions{})
}

// ListSkillsAtWithOptions is [ListSkillsAt] with explicit listing options.
// Additive surface — ListSkillsAt's signature is frozen for reliant.
func ListSkillsAtWithOptions(projectRoot string, opts SkillListOptions) ([]SkillMetaPublic, error) {
	metas, err := List(projectRoot)
	if err != nil {
		return nil, err
	}
	if !opts.IncludeMigrations {
		metas = FilterDefaultRelevance(metas)
	}
	binaryVersion := RunningForgeVersion()
	projectVersion := projectForgeVersionAt(projectRoot)
	skew := IsForgeVersionSkew(binaryVersion, projectVersion)
	out := make([]SkillMetaPublic, 0, len(metas))
	for _, m := range metas {
		pub := SkillMetaPublic{
			Path:                m.Path,
			Name:                m.Name,
			Description:         m.Description,
			Scope:               m.Scope,
			Emit:                m.Emit,
			Relevance:           m.Relevance,
			Applies:             m.Applies,
			Version:             m.Version,
			ProjectForgeVersion: projectVersion,
			AliasOf:             m.AliasOf,
		}
		if m.Scope == SkillScopeForge {
			pub.SkillForgeVersion = binaryVersion
			pub.VersionSkew = skew
		}
		out = append(out, pub)
	}
	return out, nil
}

// ResolveSkillContentAt is the exported wrapper around [resolveSkillContentAt],
// with one addition for out-of-process consumers: when the skill is
// forge-shipped and the running forge version differs from the project's
// pinned forge_version, a one-line advisory is prepended to the body
// (after the YAML frontmatter) so the reader knows the guidance may not
// match the project's generated code.
func ResolveSkillContentAt(projectRoot, skillPath string) ([]byte, SkillScope, error) {
	body, scope, err := resolveSkillContentAt(projectRoot, skillPath)
	if err != nil || scope != SkillScopeForge {
		return body, scope, err
	}
	if body, err = ExpandBenefitDirectives(body); err != nil {
		return nil, scope, fmt.Errorf("skill %s: %w", skillPath, err)
	}
	binaryVersion := RunningForgeVersion()
	projectVersion := projectForgeVersionAt(projectRoot)
	if !IsForgeVersionSkew(binaryVersion, projectVersion) {
		return body, scope, nil
	}
	advisory := fmt.Sprintf("Note: this guidance is from forge %s; this project pins forge %s. Prefer `forge project map --json`/`forge project audit --json` for current project facts.\n",
		binaryVersion, projectVersion)
	return InsertAfterFrontmatter(body, []byte(advisory)), scope, nil
}

// RenderSkillContentAt returns a skill exactly as `forge skill load` prints
// it: resolved with user > project > forge precedence, the version-skew
// advisory inserted (ResolveSkillContentAt), filtered for audience, and every
// bare `forge ` command reference rewritten to cliName.
//
// It is the ONE renderer behind both `skill load` and the public
// skills.RenderSkill (and cli.RenderSkill). A harness that injects a skill into an agent's context used
// to get the raw body from cli.LoadSkill while the CLI printed a rewritten one,
// so an agent working under `reliant forge` was handed `forge generate` — a
// command it may not have, or worse, a different forge build than the one that
// generated its project.
//
// A "forge/" prefix is accepted, matching `skill load`.
//
// The frontmatter's `keywords:` list is dropped: it is the search index's
// input (SkillMeta.Keywords, `keywords` in the --json listings), not reading
// material, and a reader's context and the delivery budget are better spent
// on the body.
func RenderSkillContentAt(projectRoot, skillPath string, audience SkillAudience, cliName string) ([]byte, error) {
	content, _, err := ResolveSkillContentAt(projectRoot, strings.TrimPrefix(skillPath, "forge/"))
	if err != nil {
		return nil, err
	}
	return RewriteForgeCommands(RenderSkillForAudience(dropFrontmatterKeywords(content), audience), cliName), nil
}

// dropFrontmatterKeywords removes the `keywords:` key and its list (indented
// or indentless), including intervening blank lines and comments, from a body's
// leading frontmatter. The remaining fields and body are unchanged.
func dropFrontmatterKeywords(body []byte) []byte {
	if !bytes.HasPrefix(body, []byte("---\n")) {
		return body
	}
	end := bytes.Index(body[4:], []byte("\n---"))
	if end < 0 {
		return body
	}
	end += 4 + 1 // through the newline before the closing ---
	lines := bytes.SplitAfter(body[4:end], []byte("\n"))
	kept := make([][]byte, 0, len(lines))
	inKeywords := false
	for _, line := range lines {
		trimmed := bytes.TrimSpace(line)
		if inKeywords && (len(trimmed) == 0 || bytes.HasPrefix(trimmed, []byte("#")) ||
			bytes.HasPrefix(line, []byte(" ")) || bytes.HasPrefix(line, []byte("\t")) ||
			bytes.HasPrefix(line, []byte("- ")) || bytes.HasPrefix(line, []byte("-\t")) || bytes.Equal(trimmed, []byte("-"))) {
			continue
		}
		inKeywords = bytes.HasPrefix(line, []byte("keywords:"))
		if !inKeywords {
			kept = append(kept, line)
		}
	}
	if len(kept) == len(lines) {
		return body
	}
	out := append([]byte("---\n"), bytes.Join(kept, nil)...)
	return append(out, body[end:]...)
}

// RewriteForgeCommands rewrites bare `forge ` command references to cliName —
// the command a reader types to invoke forge — so every command printed is
// copy-pasteable under the mount that served it. "" and "forge" leave the
// content unchanged.
//
// A YAML fence is a file (workflow, Taskfile or config), not a command typed
// in the current shell; it stays as written. Outside YAML, package and server
// names and commands already under the mount also stay as written.
func RewriteForgeCommands(content []byte, cliName string) []byte {
	if cliName == "" || cliName == "forge" {
		return content
	}
	mountPrefix := []byte(strings.TrimSuffix(cliName, "forge"))
	lines := bytes.SplitAfter(content, []byte("\n"))
	fence := ""
	inFence := false
	for i, line := range lines {
		if info, ok := fenceLine(line); ok {
			if inFence {
				inFence, fence = false, ""
			} else {
				inFence, fence = true, info
			}
			continue
		}
		if !inFence || (fence != "yaml" && fence != "yml") {
			lines[i] = rewriteForgeCommandLine(line, cliName, mountPrefix)
		}
	}
	return bytes.Join(lines, nil)
}

func rewriteForgeCommandLine(content []byte, cliName string, mountPrefix []byte) []byte {
	var out []byte
	last := 0
	for _, m := range forgeCmdRE.FindAllIndex(content, -1) {
		start, end := m[0], m[1] // end is just past the space
		if !isForgeCommandAt(content, start, end, mountPrefix) {
			continue
		}
		out = append(out, content[last:start]...)
		out = append(out, cliName...)
		out = append(out, ' ')
		last = end
	}
	if out == nil {
		return content
	}
	return append(out, content[last:]...)
}

// isForgeCommandAt reports whether the "forge " at content[start:end] is the
// forge command, rather than part of a name or already under the mount.
func isForgeCommandAt(content []byte, start, end int, mountPrefix []byte) bool {
	if start > 0 {
		switch content[start-1] {
		case '/', '@', '-', '.', '_', ':':
			return false // @reliantlabs/forge, reliant-forge, pkg.forge
		}
	}
	if hasForgeMount(content[:start], mountPrefix) {
		return false // already `reliant forge …`
	}
	if rest := content[end:]; bytes.HasPrefix(rest, []byte("-- ")) || bytes.Equal(rest, []byte("--")) {
		return false // `mcp add forge -- npx …`: a server name, then the command it runs
	}
	return true
}

// hasForgeMount matches the mount itself, not its suffix inside a word
// (myreliant) or another executable's name (other-reliant). A path to the
// mount executable still qualifies, as does a shell/Markdown delimiter.
func hasForgeMount(before, mount []byte) bool {
	if len(mount) == 0 || !bytes.HasSuffix(before, mount) {
		return false
	}
	if len(before) == len(mount) {
		return true
	}
	r, _ := utf8.DecodeLastRune(before[:len(before)-len(mount)])
	return unicode.IsSpace(r) || strings.ContainsRune("/`'\"([{=;|&<>", r)
}

// fenceLine reports whether line opens or closes a ``` code fence, and the
// fence's info string (its language) lowercased.
func fenceLine(line []byte) (string, bool) {
	t := bytes.TrimSpace(line)
	if !bytes.HasPrefix(t, []byte("```")) {
		return "", false
	}
	info := strings.TrimSpace(string(bytes.TrimLeft(t, "`")))
	if f := strings.Fields(info); len(f) > 0 {
		info = f[0]
	}
	return strings.ToLower(info), true
}

// ForgeModulePath is forge's Go module path, used to discover the forge
// version when forge is linked into another binary (e.g. reliant imports
// forge as a module dependency).
const ForgeModulePath = "github.com/reliant-labs/forge"

// RunningForgeVersion returns the version of the forge code that is
// actually executing — NOT necessarily the main module's version:
//
//  1. If the main module IS forge, use buildinfo (ldflags-stamped, with
//     a module-version fallback).
//  2. If forge is linked in as a dependency (reliant et al.), return the
//     dependency's resolved module version.
//  3. Otherwise fall back to buildinfo (covers ldflags-stamped embedding
//     binaries and "dev" local builds).
func RunningForgeVersion() string {
	if info, ok := debug.ReadBuildInfo(); ok {
		if info.Main.Path != ForgeModulePath {
			for _, dep := range info.Deps {
				if dep == nil || dep.Path != ForgeModulePath {
					continue
				}
				m := dep
				if m.Replace != nil {
					m = m.Replace
				}
				if m.Version != "" && m.Version != "(devel)" {
					return m.Version
				}
			}
		}
	}
	return buildinfo.Version()
}

// projectForgeVersionAt reads the forge_version pin from
// <projectRoot>/forge.yaml. Returns "" when projectRoot is empty, the file
// is missing/unreadable, or no pin is declared. The parse is intentionally
// tolerant (single-field unmarshal, not LoadProject) — version-skew
// annotation must work even across config-schema drift between forge
// versions.
func projectForgeVersionAt(projectRoot string) string {
	if projectRoot == "" {
		return ""
	}
	data, err := os.ReadFile(filepath.Join(projectRoot, "forge.yaml"))
	if err != nil {
		return ""
	}
	var pin struct {
		ForgeVersion string `yaml:"forge_version"`
	}
	if err := yaml.Unmarshal(data, &pin); err != nil {
		return ""
	}
	return strings.TrimSpace(pin.ForgeVersion)
}

// IsForgeVersionSkew reports whether the running forge version and the
// project's pinned forge_version are both real, comparable versions AND
// differ. Mirrors forgeVersionMismatchWarning's comparability rules:
// unreleased binary versions (dev / (devel) / pseudoversions) and missing
// project pins never count as skew — we don't want advisory noise during
// local tip-of-tree development or on legacy projects without a baseline.
func IsForgeVersionSkew(binaryVersion, projectVersion string) bool {
	binaryVersion = strings.TrimSpace(binaryVersion)
	projectVersion = strings.TrimSpace(projectVersion)
	if buildinfo.IsUnreleasedVersion(binaryVersion) || projectVersion == "" {
		return false
	}
	return strings.TrimPrefix(binaryVersion, "v") != strings.TrimPrefix(projectVersion, "v")
}

// InsertAfterFrontmatter inserts chunk immediately after the YAML
// frontmatter block of a SKILL.md body (frontmatter must stay at byte 0
// for skill loaders). When the body has no parseable frontmatter, chunk
// is prepended.
func InsertAfterFrontmatter(content, chunk []byte) []byte {
	if len(content) >= 4 && string(content[:4]) == "---\n" {
		if end := strings.Index(string(content[4:]), "\n---"); end >= 0 {
			closeStart := 4 + end + 1 // start of the closing "---" line
			rest := content[closeStart:]
			if nl := strings.IndexByte(string(rest), '\n'); nl >= 0 {
				insertAt := closeStart + nl + 1
				out := make([]byte, 0, len(content)+len(chunk))
				out = append(out, content[:insertAt]...)
				out = append(out, chunk...)
				out = append(out, content[insertAt:]...)
				return out
			}
		}
	}
	out := make([]byte, 0, len(content)+len(chunk))
	out = append(out, chunk...)
	out = append(out, content...)
	return out
}

// List is like [listSkills] but takes the project root as an argument
// rather than walking up from cwd. An empty projectRoot skips the project
// scope (only forge-shipped + user-global skills are returned).
//
// Precedence on path collision: forge-shipped < project < user-global. This
// lets a user override anything the project defines, and a project override
// anything forge ships. Each returned SkillMeta carries its Scope.
func List(projectRoot string) ([]SkillMeta, error) {
	bySource := map[SkillScope][]SkillMeta{}

	// Forge-shipped (lowest precedence).
	forgeSkills, err := ListShipped()
	if err != nil {
		return nil, fmt.Errorf("list forge skills: %w", err)
	}
	bySource[SkillScopeForge] = forgeSkills

	// Project-scope (.forge/skills under project root).
	if projectRoot != "" {
		projSkills, err := listDiskSkills(filepath.Join(projectRoot, ".forge", "skills"), SkillScopeProject)
		if err == nil {
			bySource[SkillScopeProject] = projSkills
		}
	}

	// User-global (~/.forge/skills).
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		userSkills, err := listDiskSkills(filepath.Join(home, ".forge", "skills"), SkillScopeUser)
		if err == nil {
			bySource[SkillScopeUser] = userSkills
		}
	}

	// Merge with precedence: forge < project < user.
	merged := map[string]SkillMeta{}
	for _, s := range bySource[SkillScopeForge] {
		merged[s.Path] = s
	}
	for _, s := range bySource[SkillScopeProject] {
		merged[s.Path] = s
	}
	for _, s := range bySource[SkillScopeUser] {
		merged[s.Path] = s
	}

	out := make([]SkillMeta, 0, len(merged))
	for _, s := range merged {
		out = append(out, s)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out, nil
}

// ListShipped enumerates the skills embedded under
// internal/templates/project/skills/. Two category roots are recognized:
//
//   - skills/forge/...    → framework skills, default Emit = "forge".
//     Path is "<rest>" (e.g. skills/forge/db/SKILL.md → "db"). The
//     skills/forge/SKILL.md root collapses to the synthetic path "forge".
//   - skills/general/...  → methodology skills, default Emit = "general".
//     Path is "<rest>" (e.g. skills/general/code-review/SKILL.md → "code-review").
//
// Files outside either root are skipped — every shipped skill must live
// under one of the two category dirs. Per-skill frontmatter `emit:`
// overrides the directory-derived default; this is how `debug` (under
// skills/forge/) declares emit:both to surface in non-forge projects too.
func ListShipped() ([]SkillMeta, error) {
	shippedSkillsMu.Lock()
	defer shippedSkillsMu.Unlock()
	if !shippedSkillsReady {
		skills, err := readForgeShippedSkills()
		if err != nil {
			return nil, err
		}
		shippedSkills = skills
		shippedSkillsReady = true
	}
	// A copy: callers filter and append, and must never reach the shared one.
	return append([]SkillMeta(nil), shippedSkills...), nil
}

// The shipped skills are the binary's embedded templates, so the listing
// cannot change during a process: only a successful read is cached. Each read parses every
// SKILL.md's YAML frontmatter, about a second and a half of CPU, and a
// process that lists skills then renders one (RenderSkillContentAt resolves
// through the listing too) paid it twice. reliant's skill catalog does that
// for every forge skill it surfaces.
var (
	shippedSkillsMu    sync.Mutex
	shippedSkills      []SkillMeta
	shippedSkillsReady bool
)

func readForgeShippedSkills() ([]SkillMeta, error) {
	const (
		forgeDir   = "forge"
		generalDir = "general"
	)
	files, err := templates.ProjectTemplates().List("skills")
	if err != nil {
		return nil, fmt.Errorf("list skill templates: %w", err)
	}
	var out []SkillMeta
	for _, rel := range files {
		if !strings.HasSuffix(rel, "/SKILL.md") && rel != "SKILL.md" {
			continue
		}
		var (
			defaultEmit SkillEmit
			skillPath   string
		)
		switch {
		case rel == forgeDir+"/SKILL.md":
			defaultEmit = SkillEmitForge
			skillPath = forgeDir // synthetic "forge" parent skill
		case strings.HasPrefix(rel, forgeDir+"/"):
			defaultEmit = SkillEmitForge
			skillPath = strings.TrimSuffix(strings.TrimPrefix(rel, forgeDir+"/"), "/SKILL.md")
		case strings.HasPrefix(rel, generalDir+"/"):
			defaultEmit = SkillEmitGeneral
			skillPath = strings.TrimSuffix(strings.TrimPrefix(rel, generalDir+"/"), "/SKILL.md")
		default:
			continue
		}
		content, err := templates.ProjectTemplates().Get(path.Join("skills", rel))
		if err != nil {
			continue
		}
		meta := ParseFrontmatter(content)
		if meta.Emit == "" {
			meta.Emit = defaultEmit
		}
		// Directory-derived relevance default: everything under
		// skills/forge/migrations/ is a one-time transition playbook.
		// Per-skill `relevance:` frontmatter (the stamped norm) wins;
		// this fallback keeps a future un-stamped migration skill from
		// silently re-polluting default listings.
		if meta.Relevance == "" && strings.HasPrefix(rel, forgeDir+"/migrations/") {
			meta.Relevance = SkillRelevanceMigration
		}
		meta.Path = skillPath
		meta.Scope = SkillScopeForge
		out = append(out, meta)
	}
	return append(out, shippedAliasEntries(out)...), nil
}

// shippedAliasEntries is one listing entry per former path a shipped skill
// declares in `aliases:`, so a renamed skill keeps its old name everywhere a
// name is looked up: `skill load`, `skill list --json`, the public
// pkg/skills listing a harness builds its catalog from, and the hosted MCP
// tools. Each entry carries the target's metadata, AliasOf naming the target,
// and a description that says the name moved.
//
// A real skill always wins its path: an alias that names one, or that a
// second skill also claims, is dropped here and fails
// TestShippedSkillAliasesAreUnambiguous.
func shippedAliasEntries(real []SkillMeta) []SkillMeta {
	taken := make(map[string]bool, len(real))
	for _, m := range real {
		taken[m.Path] = true
	}
	var out []SkillMeta
	for _, m := range real {
		for _, alias := range m.Aliases {
			alias = strings.TrimPrefix(alias, "forge/")
			if taken[alias] || checkShippedSkillPath(alias) != nil {
				continue
			}
			taken[alias] = true
			entry := m
			entry.Path = alias
			entry.Name = alias
			entry.Aliases = nil
			entry.AliasOf = m.Path
			entry.Description = fmt.Sprintf("Renamed to %#q; this name still loads it. %s", m.Path, m.Description)
			out = append(out, entry)
		}
	}
	return out
}

// shippedAliasTarget returns the skill a shipped alias now names.
func shippedAliasTarget(skillPath string) (string, bool) {
	skills, err := ListShipped()
	if err != nil {
		return "", false
	}
	for _, s := range skills {
		if s.Path == skillPath && s.AliasOf != "" {
			return s.AliasOf, true
		}
	}
	return "", false
}

// aliasDeprecationNote is what an alias's body opens with, after the
// target's frontmatter: the reader (usually an agent following an old
// prompt, workflow or skill) learns the current name without losing the
// content. The old name is public surface: it loads until a major removes it.
func aliasDeprecationNote(alias, target string) []byte {
	return []byte(fmt.Sprintf("Note: %#q is the former name of this skill; it is now %#q. Load it as `forge skill load %s`. The old name keeps loading until the next major release.\n", alias, target, target))
}

// listDiskSkills enumerates skills under a filesystem root. Each skill is
// either:
//   - <root>/<name>/SKILL.md   → skill path = <name>
//   - <root>/<a>/<b>/SKILL.md  → skill path = "<a>/<b>" (one level of nesting)
//
// Missing root returns (nil, nil) — absent skill dirs are normal, not errors.
func listDiskSkills(root string, scope SkillScope) ([]SkillMeta, error) {
	info, err := os.Stat(root)
	if err != nil || !info.IsDir() {
		return nil, nil
	}
	var out []SkillMeta
	err = filepath.WalkDir(root, func(p string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil // tolerate per-entry errors
		}
		if d.IsDir() {
			return nil
		}
		if filepath.Base(p) != "SKILL.md" {
			return nil
		}
		// Compute the skill path from the relative directory chain.
		rel, err := filepath.Rel(root, filepath.Dir(p))
		if err != nil {
			return nil
		}
		rel = filepath.ToSlash(rel)
		if rel == "." || rel == "" {
			// SKILL.md directly under root — treat parent dir name as path.
			rel = filepath.Base(filepath.Dir(p))
		}
		content, err := os.ReadFile(p)
		if err != nil {
			return nil
		}
		meta := ParseFrontmatter(content)
		meta.Path = rel
		meta.Scope = scope
		meta.fsPath = p
		out = append(out, meta)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// resolveSkillContentAt looks up a skill by path across all scopes, honoring
// the user > project > forge precedence, scoped to an explicit project root.
// Returns the body, the scope it came from, or an error if the skill is
// unknown.
func resolveSkillContentAt(projectRoot, skillPath string) ([]byte, SkillScope, error) {
	skills, err := List(projectRoot)
	if err != nil {
		return nil, "", err
	}
	for _, s := range skills {
		if s.Path == skillPath {
			body, err := s.Body()
			if err != nil {
				return nil, s.Scope, err
			}
			return body, s.Scope, nil
		}
	}
	return nil, "", fmt.Errorf("skill %q not found", skillPath)
}

// LoadShipped reads a forge-bundled skill's body from the
// embedded templates FS. Tries the forge category first (back-compat
// with the long-standing "forge skills live under skills/forge/" path
// shape, and the synthetic "forge" parent skill at skills/forge/SKILL.md),
// then falls back to the general category. Returns the body from
// whichever root resolves; both errors only propagate when neither exists.
//
// skillPath must name a skill beneath a skill root: a clean relative path
// such as "db" or "db/seeding". An absolute path, a ".." or "." element,
// an empty element or a backslash is refused with ErrInvalidSkillPath before
// any template path is built, so no request can address an embedded file
// outside skills/forge or skills/general (path.Join would clean "../.."
// straight out of the root).
func LoadShipped(skillPath string) ([]byte, error) {
	skillPath = strings.TrimPrefix(skillPath, "forge/")
	if err := checkShippedSkillPath(skillPath); err != nil {
		return nil, err
	}
	var forgeTemplatePath string
	if skillPath == "forge" {
		forgeTemplatePath = path.Join("skills", "forge", "SKILL.md")
	} else {
		forgeTemplatePath = path.Join("skills", "forge", skillPath, "SKILL.md")
	}
	if body, err := templates.ProjectTemplates().Get(forgeTemplatePath); err == nil {
		return body, nil
	}
	generalTemplatePath := path.Join("skills", "general", skillPath, "SKILL.md")
	body, err := templates.ProjectTemplates().Get(generalTemplatePath)
	if err == nil {
		return body, nil
	}
	// A renamed skill's former path: the current body, headed by the new name.
	if target, ok := shippedAliasTarget(skillPath); ok {
		targetBody, targetErr := LoadShipped(target)
		if targetErr != nil {
			return nil, targetErr
		}
		return InsertAfterFrontmatter(targetBody, aliasDeprecationNote(skillPath, target)), nil
	}
	return nil, err
}

// ErrInvalidSkillPath is LoadShipped's error for a skill path that is not a
// clean relative path beneath a skill root. It also matches fs.ErrNotExist:
// such a path names no skill.
var ErrInvalidSkillPath = errors.New("invalid skill path")

// checkShippedSkillPath refuses a skill path that could leave the skill root.
// fs.ValidPath rejects a leading "/", "..", "." and empty elements; a
// backslash is refused as well, since it is a separator on Windows.
func checkShippedSkillPath(skillPath string) error {
	if skillPath == "." || strings.ContainsRune(skillPath, '\\') || !fs.ValidPath(skillPath) {
		return fmt.Errorf("%w %q: want a relative path of skill names such as \"db/seeding\", with no leading \"/\" and no \"..\" or \".\" elements: %w", ErrInvalidSkillPath, skillPath, fs.ErrNotExist)
	}
	return nil
}

// ParseFrontmatter extracts name and description from YAML frontmatter.
//
// The block is parsed as real YAML first, then falls back to the historical
// line splitter. The splitter cannot see a folded/literal block scalar
// (`description: >-` followed by indented lines): it reads the INDICATOR as
// the value and drops the sentence, which listed the skill as ">-" and made
// it unsearchable by its own words. The fallback is kept because frontmatter
// in a user's own .forge/skills/ is not guaranteed to be valid YAML, and a
// listing that silently loses a hand-written skill is worse than one that
// parses it loosely.
func ParseFrontmatter(content []byte) SkillMeta {
	s := string(content)
	if !strings.HasPrefix(s, "---\n") {
		return SkillMeta{}
	}
	end := strings.Index(s[4:], "\n---")
	if end < 0 {
		return SkillMeta{}
	}
	block := s[4 : 4+end]

	var fm struct {
		Name        string   `yaml:"name"`
		Description string   `yaml:"description"`
		Emit        string   `yaml:"emit"`
		Relevance   string   `yaml:"relevance"`
		Version     string   `yaml:"version"`
		Applies     string   `yaml:"applies"`
		Aliases     []string `yaml:"aliases"`
		Keywords    []string `yaml:"keywords"`
	}
	if err := yaml.Unmarshal([]byte(block), &fm); err == nil {
		var aliases []string
		for _, a := range fm.Aliases {
			if a = strings.TrimSpace(a); a != "" {
				aliases = append(aliases, a)
			}
		}
		var keywords []string
		for _, k := range fm.Keywords {
			if k = strings.TrimSpace(k); k != "" {
				keywords = append(keywords, k)
			}
		}
		return SkillMeta{
			Name:        strings.TrimSpace(fm.Name),
			Description: strings.TrimSpace(fm.Description),
			Emit:        SkillEmit(strings.TrimSpace(fm.Emit)),
			Relevance:   SkillRelevance(strings.TrimSpace(fm.Relevance)),
			Version:     strings.TrimSpace(fm.Version),
			Applies:     SkillApplies(strings.TrimSpace(fm.Applies)),
			Aliases:     aliases,
			Keywords:    keywords,
		}
	}

	// The splitter reads the two list fields too, as block lists ("  - x"
	// under the key): a description with an unquoted ": " makes the whole
	// block invalid YAML, and the skill must not lose its keywords for it.
	var (
		meta SkillMeta
		list *[]string
	)
	for _, line := range strings.Split(block, "\n") {
		if item, ok := strings.CutPrefix(strings.TrimSpace(line), "- "); ok && list != nil && strings.HasPrefix(line, " ") {
			if item = strings.Trim(strings.TrimSpace(item), `"'`); item != "" {
				*list = append(*list, item)
			}
			continue
		}
		list = nil
		if k, v, ok := strings.Cut(line, ":"); ok {
			k = strings.TrimSpace(k)
			v = strings.TrimSpace(v)
			switch k {
			case "keywords":
				list = &meta.Keywords
			case "aliases":
				list = &meta.Aliases
			case "name":
				meta.Name = v
			case "description":
				meta.Description = v
			case "emit":
				meta.Emit = SkillEmit(v)
			case "relevance":
				meta.Relevance = SkillRelevance(v)
			case "applies":
				meta.Applies = SkillApplies(v)
			case "version":
				meta.Version = strings.Trim(v, `"'`)
			}
		}
	}
	return meta
}
