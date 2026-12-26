package skillcatalog

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func TestRenderSkillDropsKeywordLists(t *testing.T) {
	for _, scope := range []SkillScope{SkillScopeProject, SkillScopeUser} {
		t.Run(string(scope), func(t *testing.T) {
			for _, tc := range []struct {
				name string
				list string
			}{
				{"inline", "keywords: [codecov, coverage]\n"},
				{"indented", "keywords:\n  - codecov\n  - coverage\n"},
				{"indentless", "keywords:\n- codecov\n- coverage\n"},
				{"indented blank lines", "keywords:\n\n  - codecov\n\n  - coverage\n"},
				{"indentless blank lines", "keywords:\n\n- codecov\n\n- coverage\n"},
				{"indentless comments", "keywords:\n- codecov\n# more search terms\n\n- coverage\n"},
				{"indentless multiline item", "keywords:\n- >-\n  codecov\n\n- coverage\n"},
			} {
				t.Run(tc.name, func(t *testing.T) {
					home, project := t.TempDir(), t.TempDir()
					t.Setenv("HOME", home)
					t.Setenv("USERPROFILE", home) // os.UserHomeDir on Windows
					root := project
					if scope == SkillScopeUser {
						root = home
					}
					dir := filepath.Join(root, ".forge", "skills", "keyword-render-test")
					if err := os.MkdirAll(dir, 0o755); err != nil {
						t.Fatal(err)
					}
					before := "---\nname: keyword-render-test\n"
					after := "description: Keep this description\naliases:\n- previous-name\n---\n\nBody stays unchanged.\n"
					input := before + tc.list + after
					if got := ParseFrontmatter([]byte(input)); len(got.Keywords) != 2 {
						t.Fatalf("input keywords = %v; want two", got.Keywords)
					}
					if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(input), 0o644); err != nil {
						t.Fatal(err)
					}
					got, err := RenderSkillContentAt(project, "keyword-render-test", SkillAudienceAll, "forge")
					if err != nil {
						t.Fatal(err)
					}
					if string(got) != before+after {
						t.Fatalf("rendered = %q; want %q", got, before+after)
					}
					var fm map[string]any
					block := strings.SplitN(string(got), "---", 3)[1]
					if err := yaml.Unmarshal([]byte(block), &fm); err != nil {
						t.Fatalf("invalid rendered frontmatter: %v", err)
					}
				})
			}
		})
	}
}
