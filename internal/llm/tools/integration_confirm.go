// Copyright (c) 2025 Reliant Labs
package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf8"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/integrations/manifest"
	"github.com/reliant-labs/reliant/internal/toolinput"
)

// The Reliant confirmation policy (design §5.3): an action whose resolved
// ActionSpec.confirm is "always" asks the run's owner on the approval card
// before every call. It exists for vendors that do not confirm their own
// writes (Attio's); Google elicits itself, and its pause passes through from
// the executor instead (Result.InputRequired).
const (
	confirmAlways = "always"
	// confirmKey is the InputRequired key of a Reliant confirmation.
	confirmKey = "confirm"
	// confirmAllowOnce and confirmDenyOnce are the card's two options. There
	// is no Reliant "always allow" in release 1.
	confirmAllowOnce = "ALLOW_ONCE"
	confirmDenyOnce  = "DENY_ONCE"
	// confirmSummaryMaxBytes caps the JSON shown on the card.
	confirmSummaryMaxBytes = 2 << 10
	// confirmArgumentsMaxBytes caps the full arguments a card keeps when
	// its summary is cut (InputRequired.Arguments).
	confirmArgumentsMaxBytes = 64 << 10
)

// confirmsEveryCall reports whether a's calls wait for the owner's
// confirmation.
func confirmsEveryCall(a *reliantv1.ActionSpec) bool {
	return a.GetConfirm() == confirmAlways
}

// confirmGate applies the confirm policy to one call with its final params
// (bound and stamped: exactly what the vendor will receive). It returns either
// the ctx the call proceeds with, or the response that ends the call here: a
// pause carrying a Reliant InputRequired, or a tool error.
//
// A resume comes only from the workflow runtime (toolinput.WithResumes), never
// from the model's arguments:
// A dispatching MCP action (mcp.tools.<name>.dispatch_param) whose call
// names a snapshot tool its backend classifies as a read needs no card
// (manifest.McpCallReads); any other call of it is confirmed.
//
//   - none: the call pauses for the owner's confirmation;
//   - a Reliant resume whose hash does not match the arguments: refused;
//   - a Reliant resume that accepts ALLOW_ONCE: proceeds;
//   - any other Reliant resume: refused, "do not retry";
//   - a vendor resume: proceeds. The vendor can only have paused a call that
//     reached it, which for a confirming action means a previous round's
//     ALLOW_ONCE; this round replays the vendor's pause.
func (t *integrationTool) confirmGate(ctx context.Context, callID string, params map[string]any) (context.Context, *ToolResponse) {
	if !confirmsEveryCall(t.action) || manifest.McpCallReads(t.manifest, t.action, params) {
		return ctx, nil
	}
	hash := toolinput.ArgsHash(t.Name(), params)
	resume, ok := toolinput.ResumeFor(ctx, callID)
	if !ok {
		resp := t.confirmationPause(params, hash)
		return ctx, &resp
	}
	switch resume.Source {
	case toolinput.SourceVendor:
		return ctx, nil
	case toolinput.SourceReliant:
	default:
		resp := NewTextErrorResponse(fmt.Sprintf("%s was not called: its confirmation came from an unknown source.", t.Name()))
		return ctx, &resp
	}
	if resume.RequestState != hash {
		resp := NewTextErrorResponse(fmt.Sprintf("%s was not called: the confirmed arguments differ from this call's.", t.Name()))
		return ctx, &resp
	}
	d := resume.Decision
	if d.Action == toolinput.ActionAccept && d.Value == confirmAllowOnce {
		// The confirmation is spent here: the executor must not read a
		// Reliant resume as a vendor's answer.
		return toolinput.WithResumes(ctx, nil), nil
	}
	msg := "The user declined; do not retry."
	if d.Action == toolinput.ActionCancel {
		msg = "Nobody confirmed this call in time, so it was not made; do not retry unless asked."
	}
	resp := NewTextErrorResponse(msg)
	return ctx, &resp
}

// confirmationPause is the response of a call waiting for the owner: its
// metadata carries the card, and its content tells the model, should the
// pause reach it, that nothing was done.
func (t *integrationTool) confirmationPause(params map[string]any, hash string) ToolResponse {
	ir := &toolinput.InputRequired{
		Source:       toolinput.SourceReliant,
		Integration:  t.manifest.GetId(),
		Tool:         t.Name(),
		Key:          confirmKey,
		Title:        t.confirmTitle(params),
		BodyMarkdown: confirmBody(t.Name(), params),
		Arguments:    confirmArguments(params),
		Options: []toolinput.Option{
			{Value: confirmAllowOnce, Label: "Allow once"},
			{Value: confirmDenyOnce, Label: "Don't allow", Denies: true},
		},
		RequestState: hash,
	}
	resp := NewTextResponse(fmt.Sprintf("%s has not been called yet: it is waiting for the user to confirm it.", t.Name()))
	return WithResponseMetadata(resp, toolinput.Encode(ir))
}

// confirmTitle is "<integration display name>: <action display name>", with
// " (destructive)" when the action calls an MCP tool its vendor marks
// destructive. A dispatching MCP action adds the tool the call names and its
// class: " (write) → <tool>", " (read) → <tool>" or " (unknown tool) → <tool>".
func (t *integrationTool) confirmTitle(params map[string]any) string {
	integration := t.manifest.GetDisplayName()
	if integration == "" {
		integration = t.manifest.GetId()
	}
	action := t.action.GetDisplayName()
	if action == "" {
		action = t.action.GetId()
	}
	title := integration + ": " + action
	if manifest.McpDestructive(t.manifest, t.action) {
		title += " (destructive)"
	}
	if manifest.IsMcpDispatcher(t.manifest, t.action) {
		dp := t.manifest.GetMcp().GetTools()[t.action.GetMcpTool()].GetDispatchParam()
		name, _ := params[dp].(string)
		class := "unknown tool"
		if target, ok := manifest.McpDispatchTarget(t.manifest, t.action, params); ok {
			class = "write"
			if !manifest.McpToolMutates(t.manifest.GetMcp(), target) {
				class = "read"
			}
		}
		if name == "" {
			name = "(no tool named)"
		}
		title += fmt.Sprintf(" (%s) → %s", class, name)
	}
	return title
}

// confirmArguments is the call's arguments as indented JSON when the card's
// summary (confirmBody) cannot show them whole, so the card can show them in
// full when expanded; "" when the summary already does. Past
// confirmArgumentsMaxBytes they are cut, and say so: the approval binds the
// call by its hash (ArgsHash), not by what the card shows.
func confirmArguments(params map[string]any) string {
	if params == nil {
		params = map[string]any{}
	}
	raw, err := json.MarshalIndent(params, "", "  ")
	if err != nil || len(raw) <= confirmSummaryMaxBytes {
		return ""
	}
	if len(raw) <= confirmArgumentsMaxBytes {
		return string(raw)
	}
	cut := confirmArgumentsMaxBytes
	for cut > 0 && !utf8.RuneStart(raw[cut]) {
		cut--
	}
	return string(raw[:cut]) + fmt.Sprintf("\n… (truncated: %d of %d bytes shown)", cut, len(raw))
}

// confirmBody summarises the call for the card: its arguments as an indented,
// fenced JSON block of at most confirmSummaryMaxBytes.
func confirmBody(tool string, params map[string]any) string {
	if params == nil {
		params = map[string]any{}
	}
	raw, err := json.MarshalIndent(params, "", "  ")
	if err != nil {
		raw = []byte(fmt.Sprintf("%v", params))
	}
	summary := string(raw)
	if len(summary) > confirmSummaryMaxBytes {
		cut := confirmSummaryMaxBytes
		for cut > 0 && !utf8.RuneStart(summary[cut]) {
			cut--
		}
		summary = summary[:cut] + "\n… (truncated)"
	}
	fence := strings.Repeat("`", max(3, longestBacktickRun(summary)+1))
	return fmt.Sprintf("Reliant will call `%s` with:\n\n%sjson\n%s\n%s", tool, fence, summary, fence)
}

func longestBacktickRun(s string) int {
	longest, run := 0, 0
	for _, r := range s {
		if r == '`' {
			run++
			longest = max(longest, run)
			continue
		}
		run = 0
	}
	return longest
}

// RedactInputRequired returns tool response metadata (the JSON a ToolResponse
// carries) with any toolinput payload's request_state blanked. request_state
// is a vendor's opaque state, bound to the call's arguments, and belongs in
// workflow state only: whoever logs or persists tool response metadata after
// decoding the pause from it passes it through here first. Metadata with no
// payload, or that is not a JSON object, is returned unchanged.
func RedactInputRequired(metadata string) string {
	if !strings.Contains(metadata, toolinput.MetadataKey) {
		return metadata
	}
	var doc map[string]any
	if json.Unmarshal([]byte(metadata), &doc) != nil {
		return metadata
	}
	payload, ok := doc[toolinput.MetadataKey].(map[string]any)
	if !ok {
		return metadata
	}
	if _, has := payload["request_state"]; !has {
		return metadata
	}
	payload["request_state"] = "[redacted]"
	out, err := json.Marshal(doc)
	if err != nil {
		return ""
	}
	return string(out)
}
