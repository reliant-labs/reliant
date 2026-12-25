// Copyright (c) 2025 Reliant Labs
package catalog

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	fpin "github.com/reliant-labs/forge/pkg/forgepin"
	forgeskills "github.com/reliant-labs/forge/pkg/skills"
	"github.com/reliant-labs/reliant/internal/forgepin"
	skillscore "github.com/reliant-labs/reliant/internal/skills/core"
)

// =============================================================================
// THE PINNED FORGE'S SKILLS
//
// forge's shipped skills live inside the forge binary, so the skills a forge
// serves describe THAT forge. Read from the forge compiled into reliant, a
// chat in a project pinned to v1.0.4 got the v0.1.47 guidance (package
// forgepin says why this matters everywhere).
//
// So inside a project that pins another forge, the shipped skills come from
// THAT forge: `forge agent skill list --json --with-bodies`, one call for the
// whole catalog (`skill list --json --with-bodies` from a pin older than the
// `agent` noun, forge v1.4.0). forgepin caches it per pinned forge.
//
// What stays on the embedded forge: user (~/.forge/skills) and project
// (.forge/skills) skills, which are the user's files rather than any forge's
// content, and every project with no pin.
//
// When the pinned forge cannot be obtained, substituting the embedded forge's
// framework skills is the bug. Instead the forge namespace is one entry that
// says what failed and how to fix it; the project-agnostic methodology skills
// (emit: general) keep coming from the embedded forge, so presets that
// preload them still start — a chat must never fail to start over this.
// =============================================================================

// pinnedForge runs the forge projects pin; the tests replace it.
var pinnedForge = forgepin.Default()

// pinnedForgeCache holds a pinned forge's parsed catalog, per forge identity.
var pinnedForgeCache sync.Map // key -> *pinnedForgeEntry

type pinnedForgeEntry struct {
	mu     sync.Mutex
	list   []forgeskills.Skill
	bodies map[string]string
	// keywords are each skill's `keywords:` search phrases, from a pinned
	// forge that lists them (forge#3710 and later). forgeskills.Skill has no
	// field for them, so they are kept beside it, as the bodies are.
	keywords map[string][]string
}

// pinnedForgeFor reports the forge the project at baseDir pins when it is not
// the embedded one (ok), or why it could not be obtained (err).
func pinnedForgeFor(baseDir string) (fpin.Forge, bool, error) {
	return pinnedForge.Pinned(baseDir, "skill load")
}

func pinnedEntry(key string) *pinnedForgeEntry {
	e, _ := pinnedForgeCache.LoadOrStore(key, &pinnedForgeEntry{bodies: map[string]string{}, keywords: map[string][]string{}})
	return e.(*pinnedForgeEntry)
}

// pinnedShippedSkills is the pinned forge's own (scope "forge") skills.
func pinnedShippedSkills(pf fpin.Forge, baseDir string) ([]forgeskills.Skill, error) {
	e := pinnedEntry(pf.Key)
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.loadList(pf, baseDir)
}

// pinnedCatalogCacheName is the name forgepin keeps the pinned forge's
// catalog under, on disk across restarts. It names the format: every entry
// carries its body. Earlier releases kept `skill list --json` (metadata only,
// from a pin that predates --with-bodies) under "skills-list.json"; reading
// that file now would list skills whose bodies cannot load, and nothing would
// ever replace it. A new name leaves the old file unread.
const pinnedCatalogCacheName = "skills-list.v2.json"

// loadList reads the pinned forge's catalog once. e.mu is held.
func (e *pinnedForgeEntry) loadList(pf fpin.Forge, baseDir string) ([]forgeskills.Skill, error) {
	if e.list != nil {
		return e.list, nil
	}
	raw, err := pinnedForge.Output(pf, baseDir, pinnedCatalogCacheName,
		[]string{"agent", "skill", "list", "--json", "--with-bodies"},
		[]string{"skill", "list", "--json", "--with-bodies"})
	if err != nil {
		return nil, err
	}
	var listed []struct {
		Path        string  `json:"path"`
		Name        string  `json:"name"`
		Description string  `json:"description"`
		Scope       string  `json:"scope"`
		Emit        string  `json:"emit"`
		Relevance   string  `json:"relevance"`
		Body        *string `json:"body"`
		// Keywords is absent from a forge older than forge#3710.
		Keywords []string `json:"keywords"`
	}
	if err := json.Unmarshal(raw, &listed); err != nil {
		return nil, fmt.Errorf("%s: `agent skill list --json`: %w", pf.Want, err)
	}
	skills := make([]forgeskills.Skill, 0, len(listed))
	for _, s := range listed {
		if s.Scope != "forge" {
			continue // the user's files: read where they are, never cached
		}
		skills = append(skills, forgeskills.Skill{Path: s.Path, Name: s.Name, Description: s.Description, Scope: s.Scope, Emit: s.Emit, Relevance: s.Relevance})
		if s.Body != nil {
			e.bodies[s.Path] = *s.Body
		}
		if kw := cleanKeywords(s.Keywords); kw != nil {
			e.keywords[s.Path] = kw
		}
	}
	e.list = skills
	return skills, nil
}

// pinnedSkillBody is the body the pinned forge's catalog lists for path, and
// its keywords (nil from a forge that lists none).
func pinnedSkillBody(pf fpin.Forge, baseDir, path string) (string, []string, error) {
	e := pinnedEntry(pf.Key)
	e.mu.Lock()
	defer e.mu.Unlock()
	if _, err := e.loadList(pf, baseDir); err != nil {
		return "", nil, err
	}
	if body, ok := e.bodies[path]; ok {
		return body, e.keywords[path], nil
	}
	return "", nil, fmt.Errorf("%s ships no skill %q", pf.Want, path)
}

// shippedSkillsFor returns the forge-shipped skills baseDir's agents should
// read, plus the user's own (user scope) from the embedded reader. In a
// project pinned to another forge the shipped ones are that forge's; when it
// cannot be obtained, unavailable carries the reason and only the embedded
// general-audience skills are returned.
//
// includeProject keeps the project's own (.forge/skills) skills in the result.
func shippedSkillsFor(baseDir string, hasForgeYAML, includeProject bool) (skills []forgeskills.Skill, unavailable error) {
	embedded, err := forgeskills.ListSkills(baseDir)
	if err != nil {
		return nil, nil
	}
	local := func(s forgeskills.Skill) bool { return s.Scope != projectSkillScope || includeProject }
	if !hasForgeYAML {
		return keepSkills(embedded, local), nil
	}
	pf, ok, err := pinnedForgeFor(baseDir)
	if !ok && err == nil {
		return keepSkills(embedded, local), nil
	}
	if err == nil {
		var pinned []forgeskills.Skill
		if pinned, err = pinnedShippedSkills(pf, baseDir); err == nil {
			// The user's own skills shadow a shipped one of the same path,
			// as they do in forge's own listing.
			shadow := map[string]bool{}
			var out []forgeskills.Skill
			for _, s := range embedded {
				if s.Scope != "forge" {
					shadow[s.Path] = true
					if local(s) {
						out = append(out, s)
					}
				}
			}
			for _, s := range pinned {
				if !shadow[s.Path] {
					out = append(out, s)
				}
			}
			return out, nil
		}
	}
	var general []forgeskills.Skill
	for _, s := range embedded {
		if local(s) && (s.Scope != "forge" || s.Emit == "general") {
			general = append(general, s)
		}
	}
	return general, err
}

func keepSkills(skills []forgeskills.Skill, keep func(forgeskills.Skill) bool) []forgeskills.Skill {
	out := skills[:0:0]
	for _, s := range skills {
		if keep(s) {
			out = append(out, s)
		}
	}
	return out
}

// pinnedForgeUnavailable is the forge namespace when the project's forge
// cannot be obtained: what failed, and that nothing else will stand in for it.
func pinnedForgeUnavailable(baseDir, source string, cause error) Definition {
	body := "# Forge skills are unavailable\n\n" +
		"This project pins a forge that could not be obtained, so its skills cannot be shown — " +
		"and the forge built into reliant is a different version, whose guidance would be wrong here.\n\n" +
		"```\n" + strings.TrimSpace(cause.Error()) + "\n```\n\n" +
		"Fix what stopped it (offline? a pin nobody published?), or move the pin deliberately with `" +
		forgepin.CLIName() + " project upgrade`. Every `" + forgepin.CLIName() + "` command in this project " +
		"fails the same way until then.\n"
	return Definition{
		Name:        forgeNamespace,
		Description: forgePurpose + " Unavailable: this project's pinned forge could not be obtained.",
		Body:        body,
		Path:        forgeSyntheticPath(baseDir, ""),
		Scope:       skillscore.ScopeForge,
		Format:      skillscore.SkillFormatClaudeMarkdown,
		SkillDir:    forgeSyntheticPath(baseDir, ""),
		SkillPath:   forgeNamespace,
		Source:      source,
	}
}

// pinnedBodyFor is the body of the forge skill at forgePath in baseDir when the
// project pins another forge and the skill is that forge's (not one of the
// user's, which shadow it), with its keywords: handled reports whether it
// applies.
func pinnedBodyFor(baseDir, forgePath string) (body string, keywords []string, handled bool, err error) {
	if _, err := os.Stat(filepath.Join(baseDir, "forge.yaml")); err != nil {
		return "", nil, false, nil
	}
	if embedded, err := forgeskills.ListSkills(baseDir); err == nil {
		for _, s := range embedded {
			if s.Path == forgePath && s.Scope != "forge" {
				return "", nil, false, nil // the user's file
			}
		}
	}
	pf, ok, err := pinnedForgeFor(baseDir)
	if err != nil {
		return "", nil, true, err
	}
	if !ok {
		return "", nil, false, nil
	}
	body, keywords, err = pinnedSkillBody(pf, baseDir, forgePath)
	return body, keywords, true, err
}
