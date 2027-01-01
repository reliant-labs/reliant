package codemod

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/reliant-labs/forge/internal/checksums"
	"github.com/reliant-labs/forge/internal/templates"
)

func init() {
	registerTemplateFix(templateFix{
		name:    "buf-breaking-idempotency",
		version: "v1.24.0",
		short:   "Accept additive idempotency declarations without losing baseline compatibility protection",
		long: `Update the scaffolded proto-breaking workflow to filter only UNKNOWN-to-NO_SIDE_EFFECTS or UNKNOWN-to-IDEMPOTENT findings from buf. All other findings and tool errors still fail. Keep RPC_SAME_IDEMPOTENCY_LEVEL enabled in buf.yaml; forge lint checks naming conventions, not compatibility with shipped clients. Customized workflows are listed for manual integration.

The directional check reads buf's RPC_SAME_IDEMPOTENCY_LEVEL findings, so an
exception a project wrote for that rule before it (buf.yaml's
breaking.except entry, or a breaking.ignore_only entry scoped to some protos)
switches the check off: dropping NO_SIDE_EFFECTS from a shipped read would
pass. Once the workflow has the check, that exception is removed from
buf.yaml, with the comment lines directly above it; every other rule and
entry is kept byte for byte, and the edit is refused unless the result
decodes to the original less exactly that exception. A run that leaves the
old workflow as it is (outside --scope, disowned, a symlink, customized)
leaves the exception too. An exception written in a form this cannot edit
line by line (a flow-style list, a block or multi-line scalar) is listed.`,
		candidatesFor: bufBreakingIdempotencyCandidates,
		rewrite: func(rel string, src []byte) ([]byte, string, string) {
			if rel == bufYAMLRel {
				return rewriteBufIdempotencyException(src)
			}
			return rewriteBufBreakingIdempotency(rel, src)
		},
	})
}

const (
	protoBreakingRel = ".github/workflows/proto-breaking.yml"
	bufYAMLRel       = "buf.yaml"
	// bufIdempotencyRule is the buf breaking rule the directional check
	// reads.
	bufIdempotencyRule = "RPC_SAME_IDEMPOTENCY_LEVEL"
	// protoBreakingCheck opens the directional check's step.
	protoBreakingCheck = "      - name: Check directional proto compatibility\n"
)

// bufBreakingIdempotencyCandidates is the workflow, and buf.yaml when the
// workflow already has the directional check, or THIS run gives it one. An
// exception for the rule is what a project WITHOUT the check needs to land a
// NO_SIDE_EFFECTS declaration, so it is only removed beside the check: a run
// that leaves the old workflow as it is — out of --scope, disowned, a
// symlink, customized — leaves the exception too. Otherwise `forge fix
// buf-breaking-idempotency --scope buf.yaml` removed the exception and kept
// the old workflow, and every additive declaration then failed CI.
func bufBreakingIdempotencyCandidates(dir string, opts Options) ([]string, error) {
	wf, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(protoBreakingRel)))
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	out := []string{protoBreakingRel}
	checked := strings.Contains(string(wf), protoBreakingCheck)
	if !checked {
		checked, err = protoBreakingRewrittenThisRun(dir, opts, wf)
		if err != nil {
			return nil, err
		}
	}
	if _, err := os.Stat(filepath.Join(dir, bufYAMLRel)); err == nil && checked {
		out = append(out, bufYAMLRel)
	}
	return out, nil
}

// protoBreakingRewrittenThisRun reports whether runTemplateFix will rewrite
// the workflow in this run: the same gates it applies to a candidate (in
// scope, not disowned, a regular file reached through no symlink), and a
// workflow rewriteBufBreakingIdempotency can place the check in. The workflow
// sorts before buf.yaml, so with opts.Write it is written first.
func protoBreakingRewrittenThisRun(dir string, opts Options, wf []byte) (bool, error) {
	if !opts.Scope.Contains(protoBreakingRel) {
		return false, nil
	}
	cs, err := checksums.Load(dir)
	if err != nil {
		return false, fmt.Errorf("read forge's ownership state: %w", err)
	}
	if cs.IsDisowned(protoBreakingRel) {
		return false, nil
	}
	root, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return false, err
	}
	if _, info, err := templateFixFile(root, protoBreakingRel); err != nil || info == nil {
		return false, err
	}
	fixed, _, _ := rewriteBufBreakingIdempotency(protoBreakingRel, wf)
	return fixed != nil, nil
}

func rewriteBufBreakingIdempotency(_ string, src []byte) (out []byte, note, next string) {
	rendered, err := templates.CITemplates("github").Render("proto-breaking.yml.tmpl", templates.CIWorkflowData{PermContents: "read"})
	if err != nil {
		return nil, "", "render proto-breaking.yml to integrate the directional compatibility check"
	}
	const marker = "      - uses: bufbuild/buf-action@v1\n"
	s := string(src)
	if strings.Contains(s, protoBreakingCheck) {
		return nil, "", ""
	}
	_, tail, ok := strings.Cut(string(rendered), marker)
	if !ok {
		return nil, "", "render proto-breaking.yml to integrate the directional compatibility check"
	}
	old, _, _ := strings.Cut(tail, protoBreakingCheck)
	old = strings.Replace(old, "          # Install buf; the directional check below filters only additive changes.\n          breaking: false", "          breaking: true", 1)
	if !strings.HasSuffix(s, marker+old) {
		return nil, "", "integrate the directional compatibility check from proto-breaking.yml; keep RPC_SAME_IDEMPOTENCY_LEVEL enabled in buf.yaml"
	}
	return []byte(strings.TrimSuffix(s, marker+old) + marker + tail), "accept additive idempotency declarations while retaining baseline compatibility checks", ""
}

// rewriteBufIdempotencyException removes buf.yaml's exceptions for
// bufIdempotencyRule: a breaking.ignore_only entry for it (whatever files it
// names) and a breaking.except item naming it, each with the comment lines
// directly above it, and an ignore_only or except left empty by that. Every
// other line is kept as it is. A form it cannot edit line by line is listed.
func rewriteBufIdempotencyException(src []byte) (out []byte, note, next string) {
	if !strings.Contains(string(src), bufIdempotencyRule) {
		return nil, "", ""
	}
	var doc yaml.Node
	if err := yaml.Unmarshal(src, &doc); err != nil || doc.Kind != yaml.DocumentNode || len(doc.Content) == 0 {
		return nil, "", ""
	}
	_, breaking := yamlChild(doc.Content[0], "breaking")
	if breaking == nil || breaking.Kind != yaml.MappingNode {
		return nil, "", ""
	}
	const remove = "remove the " + bufIdempotencyRule + " exception from buf.yaml's breaking: section by hand — the proto-breaking workflow's directional check reads that rule's findings, and the exception switches it off"
	lines := strings.SplitAfter(string(src), "\n")
	var cut [][2]int // 1-based inclusive line ranges to delete
	var removed []string

	if k, v := yamlChild(breaking, "ignore_only"); v != nil {
		if v.Kind != yaml.MappingNode || v.Style&yaml.FlowStyle != 0 {
			if yamlMentions(v, bufIdempotencyRule) {
				return nil, "", remove
			}
		} else if i := yamlKeyIndex(v, bufIdempotencyRule); i >= 0 {
			if len(v.Content) == 2 {
				cut = append(cut, yamlEntryLines(breaking, k, lines))
			} else {
				cut = append(cut, yamlEntryLines(v, v.Content[i], lines))
			}
			removed = append(removed, "ignore_only")
		}
	}
	if k, v := yamlChild(breaking, "except"); v != nil {
		switch {
		case v.Kind != yaml.SequenceNode || v.Style&yaml.FlowStyle != 0:
			if yamlMentions(v, bufIdempotencyRule) {
				return nil, "", remove
			}
		default:
			for _, item := range v.Content {
				if item.Kind != yaml.ScalarNode || item.Value != bufIdempotencyRule {
					continue
				}
				// Only an item written on its own line is deleted line by
				// line. A block scalar (`- >-` with the rule on the next
				// line) or a quoted one split over lines spans lines this
				// does not see: deleting the indicator line made the rule's
				// text a continuation of the item before it.
				if item.Style&(yaml.LiteralStyle|yaml.FoldedStyle) != 0 || !strings.Contains(lines[item.Line-1], bufIdempotencyRule) {
					return nil, "", remove
				}
				if len(v.Content) == 1 {
					cut = append(cut, yamlEntryLines(breaking, k, lines))
				} else {
					cut = append(cut, [2]int{item.Line - yamlCommentLines(item.HeadComment), item.Line})
				}
				removed = append(removed, "except")
			}
		}
	}
	if len(cut) == 0 {
		return nil, "", ""
	}
	drop := map[int]bool{}
	for _, r := range cut {
		for n := r[0]; n <= r[1]; n++ {
			drop[n] = true
		}
	}
	var b strings.Builder
	for i, l := range lines {
		if !drop[i+1] {
			b.WriteString(l)
		}
	}
	// The edit is proven before it is written: the result decodes to exactly
	// the original document less the exception — every other rule, entry and
	// value unchanged.
	if !bufExceptionRemovedOnly(src, []byte(b.String())) {
		return nil, "", remove
	}
	return []byte(b.String()), "removed the " + bufIdempotencyRule + " exception (breaking." + strings.Join(removed, ", breaking.") +
		"): the proto-breaking workflow's directional check now judges idempotency changes", ""
}

// bufExceptionRemovedOnly reports whether after decodes to before with
// bufIdempotencyRule taken out of breaking.except and breaking.ignore_only
// (and either removed when that leaves it empty), and nothing else changed.
func bufExceptionRemovedOnly(before, after []byte) bool {
	var want, got map[string]any
	if yaml.Unmarshal(before, &want) != nil || yaml.Unmarshal(after, &got) != nil {
		return false
	}
	if breaking, ok := want["breaking"].(map[string]any); ok {
		dropBufExceptItem(breaking)
		dropBufIgnoreOnlyEntry(breaking)
	}
	return reflect.DeepEqual(want, got)
}

// dropBufExceptItem takes bufIdempotencyRule out of a decoded breaking
// section's except list, and the list when that empties it.
func dropBufExceptItem(breaking map[string]any) {
	except, ok := breaking["except"].([]any)
	if !ok {
		return
	}
	kept := []any{}
	for _, r := range except {
		if r != bufIdempotencyRule {
			kept = append(kept, r)
		}
	}
	if len(kept) == 0 {
		delete(breaking, "except")
		return
	}
	breaking["except"] = kept
}

// dropBufIgnoreOnlyEntry takes bufIdempotencyRule's entry out of a decoded
// breaking section's ignore_only, and ignore_only when that empties it.
func dropBufIgnoreOnlyEntry(breaking map[string]any) {
	only, ok := breaking["ignore_only"].(map[string]any)
	if !ok {
		return
	}
	delete(only, bufIdempotencyRule)
	if len(only) == 0 {
		delete(breaking, "ignore_only")
	}
}

// yamlChild is m's entry for key (key and value nodes), nils when absent.
func yamlChild(m *yaml.Node, key string) (*yaml.Node, *yaml.Node) {
	if i := yamlKeyIndex(m, key); i >= 0 {
		return m.Content[i], m.Content[i+1]
	}
	return nil, nil
}

// yamlKeyIndex is the index of key's key node in mapping m, -1 when absent.
func yamlKeyIndex(m *yaml.Node, key string) int {
	if m == nil || m.Kind != yaml.MappingNode {
		return -1
	}
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			return i
		}
	}
	return -1
}

// yamlMentions reports whether any scalar under n is value.
func yamlMentions(n *yaml.Node, value string) bool {
	if n.Kind == yaml.ScalarNode && n.Value == value {
		return true
	}
	for _, c := range n.Content {
		if yamlMentions(c, value) {
			return true
		}
	}
	return false
}

// yamlEntryLines is the 1-based inclusive line range of mapping m's entry
// whose key node is key: its head comment, the key, and its value, up to the
// line before the next entry's head comment (or, for the last entry, the
// value's last line).
func yamlEntryLines(m, key *yaml.Node, lines []string) [2]int {
	start := key.Line - yamlCommentLines(key.HeadComment)
	end := yamlLastLine(m.Content[yamlKeyIndexNode(m, key)+1])
	if i := yamlKeyIndexNode(m, key); i+2 < len(m.Content) {
		next := m.Content[i+2]
		end = next.Line - yamlCommentLines(next.HeadComment) - 1
	}
	// A blank line after the entry stays, as the separation it was.
	for end > key.Line && strings.TrimSpace(lines[end-1]) == "" {
		end--
	}
	return [2]int{start, end}
}

func yamlKeyIndexNode(m, key *yaml.Node) int {
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i] == key {
			return i
		}
	}
	return -1
}

// yamlLastLine is the last line any node under n is on.
func yamlLastLine(n *yaml.Node) int {
	last := n.Line
	for _, c := range n.Content {
		if l := yamlLastLine(c); l > last {
			last = l
		}
	}
	return last
}

// yamlCommentLines is how many lines a node's head comment spans.
func yamlCommentLines(c string) int {
	if c == "" {
		return 0
	}
	return strings.Count(c, "\n") + 1
}
