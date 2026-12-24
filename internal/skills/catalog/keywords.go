package catalog

import (
	"strings"

	"gopkg.in/yaml.v3"
)

// keywordList is a frontmatter `keywords:` list: the search phrases forge
// introduced in forge#3710, which skill search scores like path words
// (forge pkg/skills.Search).
//
// It never fails a parse. A scalar is one phrase and any other shape is
// ignored: Claude and Codex skills are parsed leniently, and before this
// field existed a `keywords:` of any shape there was an unknown key that
// decoded fine. A skill must not stop loading because it gained one.
type keywordList []string

func (k *keywordList) UnmarshalYAML(n *yaml.Node) error {
	var raw []string
	switch n.Kind {
	case yaml.ScalarNode:
		raw = append(raw, n.Value)
	case yaml.SequenceNode:
		for _, item := range n.Content {
			if item.Kind == yaml.ScalarNode {
				raw = append(raw, item.Value)
			}
		}
	}
	*k = cleanKeywords(raw)
	return nil
}

// cleanKeywords trims each phrase and drops the empty ones; nil when none
// is left.
func cleanKeywords(raw []string) []string {
	var out []string
	for _, k := range raw {
		if k = strings.TrimSpace(k); k != "" {
			out = append(out, k)
		}
	}
	return out
}

// contentKeywords reads the `keywords:` list from a SKILL.md's leading
// frontmatter. Like forge's parser, it falls back to reading the block list
// line by line ("  - phrase" under the key) when the frontmatter is not valid
// YAML (an unquoted ": " in a description), so such a skill keeps its
// keywords. nil when there are none.
func contentKeywords(content string) []string {
	rest, ok := strings.CutPrefix(content, "---\n")
	if !ok {
		return nil
	}
	end := strings.Index(rest, "\n---")
	if end < 0 {
		return nil
	}
	block := rest[:end]

	var fm struct {
		Keywords keywordList `yaml:"keywords"`
	}
	if err := yaml.Unmarshal([]byte(block), &fm); err == nil {
		return fm.Keywords
	}

	var raw []string
	inKeywords := false
	for _, line := range strings.Split(block, "\n") {
		if item, ok := strings.CutPrefix(strings.TrimSpace(line), "- "); ok && inKeywords && strings.HasPrefix(line, " ") {
			raw = append(raw, strings.Trim(strings.TrimSpace(item), `"'`))
			continue
		}
		key, _, _ := strings.Cut(line, ":")
		inKeywords = strings.TrimSpace(key) == "keywords"
	}
	return cleanKeywords(raw)
}
