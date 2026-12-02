// Copyright (c) 2025 Reliant Labs
package tools

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/aymanbagabas/go-udiff"
	"gopkg.in/yaml.v3"

	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/automationpolicy"
	"github.com/reliant-labs/reliant/internal/ctxkeys"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/rctx"
	wfyaml "github.com/reliant-labs/reliant/internal/workflow/yaml"
)

// A workflow that declares `secrets:` may be allowed a hosted secret, and
// that allowance names the workflow, not its content. So whoever can change
// the definition can change where the secret is sent: repoint a request's
// url and the next run hands the secret to that host. create_workflow,
// edit_workflow and write_workflow therefore need the person's approval card
// whenever the definition declares secrets before OR after the call — an
// edit that adds them, a rename, and a replacement that drops them included.
// The card shows the diff with its URL and host lines first, and names the
// secrets. An unattended run is refused: nobody can see a card. A call that
// touches no secrets either side is unchanged.
//
// The approval binds to exactly the change the card showed (workflowChange's
// hash, which covers the definition as read and as it would be saved), and
// the execution saves only over the version it read, so a workflow that moved
// on between the card and the save is refused, not overwritten.

// workflowChange is what one workflow tool call would save, computed exactly
// as its execution computes it, without writing anything.
type workflowChange struct {
	Tool string `json:"tool"`
	// DraftID and Version are the draft the call writes and the version it
	// read; empty and 0 for create_workflow.
	DraftID string `json:"draft_id,omitempty"`
	Version int64  `json:"version,omitempty"`
	OldName string `json:"old_name,omitempty"`
	OldDef  string `json:"old_definition,omitempty"`
	NewName string `json:"new_name"`
	NewSlug string `json:"new_slug"`
	NewDef  string `json:"new_definition"`
	Status  string `json:"status"`

	// What the execution saves with, never part of the hash.
	status db.WorkflowDraftStatus
	check  workflowToolCheck
	draft  *db.WorkflowDraft
}

// workflowApprovalTool is a workflow tool with the approval hook: the
// generic tool executes, and PrepareAutomation plans the call with the same
// plan its execution uses.
type workflowApprovalTool[P any] struct {
	Tool
	repo runCallerStore
	plan func(*rctx.ToolContext, P) (workflowChange, *ToolResponse)
}

// Preserve the approval hook when a workflow/global setting binds parameters.
func (t *workflowApprovalTool[P]) Bindings() Bindings { return t.Tool.(BindableTool).Bindings() }
func (t *workflowApprovalTool[P]) WithBindings(bindings Bindings) (Tool, error) {
	bound, err := t.Tool.(BindableTool).WithBindings(bindings)
	if err != nil {
		return t, err
	}
	clone := *t
	clone.Tool = bound
	return &clone, nil
}

// PrepareAutomation implements AutomationApprovalTool.
func (t *workflowApprovalTool[P]) PrepareAutomation(ctx *rctx.ToolContext, call ToolCall, unattended bool) (ActivationPreview, bool, error) {
	p, decoded, err := decodeWorkflowCall[P](t, call)
	if err != nil {
		return ActivationPreview{}, false, err
	}
	if !decoded {
		// Input only the execution's schema repair can read raises no card:
		// the execution then refuses a change with secrets, as no card
		// approved it, and saves any other change as before.
		return ActivationPreview{}, false, nil
	}
	return prepareWorkflowChange(ctx, t.repo, call, unattended, func(tc *rctx.ToolContext) (workflowChange, bool) {
		change, failure := t.plan(tc, p)
		return change, failure == nil
	})
}

// workflowSecretsHashPrefix versions the approval hash.
const workflowSecretsHashPrefix = "workflow_secrets:v1:"

// workflowSecretsUnattended is the refusal of such a change in an unattended run.
const workflowSecretsUnattended = "this workflow declares secrets, so changing it needs the person's approval card, and an unattended run cannot show one; nothing was saved"

// workflowSecretsNote is what the tools' descriptions say about the card.
//
//nolint:gosec // G101: a tool description that names secrets, not a credential.
const workflowSecretsNote = "\n\n**Workflows with secrets:** when the workflow declares `secrets:` before or after the change (including a change that adds or removes them, or renames the workflow), the person must approve the change on a card that shows the diff and every URL and host change; it is refused in an unattended run. Make one change per turn to such a workflow: the approval covers the workflow exactly as you read it."

func (c workflowChange) secretsBefore() []string { return declaredWorkflowSecrets(c.OldDef) }
func (c workflowChange) secretsAfter() []string  { return declaredWorkflowSecrets(c.NewDef) }

// holdsSecrets reports whether the change needs the person's card.
func (c workflowChange) holdsSecrets() bool {
	return len(c.secretsBefore()) > 0 || len(c.secretsAfter()) > 0
}

// hash binds an approval to exactly this change.
func (c workflowChange) hash() string {
	b, _ := json.Marshal(c)
	sum := sha256.Sum256(b)
	return workflowSecretsHashPrefix + hex.EncodeToString(sum[:])
}

// workflowSecretsRefusal is "" when the calling tool call may save c: c
// touches no secrets, or the person approved exactly c on this call's card.
// Otherwise it is the refusal the model sees.
func workflowSecretsRefusal(ctx *rctx.ToolContext, c workflowChange) string {
	if !c.holdsSecrets() {
		return ""
	}
	exec := automationpolicy.From(ctx.Context)
	if exec.Unattended {
		return "This workflow declares secrets, so changing it needs the person's approval card, and an unattended run cannot show one. Nothing was saved."
	}
	if callID := currentToolCallID(ctx); callID != "" && exec.Approvals[callID] == c.hash() {
		return ""
	}
	return fmt.Sprintf("Workflow %q declares secrets, so this change needs the person's approval card in an interactive chat, for exactly this change to the workflow as it is now. Nothing was saved. If the workflow changed since the card, read it again with get_workflow and make the change again.", c.NewName)
}

// prepareWorkflowChange is the AutomationApprovalTool half every workflow
// tool shares: plan the call as its execution would, and ask for a card only
// when the change touches secrets. A call that would fail anyway raises no
// card; its execution reports why.
func prepareWorkflowChange(ctx *rctx.ToolContext, repo runCallerStore, call ToolCall, unattended bool, plan func(*rctx.ToolContext) (workflowChange, bool)) (ActivationPreview, bool, error) {
	caller, failure := resolveRunCaller(ctx, repo)
	if failure != nil {
		return ActivationPreview{}, false, RefuseActivation("the calling chat could not be resolved", fmt.Errorf("%s", failure.Content))
	}
	// The preview runs outside the tool call, so it reads the drafts as the
	// chat's user, whom the execution acts as, under the call's id.
	tc := *ctx
	if _, ok := auth.GetUserIDFromContext(ctx); !ok {
		tc.Context = auth.WithUser(ctx.Context, caller.userID, "", "")
	}
	tc.Context = context.WithValue(tc.Context, ctxkeys.ToolCallContextKey, &ctxkeys.ToolCallContext{CurrentToolCallID: call.ID})
	change, ok := plan(&tc)
	if !ok || !change.holdsSecrets() {
		return ActivationPreview{}, false, nil
	}
	if unattended {
		return ActivationPreview{}, false, RefuseActivation(workflowSecretsUnattended, errors.New("unattended"))
	}
	return ActivationPreview{Title: change.card(), Hash: change.hash()}, true, nil
}

// decodeWorkflowCall reads a call's input as the tool's execution will,
// bindings applied. decoded is false for input that does not decode strictly.
func decodeWorkflowCall[P any](t BindableTool, call ToolCall) (p P, decoded bool, err error) {
	input := normalizeModelInput(call.Input, t.ParamSchema())
	if bindings := t.Bindings(); len(bindings) > 0 {
		if input, err = ApplyBindings(t.Name(), input, bindings); err != nil {
			return p, false, RefuseActivation("tool bindings could not be applied", err)
		}
	}
	decoder := json.NewDecoder(strings.NewReader(input))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&p) != nil {
		return p, false, nil
	}
	return p, true, nil
}

// declaredWorkflowSecrets is the secret names a definition declares. It
// reads the definition both as the workflow parser does and as plain YAML
// (so a block the parser rejects still counts), and a definition that is not
// YAML at all counts when it mentions secrets: unknown is treated as yes.
func declaredWorkflowSecrets(def string) []string {
	if strings.TrimSpace(def) == "" {
		return nil
	}
	set := map[string]bool{}
	if wf, err := wfyaml.ParseDraftWorkflow([]byte(def)); err == nil {
		for name := range wf.GetSecrets() {
			set[name] = true
		}
	}
	var top map[string]any
	if err := yaml.Unmarshal([]byte(def), &top); err != nil {
		if strings.Contains(def, "secrets") {
			set["(unreadable definition that mentions secrets)"] = true
		}
	} else if block, ok := top["secrets"]; ok && block != nil {
		names, isMap := block.(map[string]any)
		if !isMap {
			set["(secrets block)"] = true
		}
		for name := range names {
			set[name] = true
		}
	}
	out := make([]string, 0, len(set))
	for name := range set {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

// workflowURLLine matches a definition line that carries a URL or a host:
// anything with "://", and any key ending in url, uri, endpoint, host,
// hostname or domain (url:, base_url:, endpoint:, host:, …).
var workflowURLLine = regexp.MustCompile(`(?i)(://|[a-z0-9_-]*(url|uri|endpoint|host|hostname|domain)["']?\s*:)`)

// workflowHost matches the host of a literal URL.
var workflowHost = regexp.MustCompile(`(?i)[a-z][a-z0-9+.-]*://([^/\s"'?#{}]+)`)

const (
	// workflowCardURLLines bounds the URL and host lines the card lists
	// above its details.
	workflowCardURLLines = 30
	// workflowCardDiffLines bounds the diff under the card's details.
	workflowCardDiffLines = 300
	// workflowCardLineRunes bounds each line the card shows.
	workflowCardLineRunes = 300
)

// card is the approval card: a lead, labelled rows, the changed URL and host
// lines, then the whole diff as technical lines (the layout
// frontends/web/src/lib/approvalCard.ts reads). Rows and notes are one line
// each, so a definition cannot forge a row or the details heading.
func (c workflowChange) card() string {
	name := oneLine(c.NewName, 120)
	var lead string
	switch {
	case c.DraftID == "":
		lead = fmt.Sprintf("Allow the agent to create workflow “%s”? It declares secrets; check where its requests send them.", name)
	case c.Tool == WriteWorkflowToolName:
		lead = fmt.Sprintf("Allow the agent to replace workflow “%s”? It declares secrets; check where its requests send them.", name)
	default:
		lead = fmt.Sprintf("Allow the agent to edit workflow “%s”? It declares secrets; check where its requests send them.", name)
	}
	lines := []string{lead}

	before, after := c.secretsBefore(), c.secretsAfter()
	if c.DraftID != "" && strings.Join(before, ",") != strings.Join(after, ",") {
		lines = append(lines, "Secrets before: "+secretList(before), "Secrets after: "+secretList(after))
	} else {
		lines = append(lines, "Secrets: "+secretList(after))
	}
	if c.DraftID != "" && c.OldName != c.NewName {
		lines = append(lines, "Renamed: "+oneLine(c.OldName, 120)+" → "+name)
	}
	lines = append(lines, "Hosts after: "+hostList(c.NewDef))

	diff := workflowDiffLines(c.OldDef, c.NewDef)
	var urlLines []string
	for _, line := range diff {
		if (strings.HasPrefix(line, "+") || strings.HasPrefix(line, "-")) && workflowURLLine.MatchString(line[1:]) {
			urlLines = append(urlLines, line[:1]+" "+oneLine(line[1:], workflowCardLineRunes))
		}
	}
	if len(urlLines) == 0 {
		lines = append(lines, "URL and host lines changed: none")
	} else {
		lines = append(lines, fmt.Sprintf("URL and host lines changed: %d", len(urlLines)))
		shown := urlLines
		if len(shown) > workflowCardURLLines {
			shown = shown[:workflowCardURLLines]
		}
		lines = append(lines, shown...)
		if more := len(urlLines) - len(shown); more > 0 {
			lines = append(lines, fmt.Sprintf("… and %d more URL or host lines in the diff below.", more))
		}
	}
	lines = append(lines, "Status: "+c.Status)

	lines = append(lines, "", cardDetailsHeading, "Operation: "+c.Tool)
	if c.DraftID != "" {
		lines = append(lines, "Workflow ID: "+c.DraftID, fmt.Sprintf("Version: %d", c.Version))
	}
	lines = append(lines, "Diff:")
	shown := diff
	if len(shown) > workflowCardDiffLines {
		shown = shown[:workflowCardDiffLines]
	}
	lines = append(lines, shown...)
	if more := len(diff) - len(shown); more > 0 {
		lines = append(lines, fmt.Sprintf("… %d more diff lines; the URL and host lines above cover all of them.", more))
	}
	return strings.Join(lines, "\n")
}

// workflowDiffLines is the unified diff of a definition change, without its
// file header, each line bounded. A blank line keeps its marker.
func workflowDiffLines(before, after string) []string {
	if before != "" && !strings.HasSuffix(before, "\n") {
		before += "\n"
	}
	if after != "" && !strings.HasSuffix(after, "\n") {
		after += "\n"
	}
	var out []string
	for _, line := range strings.Split(udiff.Unified("before", "after", before, after), "\n") {
		if line == "" || strings.HasPrefix(line, "--- ") || strings.HasPrefix(line, "+++ ") || strings.HasPrefix(line, `\ No newline`) {
			continue
		}
		line = strings.TrimRight(strings.ReplaceAll(line, "\t", "    "), " \r")
		if utf8.RuneCountInString(line) > workflowCardLineRunes {
			line = string([]rune(line)[:workflowCardLineRunes]) + "…"
		}
		if strings.TrimSpace(line) == "" {
			line = "·"
		}
		out = append(out, line)
	}
	return out
}

func secretList(names []string) string {
	if len(names) == 0 {
		return "none"
	}
	return oneLine(strings.Join(names, ", "), 240)
}

// hostList names every literal host the definition's URLs point to. A URL
// built from an expression has no literal host; the diff shows it.
func hostList(def string) string {
	seen := map[string]bool{}
	var hosts []string
	for _, m := range workflowHost.FindAllStringSubmatch(def, -1) {
		host := strings.ToLower(m[1])
		if !seen[host] {
			seen[host] = true
			hosts = append(hosts, host)
		}
	}
	if len(hosts) == 0 {
		return "none written literally (see the URL lines)"
	}
	sort.Strings(hosts)
	return oneLine(strings.Join(hosts, ", "), 240)
}

// workflowStatusOf is a status as the card and the hash spell it.
func workflowStatusOf(status db.WorkflowDraftStatus) string {
	if status == db.WorkflowDraftStatusComplete {
		return "complete (runnable)"
	}
	return "draft"
}
