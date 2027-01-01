package skillcatalog

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A skill's former name is public surface (prompts, workflows and other
// skills load it by that name), so a rename keeps it loading: the current
// body, headed by a note naming the new path.
func TestShippedSkillAliasLoadsTheRenamedSkill(t *testing.T) {
	target, err := LoadShipped("migration/port-go")
	if err != nil {
		t.Fatalf("LoadShipped(migration/port-go): %v", err)
	}
	for _, old := range []string{"migration", "forge/migration"} {
		body, err := LoadShipped(old)
		if err != nil {
			t.Fatalf("LoadShipped(%q): %v; a renamed skill's former name must keep loading", old, err)
		}
		text := string(body)
		if !strings.Contains(text, "Note: `migration` is the former name of this skill; it is now `migration/port-go`.") {
			t.Errorf("LoadShipped(%q) carries no deprecation note naming the new path:\n%.400s", old, text)
		}
		if !strings.HasPrefix(text, "---\nname: migration/port-go\n") {
			t.Errorf("LoadShipped(%q) must keep the target's frontmatter first, got:\n%.200s", old, text)
		}
		if got, want := len(body), len(target)+len(aliasDeprecationNote("migration", "migration/port-go")); got != want {
			t.Errorf("LoadShipped(%q) is %d bytes, want the target's %d plus the note", old, got, want)
		}
	}
}

// Every listing surface sees the alias as an entry of its own, so a harness
// that builds its catalog from the listing (reliant does) still resolves the
// old name; the entry says where the skill went.
func TestShippedSkillAliasIsListedWithItsTarget(t *testing.T) {
	skills, err := List("")
	if err != nil {
		t.Fatal(err)
	}
	var alias *SkillMeta
	for i := range skills {
		if skills[i].Path == "migration" {
			alias = &skills[i]
		}
	}
	if alias == nil {
		t.Fatal("the listing has no `migration` entry: the former name dropped out of every catalog built from it")
	}
	if alias.AliasOf != "migration/port-go" {
		t.Errorf("migration lists with AliasOf %q, want migration/port-go", alias.AliasOf)
	}
	if !strings.HasPrefix(alias.Description, "Renamed to `migration/port-go`") {
		t.Errorf("migration's listed description does not say it moved: %q", alias.Description)
	}
	body, err := alias.Body()
	if err != nil || !strings.Contains(string(body), "it is now `migration/port-go`") {
		t.Errorf("the alias entry's Body() = %d bytes, err %v; want the target with the note", len(body), err)
	}

	pub, err := ListSkillsAt("")
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, s := range pub {
		if s.Path == "migration" {
			found = s.AliasOf == "migration/port-go"
		}
	}
	if !found {
		t.Error("ListSkillsAt (pkg/skills' listing) does not carry migration with AliasOf migration/port-go")
	}

	rendered, err := RenderSkillContentAt("", "forge/migration", SkillAudienceAll, "reliant forge")
	if err != nil || !strings.Contains(string(rendered), "`reliant forge skill load migration/port-go`") {
		t.Errorf("RenderSkillContentAt(migration) = err %v; want the note under the mount's command name:\n%.400s", err, rendered)
	}
}

// An alias never shadows a real skill, never names two skills, and is a valid
// skill path; the listing drops a bad one silently, so this guard is where it
// fails loudly.
func TestShippedSkillAliasesAreUnambiguous(t *testing.T) {
	shipped, err := ListShipped()
	if err != nil {
		t.Fatal(err)
	}
	real := map[string]bool{}
	for _, s := range shipped {
		if s.AliasOf == "" {
			real[s.Path] = true
		}
	}
	claimedBy := map[string]string{}
	for _, s := range shipped {
		if s.AliasOf != "" {
			continue
		}
		for _, alias := range s.Aliases {
			alias = strings.TrimPrefix(alias, "forge/")
			if err := checkShippedSkillPath(alias); err != nil {
				t.Errorf("skill %q declares alias %q, which is not a skill path: %v", s.Path, alias, err)
			}
			if real[alias] {
				t.Errorf("skill %q declares alias %q, which is a real skill: the real one wins and the alias is dead", s.Path, alias)
			}
			if other, dup := claimedBy[alias]; dup {
				t.Errorf("alias %q is declared by both %q and %q", alias, other, s.Path)
			}
			claimedBy[alias] = s.Path
		}
	}
}

// A project's own skill at a former path wins over forge's alias, exactly as
// it wins over a forge skill of that name.
func TestProjectSkillAtAnAliasPathWins(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, ".forge", "skills", "migration")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	own := "---\nname: migration\ndescription: The team's own migration runbook, not forge's.\n---\n\nours\n"
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(own), 0o644); err != nil {
		t.Fatal(err)
	}
	body, scope, err := resolveSkillContentAt(root, "migration")
	if err != nil {
		t.Fatal(err)
	}
	if scope != SkillScopeProject || string(body) != own {
		t.Errorf("resolve(migration) = scope %s, body %q; want the project's own skill", scope, body)
	}
}

func TestParseFrontmatterReadsAliases(t *testing.T) {
	meta := ParseFrontmatter([]byte("---\nname: a/b\ndescription: d\naliases: [a, ' c ', \"\"]\n---\nbody\n"))
	if got := strings.Join(meta.Aliases, ","); got != "a,c" {
		t.Errorf("aliases = %q, want a,c", got)
	}
}
