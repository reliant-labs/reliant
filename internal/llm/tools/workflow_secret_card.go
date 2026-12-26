// Copyright (c) 2025 Reliant Labs
package tools

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/aymanbagabas/go-udiff"
	"google.golang.org/protobuf/types/known/structpb"
	"gopkg.in/yaml.v3"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/secretasks"
	"github.com/reliant-labs/reliant/internal/workflow/closuredigest"
	"github.com/reliant-labs/reliant/internal/workflow/model"
	"github.com/reliant-labs/reliant/internal/workflow/workflowref"
	"github.com/reliant-labs/reliant/internal/workflow/workflowsource"
	wfyaml "github.com/reliant-labs/reliant/internal/workflow/yaml"
)

// What a change to a workflow with secrets is shown as, and what decides
// whether it needs a card at all. Both read the PARSED definitions, before
// and after, never the text alone: a host is taken from the requests the
// workflow's actions make, a comment naming a URL is not one, and every
// workflow it runs by ref is resolved as run start resolves it, because a
// child runs inside the parent's run and its secrets resolve under the
// parent's name. A card is never cut short: a change too large to show
// whole is refused, to be made in smaller steps.

// workflowSide is what one definition (before or after the change) sends
// where. It is part of the approval hash, so a card approves the hosts and
// children it showed.
type workflowSide struct {
	// Unparsed: the definition did not parse, so nothing below is known.
	Unparsed bool `json:"unparsed,omitempty"`
	// Hosts are the literal hosts its own requests name.
	Hosts []string `json:"hosts,omitempty"`
	// ExprHosts are its own nodes whose request host (or scheme) is built
	// from an expression.
	ExprHosts []string `json:"expr_hosts,omitempty"`
	// Refs is every workflow it runs by ref, transitively.
	Refs []workflowRefInfo `json:"refs,omitempty"`

	// inputs is the 1-based lines of its top-level inputs block: an input's
	// default can be the host a templated URL is built from.
	inputs map[int]bool
	// decides: it, or a workflow it runs by ref, may approve or deny
	// requests. Not in the hash, which covers the definition it is read from.
	decides bool
}

// workflowRefInfo is one workflow a definition runs by ref.
type workflowRefInfo struct {
	Ref string `json:"ref"`
	// Node names the node that runs it, through the chain of refs above.
	Node       string   `json:"node"`
	Secrets    []string `json:"secrets,omitempty"`
	Hosts      []string `json:"hosts,omitempty"`
	ExprHosts  []string `json:"expr_hosts,omitempty"`
	Unresolved string   `json:"unresolved,omitempty"`

	decides bool // see workflowSide.decides
}

const (
	// workflowRefDepth bounds how deep refs are followed; deeper is
	// unresolved, which asks.
	workflowRefDepth = 8
	// workflowRefLimit bounds how many refs one definition's walk follows.
	workflowRefLimit = 32
)

// analyze reads both definitions with the loader run start uses.
func (c *workflowChange) analyze(ctx context.Context, repo workflowsource.ProjectStore, drafts workflowsource.DraftReads) {
	store := workflowsource.NewStore(repo, drafts)
	loaderFor := func(self *reliantv1.Workflow) func(string) (*reliantv1.Workflow, error) {
		return workflowToolLoader(ctx, store, self)
	}
	c.Before = analyzeWorkflow(c.OldDef, loaderFor)
	c.After = analyzeWorkflow(c.NewDef, loaderFor)
}

// analyzeWorkflow reads one definition. A nil loaderFor resolves no ref.
func analyzeWorkflow(def string, loaderFor func(self *reliantv1.Workflow) func(string) (*reliantv1.Workflow, error)) workflowSide {
	if strings.TrimSpace(def) == "" {
		return workflowSide{}
	}
	// The text is read too, for a definition that does not parse.
	side := workflowSide{inputs: topLevelBlockLines(def, "inputs"), decides: model.TargetsApprovalDecision(def)}
	wf, err := wfyaml.ParseDraftWorkflow([]byte(def))
	if err != nil {
		side.Unparsed = true
		return side
	}
	side.Hosts, side.ExprHosts = workflowRequestHosts(wf)
	var load func(string) (*reliantv1.Workflow, error)
	if loaderFor != nil {
		load = loaderFor(wf)
	}
	side.Refs = resolveWorkflowRefs(wf, load)
	side.decides = side.decides || decidesApprovals(wf) || slices.ContainsFunc(side.Refs, func(r workflowRefInfo) bool { return r.decides })
	return side
}

// workflowRequestKey matches an action input that names where a request
// goes: url, base_url, endpoint, host, domain, uri and the like.
var workflowRequestKey = regexp.MustCompile(`(?i)(url|uri|endpoint|host|hostname|domain)$`)

// workflowRequestHosts is the literal hosts wf's actions send requests to,
// and the nodes whose host is built from an expression, both sorted.
func workflowRequestHosts(wf *reliantv1.Workflow) (hosts, exprNodes []string) {
	hostSet, exprSet := map[string]bool{}, map[string]bool{}
	closuredigest.WalkNodes(wf, func(path string, node *reliantv1.Node) {
		action := node.GetAction()
		if action == nil {
			return
		}
		for key, value := range action.GetWith() {
			eachRequestTarget(key, value, func(target string) {
				host, expr := requestHost(target)
				switch {
				case expr:
					exprSet[path] = true
				case host != "":
					hostSet[host] = true
				}
			})
		}
	})
	return sortedSet(hostSet), sortedSet(exprSet)
}

// eachRequestTarget calls fn with every string under a request-naming key,
// however deep in the action's inputs.
func eachRequestTarget(key string, v *structpb.Value, fn func(string)) {
	switch k := v.GetKind().(type) {
	case *structpb.Value_StringValue:
		if workflowRequestKey.MatchString(key) {
			fn(k.StringValue)
		}
	case *structpb.Value_StructValue:
		for kk, vv := range k.StructValue.GetFields() {
			eachRequestTarget(kk, vv, fn)
		}
	case *structpb.Value_ListValue:
		for _, vv := range k.ListValue.GetValues() {
			eachRequestTarget(key, vv, fn)
		}
	}
}

// requestHost is the host a request target names, or expr when its scheme
// or host is built from an expression ("https://{{ inputs.host }}/x",
// "{{ inputs.base }}/x").
func requestHost(target string) (host string, expr bool) {
	target = strings.TrimSpace(target)
	rest := target
	if i := strings.Index(target, "://"); i >= 0 {
		if strings.Contains(target[:i], "{{") {
			return "", true
		}
		rest = target[i+3:]
	}
	authority := rest
	if i := strings.IndexAny(authority, "/?#"); i >= 0 {
		authority = authority[:i]
	}
	if strings.Contains(authority, "{{") || (authority == "" && strings.Contains(target, "{{")) {
		return "", true
	}
	if i := strings.LastIndex(authority, "@"); i >= 0 {
		authority = authority[i+1:]
	}
	return strings.ToLower(flattenLine(authority)), false
}

// resolveWorkflowRefs follows wf's refs transitively, each workflow once,
// to workflowRefDepth. One that cannot be followed is recorded unresolved.
func resolveWorkflowRefs(wf *reliantv1.Workflow, load func(string) (*reliantv1.Workflow, error)) []workflowRefInfo {
	seen := map[string]bool{}
	if wf.GetName() != "" {
		seen[workflowref.RefKey(wf.GetName())] = true
	}
	var out []workflowRefInfo
	var walk func(w *reliantv1.Workflow, via string, depth int)
	walk = func(w *reliantv1.Workflow, via string, depth int) {
		for _, site := range closuredigest.RefSites(w) {
			info := workflowRefInfo{Ref: site.Ref, Node: via + site.Node}
			if site.Expr {
				info.Unresolved = "the ref is an expression"
				out = append(out, info)
				continue
			}
			key := workflowref.RefKey(site.Ref)
			if seen[key] {
				continue
			}
			seen[key] = true
			if depth >= workflowRefDepth || len(out) >= workflowRefLimit {
				info.Unresolved = "refs nest too deep, or too many, to follow"
				out = append(out, info)
				continue
			}
			var child *reliantv1.Workflow
			err := errors.New("no workflow loader")
			if load != nil {
				child, err = load(site.Ref)
			}
			if err != nil || child == nil {
				info.Unresolved = "it could not be resolved"
				out = append(out, info)
				continue
			}
			for name := range child.GetSecrets() {
				info.Secrets = append(info.Secrets, name)
			}
			sort.Strings(info.Secrets)
			info.Hosts, info.ExprHosts = workflowRequestHosts(child)
			info.decides = decidesApprovals(child)
			out = append(out, info)
			walk(child, info.Node+" → "+site.Ref+": ", depth+1)
		}
	}
	walk(wf, "", 0)
	return out
}

// topLevelBlockLines is the 1-based lines of the top-level key's block,
// from its key to the line before the next top-level key.
func topLevelBlockLines(def, key string) map[int]bool {
	var doc yaml.Node
	if yaml.Unmarshal([]byte(def), &doc) != nil || len(doc.Content) == 0 || doc.Content[0].Kind != yaml.MappingNode {
		return nil
	}
	top := doc.Content[0]
	last := strings.Count(def, "\n") + 1
	lines := map[int]bool{}
	for i := 0; i+1 < len(top.Content); i += 2 {
		if top.Content[i].Value != key {
			continue
		}
		end := last
		if i+2 < len(top.Content) {
			end = top.Content[i+2].Line - 1
		}
		for l := top.Content[i].Line; l <= end; l++ {
			lines[l] = true
		}
	}
	return lines
}

// hosts is every literal host the side sends to, its children's included.
func (s workflowSide) allHosts() []string {
	set := map[string]bool{}
	for _, h := range s.Hosts {
		set[h] = true
	}
	for _, r := range s.Refs {
		for _, h := range r.Hosts {
			set[h] = true
		}
	}
	return sortedSet(set)
}

// exprHosts is every node, its children's included, whose host is built
// from an expression.
func (s workflowSide) exprHosts() []string {
	var out []string
	out = append(out, s.ExprHosts...)
	for _, r := range s.Refs {
		for _, n := range r.ExprHosts {
			out = append(out, n+" in "+r.Ref)
		}
	}
	return out
}

// childSecrets reports whether a workflow the side runs declares secrets,
// or may (it could not be resolved).
func (s workflowSide) childSecrets() bool {
	for _, r := range s.Refs {
		if len(r.Secrets) > 0 || r.Unresolved != "" {
			return true
		}
	}
	return false
}

// workflowDiffLine is one line of the change's unified diff: its marker
// and text, and whether it can move a request's host.
type workflowDiffLine struct {
	text string
	host bool
}

// workflowHunk reads a unified diff hunk header.
var workflowHunk = regexp.MustCompile(`^@@ -(\d+)(?:,\d+)? \+(\d+)(?:,\d+)? @@`)

// workflowURLLine matches a definition line that carries a URL or a host:
// anything with "://", and any key ending in url, uri, endpoint, host,
// hostname or domain (url:, base_url:, endpoint:, host:, …).
var workflowURLLine = regexp.MustCompile(`(?i)(://|[a-z0-9_-]*(url|uri|endpoint|host|hostname|domain)["']?\s*:)`)

// diff is the change's unified diff, without its file header. A changed
// line is a host line when it carries a URL or host, or sits in the inputs
// block, where a templated URL's host can come from.
func (c workflowChange) diff() []workflowDiffLine {
	before, after := c.OldDef, c.NewDef
	if before != "" && !strings.HasSuffix(before, "\n") {
		before += "\n"
	}
	if after != "" && !strings.HasSuffix(after, "\n") {
		after += "\n"
	}
	var out []workflowDiffLine
	oldLine, newLine := 0, 0
	for _, line := range strings.Split(udiff.Unified("before", "after", before, after), "\n") {
		if line == "" || strings.HasPrefix(line, "--- ") || strings.HasPrefix(line, "+++ ") || strings.HasPrefix(line, `\ No newline`) {
			continue
		}
		d := workflowDiffLine{text: strings.TrimRight(strings.ReplaceAll(line, "\t", "    "), " \r")}
		switch line[0] {
		case '@':
			if m := workflowHunk.FindStringSubmatch(line); m != nil {
				oldLine, _ = strconv.Atoi(m[1])
				newLine, _ = strconv.Atoi(m[2])
			}
		case '-':
			d.host = workflowURLLine.MatchString(line[1:]) || c.Before.inputs[oldLine]
			oldLine++
		case '+':
			d.host = workflowURLLine.MatchString(line[1:]) || c.After.inputs[newLine]
			newLine++
		default:
			oldLine++
			newLine++
		}
		if strings.TrimSpace(d.text) == "" {
			d.text = "·"
		}
		out = append(out, d)
	}
	return out
}

const (
	// workflowCardLineRunes is the width a long line wraps at: nothing is
	// cut, a continuation line carries the rest.
	workflowCardLineRunes = 300
	// workflowCardDiffLines, workflowCardURLLines, workflowCardHosts and
	// workflowCardRefs are the most a card shows. A change past any of them
	// is refused, never shown in part.
	workflowCardDiffLines = 400
	workflowCardURLLines  = 40
	workflowCardHosts     = 20
	workflowCardRefs      = 20
)

// errWorkflowCardTooLarge is the refusal of a change whose card would not
// show it whole.
func errWorkflowCardTooLarge(why string) error {
	return fmt.Errorf("this change is too large to approve on one card (%s); make the change in smaller steps", why)
}

// card is the approval card: a lead, labelled rows, the changed URL and
// host lines and the workflows it runs, then the whole diff as technical
// lines (the layout frontends/web/src/lib/approvalCard.ts reads). Every row
// and note is one line, so a definition cannot forge a row or the details
// heading. A change it cannot show whole is an error.
func (c workflowChange) card() (string, error) {
	name := flattenLine(c.NewName)
	ownBefore, ownAfter := c.secretsBefore(), c.secretsAfter()
	declares := "It declares secrets"
	if len(ownBefore) == 0 && len(ownAfter) == 0 {
		declares = "A workflow it runs declares secrets, or may"
	}
	verb := "edit"
	switch {
	case c.DraftID == "":
		verb = "create"
	case c.Tool == WriteWorkflowToolName:
		verb = "replace"
	}
	lines := []string{fmt.Sprintf("Allow the agent to %s workflow “%s”? %s; check where its requests send them.", verb, name, declares)}

	switch {
	case len(ownBefore) == 0 && len(ownAfter) == 0:
		lines = append(lines, "Secrets: none in this workflow itself; see the workflows it runs")
	case c.DraftID != "" && strings.Join(ownBefore, ",") != strings.Join(ownAfter, ","):
		lines = append(lines, "Secrets before: "+secretList(ownBefore), "Secrets after: "+secretList(ownAfter))
	default:
		lines = append(lines, "Secrets: "+secretList(ownAfter))
	}
	if c.DraftID != "" && c.OldName != c.NewName {
		lines = append(lines, "Renamed: "+flattenLine(c.OldName)+" → "+name)
	}
	asks, err := c.secretAskLines()
	if err != nil {
		return "", err
	}
	lines = append(lines, asks...)

	added, removed := setDiff(c.Before.allHosts(), c.After.allHosts())
	if n := len(added) + len(removed); n > workflowCardHosts {
		return "", errWorkflowCardTooLarge(fmt.Sprintf("%d hosts added or removed, more than %d", n, workflowCardHosts))
	}
	expr := append(c.Before.exprHosts(), c.After.exprHosts()...)
	expr = sortedSet(toSet(expr))
	if len(expr) > workflowCardHosts {
		return "", errWorkflowCardTooLarge(fmt.Sprintf("%d nodes build their host from an expression, more than %d", len(expr), workflowCardHosts))
	}
	unknown := len(expr) > 0 || c.Before.Unparsed || c.After.Unparsed
	lines = append(lines, "Hosts added: "+hostsValue(added, unknown), "Hosts removed: "+hostsValue(removed, unknown))
	if len(expr) > 0 {
		lines = append(lines, "Host built from an expression: in node "+backtickList(expr)+"; read every changed line")
	}
	if c.Before.Unparsed || c.After.Unparsed {
		lines = append(lines, "Definition not readable: a version of it could not be parsed, so its hosts are unknown; read every changed line")
	}

	diff := c.diff()
	var urlNotes []string
	hostLines := 0
	for _, d := range diff {
		if d.host {
			hostLines++
			urlNotes = append(urlNotes, wrapCardLine(d.text[:1]+" "+flattenLine(d.text[1:]))...)
		}
	}
	if len(urlNotes) > workflowCardURLLines {
		return "", errWorkflowCardTooLarge(fmt.Sprintf("%d URL and host lines changed, more than %d", len(urlNotes), workflowCardURLLines))
	}
	switch {
	case hostLines == 0 && unknown:
		lines = append(lines, "URL and host lines changed: 0 matched, but a host is built from an expression or unreadable; read every changed line")
	case hostLines == 0:
		lines = append(lines, "URL and host lines changed: none")
	default:
		lines = append(lines, fmt.Sprintf("URL and host lines changed: %d", hostLines))
	}
	lines = append(lines, urlNotes...)

	refs := c.refNotes()
	if len(refs) > workflowCardRefs {
		return "", errWorkflowCardTooLarge(fmt.Sprintf("it runs %d workflows by ref, more than %d", len(refs), workflowCardRefs))
	}
	lines = append(lines, refs...)
	lines = append(lines, "Status: "+c.Status)

	lines = append(lines, "", cardDetailsHeading, "Operation: "+c.Tool)
	if c.DraftID != "" {
		lines = append(lines, "Workflow ID: "+c.DraftID, fmt.Sprintf("Version: %d", c.Version))
	}
	lines = append(lines, "Diff:")
	var shown []string
	for _, d := range diff {
		shown = append(shown, wrapCardLine(d.text)...)
	}
	if len(shown) > workflowCardDiffLines {
		return "", errWorkflowCardTooLarge(fmt.Sprintf("a %d-line diff, more than %d", len(shown), workflowCardDiffLines))
	}
	lines = append(lines, shown...)
	return strings.Join(lines, "\n"), nil
}

// refNotes is one line per workflow the definition runs after the change,
// and one per workflow it no longer runs.
func (c workflowChange) refNotes() []string {
	var notes []string
	after := map[string]bool{}
	for _, r := range c.After.Refs {
		after[r.Node+"\x00"+r.Ref] = true
		head := fmt.Sprintf("Runs `%s` (node `%s`): ", flattenLine(r.Ref), flattenLine(r.Node))
		if r.Unresolved != "" {
			notes = append(notes, head+r.Unresolved+", so it may declare secrets and send them anywhere")
			continue
		}
		note := head + "secrets " + secretList(r.Secrets) + "; hosts " + hostsValue(r.Hosts, len(r.ExprHosts) > 0)
		if len(r.ExprHosts) > 0 {
			note += "; host built from an expression in node " + backtickList(r.ExprHosts)
		}
		notes = append(notes, note)
	}
	for _, r := range c.Before.Refs {
		if !after[r.Node+"\x00"+r.Ref] {
			notes = append(notes, fmt.Sprintf("No longer runs `%s` (node `%s`)", flattenLine(r.Ref), flattenLine(r.Node)))
		}
	}
	return notes
}

// wrapCardLine splits a long line at workflowCardLineRunes; each
// continuation keeps the diff marker and starts with "…".
func wrapCardLine(line string) []string {
	runes := []rune(line)
	if len(runes) <= workflowCardLineRunes {
		return []string{line}
	}
	marker := string(runes[0])
	out := []string{string(runes[:workflowCardLineRunes])}
	for rest := runes[workflowCardLineRunes:]; len(rest) > 0; {
		n := min(len(rest), workflowCardLineRunes)
		out = append(out, marker+"…"+string(rest[:n]))
		rest = rest[n:]
	}
	return out
}

func secretList(names []string) string {
	if len(names) == 0 {
		return "none"
	}
	return flattenLine(strings.Join(names, ", "))
}

// hostsValue lists hosts. When a host is built from an expression or the
// definition is unreadable, an empty list is "unknown", never "none".
func hostsValue(hosts []string, unknown bool) string {
	switch {
	case len(hosts) > 0:
		return flattenLine(strings.Join(hosts, ", "))
	case unknown:
		return "unknown: a host is built from an expression or unreadable"
	}
	return "none"
}

func backtickList(items []string) string {
	quoted := make([]string, len(items))
	for i, item := range items {
		quoted[i] = "`" + flattenLine(item) + "`"
	}
	return strings.Join(quoted, ", ")
}

// setDiff is what after has that before lacks, and the reverse.
func setDiff(before, after []string) (added, removed []string) {
	was, is := toSet(before), toSet(after)
	for _, h := range after {
		if !was[h] {
			added = append(added, h)
		}
	}
	for _, h := range before {
		if !is[h] {
			removed = append(removed, h)
		}
	}
	return added, removed
}

func toSet(items []string) map[string]bool {
	set := make(map[string]bool, len(items))
	for _, item := range items {
		set[item] = true
	}
	return set
}

func sortedSet(set map[string]bool) []string {
	if len(set) == 0 {
		return nil
	}
	out := make([]string, 0, len(set))
	for item := range set {
		out = append(out, item)
	}
	sort.Strings(out)
	return out
}

// workflowCardAsks is the most secret requests a card lists.
const workflowCardAsks = 20

// secretAskLines is one row per secret the definition after the change asks
// for (mint: or request:), hosts first, and a note that approving the change
// as an owner or admin of the organization approves them too: the save files
// them, and the approver's app decides them at control-plane, as them.
func (c workflowChange) secretAskLines() ([]string, error) {
	if c.After.Unparsed || strings.TrimSpace(c.NewDef) == "" {
		return nil, nil
	}
	wf, err := wfyaml.ParseDraftWorkflow([]byte(c.NewDef))
	if err != nil {
		return nil, nil
	}
	asks, _ := secretasks.All(wf)
	if len(asks) == 0 {
		return nil, nil
	}
	if len(asks) > workflowCardAsks {
		return nil, errWorkflowCardTooLarge(fmt.Sprintf("it asks for %d secrets, more than %d", len(asks), workflowCardAsks))
	}
	lines := make([]string, 0, len(asks)+1)
	for _, a := range asks {
		lines = append(lines, "Secret request: "+flattenLine(a.Describe()))
	}
	note := "Secret requests: filed for the saved version; approving this as an owner or admin of the organization approves them too"
	if c.status != db.WorkflowDraftStatusComplete {
		note = "Secret requests: not filed while the workflow is a draft"
	}
	return append(lines, note), nil
}
