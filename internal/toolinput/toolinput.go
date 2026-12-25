// Copyright (c) 2025 Reliant Labs
// Package toolinput is the contract for a tool call that pauses for a person's
// input and is replayed with their decision. Two sources produce it: a vendor's
// MCP elicitation (Google's input_required) and Reliant's own confirm policy.
//
// A paused call travels as follows: the tool layer returns Encode(ir) in its
// ToolResponse metadata; the workflow Decodes it, runs an approval card built
// from ApprovalMetadata, maps the outcome with DecisionFor, and re-executes the
// identical call with a Resume attached to the ctx by WithResumes; the tool or
// the executor reads it back with ResumeFor.
//
// RequestState is opaque vendor state (or Reliant's ArgsHash). It belongs in
// workflow state only and must never be logged.
//
//forge:exclude-contract: plain value types and context helpers, standard library only
package toolinput

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
)

// MetadataKey is the ToolResponse metadata key that carries an InputRequired.
const MetadataKey = "input_required"

// Source says who asked for the input.
type Source string

const (
	SourceVendor  Source = "vendor"
	SourceReliant Source = "reliant"
)

// Decision actions, matching MCP elicitation's result actions.
const (
	ActionAccept  = "accept"
	ActionDecline = "decline"
	ActionCancel  = "cancel"
)

// Option is one labelled choice on the approval card.
type Option struct {
	Value, Label, Description string
	// Denies marks a choice that refuses the call (rendered in the deny group).
	Denies bool
}

// InputRequired is one paused call: what to show and what to echo on replay.
type InputRequired struct {
	Source       Source
	Integration  string // manifest id
	Tool         string // agent tool name
	Key          string // vendor input key ("approval_choice"); "confirm" for Reliant
	Title        string
	BodyMarkdown string
	Options      []Option
	RequestState string // vendor's opaque state, or Reliant's ArgsHash
	// Arguments is the call's arguments as JSON, kept when BodyMarkdown
	// cannot show them whole so the card can show them in full; "" otherwise.
	Arguments string
}

// Decision is the person's answer, in MCP elicitation terms.
type Decision struct {
	Action string // accept | decline | cancel
	Value  string
}

// Resume is what a replayed call receives: the decision for the paused call.
type Resume struct {
	Source       Source
	RequestState string
	Key          string
	Decision     Decision
	Round        int
}

// Encoded payload field names. They are persisted in tool response metadata,
// so they never change within v1.
const (
	fieldSource       = "source"
	fieldIntegration  = "integration"
	fieldTool         = "tool"
	fieldKey          = "key"
	fieldTitle        = "title"
	fieldBodyMarkdown = "body_markdown"
	fieldOptions      = "options"
	fieldRequestState = "request_state"
	fieldArguments    = "arguments"

	fieldValue       = "value"
	fieldLabel       = "label"
	fieldDescription = "description"
	fieldDenies      = "denies"
)

// Encode returns tool response metadata carrying ir: a map with the single key
// MetadataKey, ready to merge into the response's metadata map. Every value is
// a JSON-native type, so the result survives a JSON round trip. A nil ir
// encodes as nil.
func Encode(ir *InputRequired) map[string]any {
	if ir == nil {
		return nil
	}
	payload := map[string]any{
		fieldSource:       string(ir.Source),
		fieldIntegration:  ir.Integration,
		fieldTool:         ir.Tool,
		fieldKey:          ir.Key,
		fieldTitle:        ir.Title,
		fieldBodyMarkdown: ir.BodyMarkdown,
		fieldOptions:      encodeOptions(ir.Options),
		fieldRequestState: ir.RequestState,
	}
	if ir.Arguments != "" {
		payload[fieldArguments] = ir.Arguments
	}
	return map[string]any{MetadataKey: payload}
}

// Decode reads an InputRequired from tool response metadata (the whole map, as
// Encode returns it or as it reads back from JSON). It reports false when the
// metadata carries none, or carries one with an unknown source or no key.
func Decode(metadata map[string]any) (*InputRequired, bool) {
	payload, ok := metadata[MetadataKey].(map[string]any)
	if !ok {
		return nil, false
	}
	ir := &InputRequired{
		Source:       Source(str(payload[fieldSource])),
		Integration:  str(payload[fieldIntegration]),
		Tool:         str(payload[fieldTool]),
		Key:          str(payload[fieldKey]),
		Title:        str(payload[fieldTitle]),
		BodyMarkdown: str(payload[fieldBodyMarkdown]),
		RequestState: str(payload[fieldRequestState]),
		Arguments:    str(payload[fieldArguments]),
	}
	if ir.Source != SourceVendor && ir.Source != SourceReliant {
		return nil, false
	}
	if ir.Key == "" {
		return nil, false
	}
	opts, ok := decodeOptions(payload[fieldOptions])
	if !ok {
		return nil, false
	}
	ir.Options = opts
	return ir, true
}

type resumesKey struct{}

// WithResumes attaches the resumes of a replay, keyed by tool call id. It is
// supplied by the workflow runtime, never by model parameters.
func WithResumes(ctx context.Context, byCallID map[string]*Resume) context.Context {
	return context.WithValue(ctx, resumesKey{}, byCallID)
}

// ResumeFor returns the resume for one tool call, if the ctx carries one.
func ResumeFor(ctx context.Context, toolCallID string) (*Resume, bool) {
	byCallID, _ := ctx.Value(resumesKey{}).(map[string]*Resume)
	r, ok := byCallID[toolCallID]
	if !ok || r == nil {
		return nil, false
	}
	return r, true
}

// ArgsHash is the hex sha256 of the canonical JSON of a tool call: its name and
// arguments, with map keys sorted at every level. Key order never changes it,
// and nil arguments hash like empty ones.
func ArgsHash(tool string, args map[string]any) string {
	if args == nil {
		args = map[string]any{}
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	// encoding/json writes map keys sorted, which makes this canonical.
	if err := enc.Encode([]any{tool, args}); err != nil {
		// Arguments come from JSON, so this is unreachable in practice. fmt
		// also prints map keys sorted, so the fallback stays deterministic.
		buf.Reset()
		fmt.Fprintf(&buf, "unencodable:%q:%#v", tool, args)
	}
	sum := sha256.Sum256(buf.Bytes())
	return hex.EncodeToString(sum[:])
}

// OptionsFromChoices builds options from an enum and its display names, in enum
// order. A missing or empty label falls back to the value. A value starting
// with "DENY" denies the call.
func OptionsFromChoices(values, labels []string) []Option {
	opts := make([]Option, 0, len(values))
	for i, v := range values {
		label := v
		if i < len(labels) && labels[i] != "" {
			label = labels[i]
		}
		opts = append(opts, Option{Value: v, Label: label, Denies: strings.HasPrefix(v, "DENY")})
	}
	return opts
}

// DecisionFor maps an approval outcome to a Decision (design §5.4):
//
//   - timeout: cancel;
//   - approve with an allow value: accept with that value;
//   - deny with a deny value: accept with that value (the vendor's DENY_ONCE);
//   - deny with no value: decline;
//   - approve with no value (an old client): accept with the first non-denying
//     option.
//
// The handlers refuse a value that is not an option or whose denies flag does
// not match the RPC; should one arrive anyway, an approval is treated as having
// no value and a denial declines, so a mismatch never grants more than the
// first allow option. With no options at all, an approval accepts actionTaken
// as given. An unattended run never reaches here: it gets no card and no replay.
func DecisionFor(opts []Option, approved bool, actionTaken string, timedOut bool) Decision {
	if timedOut {
		return Decision{Action: ActionCancel}
	}
	if len(opts) == 0 {
		if approved {
			return Decision{Action: ActionAccept, Value: actionTaken}
		}
		return Decision{Action: ActionDecline}
	}
	if actionTaken != "" {
		for _, o := range opts {
			if o.Value == actionTaken && o.Denies == !approved {
				return Decision{Action: ActionAccept, Value: o.Value}
			}
		}
	}
	if !approved {
		return Decision{Action: ActionDecline}
	}
	for _, o := range opts {
		if !o.Denies {
			return Decision{Action: ActionAccept, Value: o.Value}
		}
	}
	// Approved, but every option denies: nothing to accept.
	return Decision{Action: ActionDecline}
}

// ApprovalMetadata is the approval's JSON metadata for ir's card:
// {"options": [{value, label, description, denies}], "body_markdown": "...",
// "arguments": "..."}. options is always present, empty when there are none;
// arguments only when ir carries them.
func ApprovalMetadata(ir *InputRequired) map[string]any {
	if ir == nil {
		return map[string]any{fieldOptions: []any{}, fieldBodyMarkdown: ""}
	}
	out := map[string]any{
		fieldOptions:      encodeOptions(ir.Options),
		fieldBodyMarkdown: ir.BodyMarkdown,
	}
	if ir.Arguments != "" {
		out[fieldArguments] = ir.Arguments
	}
	return out
}

func encodeOptions(opts []Option) []any {
	out := make([]any, 0, len(opts))
	for _, o := range opts {
		out = append(out, map[string]any{
			fieldValue:       o.Value,
			fieldLabel:       o.Label,
			fieldDescription: o.Description,
			fieldDenies:      o.Denies,
		})
	}
	return out
}

func decodeOptions(v any) ([]Option, bool) {
	var raw []map[string]any
	switch t := v.(type) {
	case nil:
		return nil, true
	case []map[string]any:
		raw = t
	case []any:
		for _, e := range t {
			m, ok := e.(map[string]any)
			if !ok {
				return nil, false
			}
			raw = append(raw, m)
		}
	default:
		return nil, false
	}
	if len(raw) == 0 {
		return nil, true
	}
	opts := make([]Option, 0, len(raw))
	for _, m := range raw {
		denies, _ := m[fieldDenies].(bool)
		opts = append(opts, Option{
			Value:       str(m[fieldValue]),
			Label:       str(m[fieldLabel]),
			Description: str(m[fieldDescription]),
			Denies:      denies,
		})
	}
	return opts, true
}

func str(v any) string { s, _ := v.(string); return s }
