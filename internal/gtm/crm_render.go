// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/reliant-labs/reliant/internal/llm/tools/names"
)

// A CRM connector's mapping (gtm_crm_connectors.mapping) and its render: a
// field template per verb over an outbox row, rendered to the tool call the
// sync makes. Nothing here knows any CRM: the tool names, objects and
// attributes are the connector's data.
//
// A template is any JSON value. In it a string that is exactly
// "{{path}}" is replaced by the row's value at path, typed (a list stays a
// list); "{{path}}" inside a longer string is replaced by the value's text;
// "{{path?}}" may be empty, where "{{path}}" may not: a whole "{{path?}}"
// that is empty is left out of its object or list (so an empty value never
// clears a field the CRM holds), and so is a list or object every member of
// which was left out (["{{account.domain?}}"] with no domain leaves out the
// attribute, never sends [], which would clear the CRM's company); inside
// text it is "". The render walks the
// template once: a value is inserted as data and never read as a template,
// and the result is encoded by encoding/json, so a value (a contact's name,
// an email's subject) can neither add a placeholder nor break out of its
// string. Object keys are never templated. Paths are a fixed vocabulary
// (crmPaths), checked when the mapping is saved.

// The verbs a mapping maps, and the outbox kinds they serve.
const (
	CRMVerbContactUpsert = "contact_upsert"
	CRMVerbAccountUpsert = "account_upsert"
	CRMVerbActivityLog   = "activity_log"
	CRMVerbDealStage     = "deal_stage"
)

// crmVerbOf is the verb an outbox kind is synced with.
func crmVerbOf(kind CRMOutboxKind) string {
	switch kind {
	case CRMContactUpsert:
		return CRMVerbContactUpsert
	case CRMAccountUpsert:
		return CRMVerbAccountUpsert
	case CRMStageChange:
		return CRMVerbDealStage
	}
	return CRMVerbActivityLog
}

// CRMMapping is a connector's mapping: each verb is optional, and a verb it
// does not map falls back to the connector's instructions.
type CRMMapping struct {
	ContactUpsert *CRMVerbMapping `json:"contact_upsert,omitempty"`
	AccountUpsert *CRMVerbMapping `json:"account_upsert,omitempty"`
	ActivityLog   *CRMVerbMapping `json:"activity_log,omitempty"`
	DealStage     *CRMDealMapping `json:"deal_stage,omitempty"`
	// Setup is what the CRM sync workflow ensures in the CRM before it
	// syncs (an HTTP connector's; crm_http.go); nil: no setup.
	Setup *CRMSetup `json:"setup,omitempty"`
}

// CRMVerbMapping is one verb: the tool to call and its argument template
// (an MCP connector's), or the request to make (HTTP, an HTTP connector's;
// crm_http.go).
type CRMVerbMapping struct {
	Tool string          `json:"tool,omitempty"`
	Args json.RawMessage `json:"args,omitempty"`
	HTTP *CRMHTTPMapping `json:"http,omitempty"`
}

// CRMDealMapping is the deal stage verb: a contact's campaign status
// (SENT, REPLIED, MEETING, NOT_A_FIT) to the CRM's stage (StageMap), set by
// Tool and Args (where "{{stage.crm}}" is the mapped stage and
// "{{stage.crm_from}}" the from-status's, the stage GTM set last), after
// Read reads the stage the CRM has now. Tool may be empty: the
// instructions then say how, with the stages resolved. An HTTP connector
// maps it as HTTP instead (CRMDealHTTP: read, decide, write).
type CRMDealMapping struct {
	CRMVerbMapping
	Read     *CRMVerbMapping   `json:"read,omitempty"`
	StageMap map[string]string `json:"stage_map,omitempty"`
	HTTP     *CRMDealHTTP      `json:"http,omitempty"`
}

// verb returns the mapping of verb, or nil.
func (m CRMMapping) verb(verb string) *CRMVerbMapping {
	switch verb {
	case CRMVerbContactUpsert:
		return m.ContactUpsert
	case CRMVerbAccountUpsert:
		return m.AccountUpsert
	case CRMVerbActivityLog:
		return m.ActivityLog
	case CRMVerbDealStage:
		if m.DealStage != nil {
			return &m.DealStage.CRMVerbMapping
		}
	}
	return nil
}

// The mapping's limits.
const (
	maxCRMToolLen   = 200
	maxCRMTemplate  = 32 << 10
	maxCRMDepth     = 16
	maxCRMStageLen  = 200
	maxCRMValueLen  = 2000
	maxCRMBodyLen   = 8000
	crmRefPrefix    = "gtm-outbox:"
	crmStageUnset   = "<"
	crmMappingLimit = 64 << 10
	minCRMEmailLen  = 3
	maxCRMEmailLen  = 320
)

// crmStageKeys are a stage map's keys: the statuses a stage change is for.
// WON is not one: GTM has no such status, and a deal is won only by a
// person, in the CRM.
var crmStageKeys = []string{"SENT", "REPLIED", "MEETING", "NOT_A_FIT"}

var (
	reCRMTool        = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.:-]*$`)
	reCRMPlaceholder = regexp.MustCompile(`\{\{\s*([a-z_]+(?:\.[a-z_]+)*)(\?)?\s*\}\}`)
	reCRMWhole       = regexp.MustCompile(`^\{\{\s*([a-z_]+(?:\.[a-z_]+)*)(\?)?\s*\}\}$`)
)

// crmPaths are the values a template may name: the row's payload, the CRM
// record ids GTM holds for its contact and account as they are now, the
// text GTM composes for an activity, and what the connector's setup found
// (crm.owner_member_id).
var crmPaths = map[string]bool{
	"outbox.id": true, "outbox.ref": true, "outbox.kind": true, "outbox.at": true,
	"contact.id": true, "contact.name": true, "contact.first_name": true, "contact.last_name": true,
	"contact.name_last_first": true,
	"contact.email":           true, "contact.title": true, "contact.linkedin_url": true, "contact.segment": true,
	"contact.crm_id": true,
	"account.id":     true, "account.name": true, "account.domain": true, "account.website": true, "account.crm_id": true,
	"campaign.id": true, "campaign.name": true,
	"item.id": true, "item.subject": true, "item.to": true, "item.from": true, "item.at": true,
	"item.direction": true, "item.body": true,
	"activity.title": true, "activity.text": true,
	"stage.status": true, "stage.from": true, "stage.crm": true, "stage.crm_from": true,
	"crm.owner_member_id": true,
	// deal.id is the open deal ResolveCrmStage found (an HTTP update's
	// path), deal.name the name a new deal gets (the company's, or the
	// person's); stage.title a setup's stage to create.
	"deal.id": true, "deal.name": true, "stage.title": true,
}

// CRMPaths returns the paths a template may name, sorted.
func CRMPaths() []string {
	out := make([]string, 0, len(crmPaths))
	for p := range crmPaths {
		out = append(out, p)
	}
	sort.Strings(out)
	return out
}

// ParseCRMMapping parses and checks a mapping: known verbs and fields only,
// a tool name for every template, known paths, a stage map over
// crmStageKeys, a well-formed setup. "" is the empty mapping (every verb
// falls back).
func ParseCRMMapping(raw string) (CRMMapping, error) {
	var m CRMMapping
	if strings.TrimSpace(raw) == "" {
		return m, nil
	}
	if len(raw) > crmMappingLimit {
		return m, invalid("mapping_json", fmt.Sprintf("at most %d bytes", crmMappingLimit))
	}
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&m); err != nil {
		return m, invalid("mapping_json", "not a mapping: "+crmJSONError(err))
	}
	if dec.More() {
		return m, invalid("mapping_json", "one JSON object only")
	}
	for _, v := range []struct {
		name string
		m    *CRMVerbMapping
	}{{CRMVerbContactUpsert, m.ContactUpsert}, {CRMVerbAccountUpsert, m.AccountUpsert}, {CRMVerbActivityLog, m.ActivityLog}} {
		if v.m == nil {
			continue
		}
		if err := checkCRMVerb(v.name, *v.m, false); err != nil {
			return m, err
		}
	}
	if d := m.DealStage; d != nil {
		if err := checkCRMVerb(CRMVerbDealStage, d.CRMVerbMapping, true); err != nil {
			return m, err
		}
		if d.HTTP != nil {
			if d.Tool != "" || d.CRMVerbMapping.HTTP != nil || d.Read != nil {
				return m, invalid("mapping_json", "deal_stage: http (read, decide, write) or a tool, not both")
			}
			if err := checkCRMDealHTTP(*d.HTTP); err != nil {
				return m, err
			}
		}
		if d.Read != nil {
			if err := checkCRMVerb(CRMVerbDealStage+".read", *d.Read, false); err != nil {
				return m, err
			}
		}
		for k, v := range d.StageMap {
			if !slicesContains(crmStageKeys, k) {
				return m, invalid("mapping_json", "deal_stage.stage_map keys are "+strings.Join(crmStageKeys, ", ")+", not "+strconvQuote(k))
			}
			if len(v) > maxCRMStageLen {
				return m, invalid("mapping_json", "a deal_stage.stage_map value is at most 200 characters")
			}
		}
	}
	if m.Setup != nil {
		if err := checkCRMSetupBlock(*m.Setup); err != nil {
			return m, err
		}
	}
	return m, nil
}

// checkCRMTools holds a connector's calls to its CRM: an MCP connector's
// tools to its own server's (mcp__<server_or_integration>__<tool>) and no
// HTTP; an HTTP connector (INTEGRATION on http) to HTTP requests only; and
// no connector's to one of Reliant's own tools (a GTM tool, say), so a
// mapping can never make the sync call anything but the CRM.
func checkCRMTools(kind CRMConnectorKind, server string, m CRMMapping) error {
	verbs := []*CRMVerbMapping{m.ContactUpsert, m.AccountUpsert, m.ActivityLog}
	if d := m.DealStage; d != nil {
		verbs = append(verbs, &d.CRMVerbMapping, d.Read)
	}
	httpConnector := kind == CRMConnectorIntegration && server == crmConnectorHTTP
	prefix := "mcp__" + server + "__"
	for _, v := range verbs {
		if v == nil {
			continue
		}
		t := v.Tool
		switch {
		case httpConnector && t != "":
			return invalid("mapping_json", "an HTTP connector maps every verb as http, not a tool ("+strconvQuote(t)+")")
		case !httpConnector && v.HTTP != nil:
			return invalid("mapping_json", "only an HTTP connector (kind INTEGRATION, server_or_integration http) maps a verb as http")
		case t == "":
		case slicesContains(names.AllToolNames, t):
			return invalid("mapping_json", strconvQuote(t)+" is one of Reliant's own tools, not the CRM's")
		case kind == CRMConnectorMCP && (!strings.HasPrefix(t, prefix) || len(t) == len(prefix)):
			return invalid("mapping_json", "an MCP connector calls its own server's tools, "+prefix+"<tool>, not "+strconvQuote(t))
		}
	}
	if !httpConnector && ((m.DealStage != nil && m.DealStage.HTTP != nil) || m.Setup != nil) {
		return invalid("mapping_json", "deal_stage.http and setup are an HTTP connector's (kind INTEGRATION, server_or_integration http)")
	}
	return nil
}

// checkCRMVerb checks one verb's tool and template, or its request. A deal
// stage may name neither (the instructions say how, or deal_stage.http).
func checkCRMVerb(name string, v CRMVerbMapping, toolOptional bool) error {
	field := func(reason string) error { return invalid("mapping_json", name+": "+reason) }
	if v.HTTP != nil {
		if v.Tool != "" || len(v.Args) > 0 {
			return field("http or a tool and its args, not both")
		}
		return checkCRMHTTP(name, *v.HTTP, true)
	}
	switch {
	case v.Tool == "" && len(v.Args) > 0:
		return field("args need a tool")
	case v.Tool == "" && !toolOptional:
		return field("name the tool to call (or the request, http), or leave the verb out (the instructions are used)")
	case len(v.Tool) > maxCRMToolLen || (v.Tool != "" && !reCRMTool.MatchString(v.Tool)):
		return field("the tool is a tool name, like mcp__<server>__<tool>")
	}
	if len(v.Args) == 0 {
		return nil
	}
	return checkCRMTemplate(name+".args", v.Args)
}

// checkCRMTemplate checks a JSON template (a tool's args, a request's
// body): an object, at most maxCRMTemplate bytes, naming known values.
func checkCRMTemplate(name string, raw json.RawMessage) error {
	field := func(reason string) error { return invalid("mapping_json", name+": "+reason) }
	if len(raw) > maxCRMTemplate {
		return field(fmt.Sprintf("at most %d bytes", maxCRMTemplate))
	}
	var tmpl any
	if err := json.Unmarshal(raw, &tmpl); err != nil {
		return field("not JSON: " + crmJSONError(err))
	}
	if _, ok := tmpl.(map[string]any); !ok {
		return field("a JSON object")
	}
	var bad string
	if !walkCRMStrings(tmpl, 0, func(s string) bool {
		for _, m := range reCRMPlaceholder.FindAllStringSubmatch(s, -1) {
			if !crmPaths[m[1]] {
				bad = m[1]
				return false
			}
		}
		return true
	}) {
		if bad == "" {
			return field("nests too deep")
		}
		return field("unknown value {{" + bad + "}}; the values are " + strings.Join(CRMPaths(), ", "))
	}
	return nil
}

// walkCRMStrings calls f on every string of v (not object keys); false
// stops it. It is false when f stopped it or v nests too deep.
func walkCRMStrings(v any, depth int, f func(string) bool) bool {
	if depth > maxCRMDepth {
		return false
	}
	switch x := v.(type) {
	case string:
		return f(x)
	case []any:
		for _, e := range x {
			if !walkCRMStrings(e, depth+1, f) {
				return false
			}
		}
	case map[string]any:
		for _, e := range x {
			if !walkCRMStrings(e, depth+1, f) {
				return false
			}
		}
	}
	return true
}

// crmVars are a row's values by path: a string or a []string.
type crmVars map[string]any

// crmMissingError is a required value the row does not have.
type crmMissingError struct{ Path string }

func (e *crmMissingError) Error() string { return "the row has no " + e.Path }

// renderCRMArgs renders a template over vars, as a JSON object.
func renderCRMArgs(args json.RawMessage, vars crmVars) (json.RawMessage, error) {
	if len(args) == 0 {
		return json.RawMessage(`{}`), nil
	}
	dec := json.NewDecoder(bytes.NewReader(args))
	dec.UseNumber()
	var tmpl any
	if err := dec.Decode(&tmpl); err != nil {
		return nil, fmt.Errorf("crm args: %w", err)
	}
	out, err := renderCRMValue(tmpl, vars, 0)
	if err != nil {
		return nil, err
	}
	if out == crmOmit {
		out = map[string]any{}
	}
	b, err := json.Marshal(out)
	if err != nil {
		return nil, fmt.Errorf("crm args: %w", err)
	}
	return b, nil
}

func renderCRMValue(v any, vars crmVars, depth int) (any, error) {
	if depth > maxCRMDepth {
		return nil, errors.New("crm args nest too deep")
	}
	switch x := v.(type) {
	case string:
		return renderCRMString(x, vars)
	case []any:
		out := make([]any, 0, len(x))
		for _, e := range x {
			r, err := renderCRMValue(e, vars, depth+1)
			if err != nil {
				return nil, err
			}
			if r != crmOmit {
				out = append(out, r)
			}
		}
		if len(x) > 0 && len(out) == 0 {
			// Every member left out: leave the list out too, so an empty
			// optional value never sends [] (which clears the CRM's).
			return crmOmit, nil
		}
		return out, nil
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, e := range x {
			r, err := renderCRMValue(e, vars, depth+1)
			if err != nil {
				return nil, err
			}
			if r != crmOmit {
				out[k] = r
			}
		}
		if len(x) > 0 && len(out) == 0 {
			return crmOmit, nil
		}
		return out, nil
	}
	return v, nil
}

// crmOmitted marks an empty optional value, left out of its object or list.
type crmOmitted struct{}

var crmOmit any = crmOmitted{}

// renderCRMString renders one template string: a whole placeholder is its
// value, typed; placeholders inside text are their text. The template is
// scanned once, so an inserted value is never scanned.
func renderCRMString(s string, vars crmVars) (any, error) {
	if m := reCRMWhole.FindStringSubmatch(s); m != nil {
		v, err := crmLookup(vars, m[1], m[2] == "?")
		if err != nil {
			return nil, err
		}
		if m[2] == "?" && crmEmpty(v) {
			return crmOmit, nil
		}
		if list, ok := v.([]string); ok {
			out := make([]any, 0, len(list))
			for _, e := range list {
				out = append(out, e)
			}
			return out, nil
		}
		return v, nil
	}
	var err error
	out := reCRMPlaceholder.ReplaceAllStringFunc(s, func(ph string) string {
		if err != nil {
			return ""
		}
		m := reCRMPlaceholder.FindStringSubmatch(ph)
		var v any
		if v, err = crmLookup(vars, m[1], m[2] == "?"); err != nil {
			return ""
		}
		if list, ok := v.([]string); ok {
			return strings.Join(list, ", ")
		}
		return v.(string)
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func crmEmpty(v any) bool {
	switch x := v.(type) {
	case string:
		return x == ""
	case []string:
		return len(x) == 0
	}
	return v == nil
}

// crmLookup is vars[path]: "" or an empty list when optional, a
// *crmMissingError when not.
func crmLookup(vars crmVars, path string, optional bool) (any, error) {
	v, ok := vars[path]
	empty := !ok
	switch x := v.(type) {
	case string:
		empty = x == ""
	case []string:
		empty = len(x) == 0
	}
	if empty {
		if !optional {
			return nil, &crmMissingError{Path: path}
		}
		if _, isList := v.([]string); isList {
			return []string{}, nil
		}
		return "", nil
	}
	return v, nil
}

// crmStageUnsetValue reports whether a stage map value is a placeholder a
// person has not replaced: empty, or "<...>".
func crmStageUnsetValue(v string) bool {
	v = strings.TrimSpace(v)
	return v == "" || strings.HasPrefix(v, crmStageUnset)
}

// renderCRM is what the sync does with a row of kind under a connector's
// mapping and instructions: exactly one of a call, the instructions, a skip
// reason or a value to wait for.
func renderCRM(m CRMMapping, instructions string, kind CRMOutboxKind, vars crmVars) CRMRendered {
	verb := crmVerbOf(kind)
	out := CRMRendered{Verb: verb}
	if verb == CRMVerbDealStage {
		var ok bool
		vars, out.CRMStage, out.CRMStageFrom, ok = crmDealVars(m, vars)
		if !ok {
			status, _ := vars["stage.status"].(string)
			out.SkipReason = "the CRM connector maps no CRM stage for " + status +
				" (deal_stage.stage_map): a person sets it in GTM settings; until then a stage change is not synced"
			return out
		}
		out.CRMOwner, _ = vars["crm.owner_member_id"].(string)
		if d := m.DealStage.HTTP; d != nil {
			// Read the person's deals; ResolveCrmStage decides the write.
			if out.CRMOwner == "" {
				out.WaitingOn = "crm.owner_member_id"
				return out
			}
			read, err := renderCRMHTTP(*d.Read, vars)
			if err != nil {
				return crmRenderFailed(out, err)
			}
			out.ReadCall = read
			return out
		}
	}
	v := m.verb(verb)
	if v == nil || (v.Tool == "" && v.HTTP == nil) {
		if strings.TrimSpace(instructions) == "" {
			out.SkipReason = "the CRM connector maps no " + verb + " and has no instructions"
			return out
		}
		out.InstructionsMD = instructions
		return out
	}
	call, err := renderCRMCall(*v, vars)
	if err != nil {
		return crmRenderFailed(out, err)
	}
	out.Call = call
	if verb == CRMVerbDealStage && m.DealStage.Read != nil && m.DealStage.Read.Tool != "" {
		read, err := renderCRMCall(*m.DealStage.Read, vars)
		if err != nil {
			return crmRenderFailed(CRMRendered{Verb: verb, CRMStage: out.CRMStage, CRMStageFrom: out.CRMStageFrom, CRMOwner: out.CRMOwner}, err)
		}
		out.ReadCall = read
	}
	return out
}

// crmDealVars are a deal stage row's values with its stages resolved:
// stage.crm (the stage its status maps to) and stage.crm_from (the stage
// its from-status maps to: the stage GTM set last, when there is one).
// ok is false when the status maps to no stage.
func crmDealVars(m CRMMapping, vars crmVars) (out crmVars, stage, from string, ok bool) {
	status, _ := vars["stage.status"].(string)
	if m.DealStage != nil {
		stage = m.DealStage.StageMap[status]
	}
	if crmStageUnsetValue(stage) {
		return vars, "", "", false
	}
	out = cloneVars(vars)
	out["stage.crm"] = stage
	fromStatus, _ := vars["stage.from"].(string)
	if f := m.DealStage.StageMap[fromStatus]; fromStatus != "" && !crmStageUnsetValue(f) {
		from = f
		out["stage.crm_from"] = f
	}
	return out, stage, from, true
}

func renderCRMCall(v CRMVerbMapping, vars crmVars) (*CRMCall, error) {
	if v.HTTP != nil {
		return renderCRMHTTP(*v.HTTP, vars)
	}
	args, err := renderCRMArgs(v.Args, vars)
	if err != nil {
		return nil, err
	}
	return &CRMCall{Tool: v.Tool, Arguments: args}, nil
}

// crmRenderFailed is a render that needs a value: a CRM record id GTM does
// not hold yet is waited for (the record's own upsert sets it); any other
// is a skip.
func crmRenderFailed(out CRMRendered, err error) CRMRendered {
	var missing *crmMissingError
	if errors.As(err, &missing) {
		if strings.HasSuffix(missing.Path, ".crm_id") {
			out.WaitingOn = missing.Path
			return out
		}
		out.SkipReason = missing.Error()
		return out
	}
	out.SkipReason = "the mapping does not render: " + err.Error()
	return out
}

func cloneVars(v crmVars) crmVars {
	out := make(crmVars, len(v)+1)
	for k, e := range v {
		out[k] = e
	}
	return out
}

// crmClean is outside text as a CRM value: valid UTF-8, without control,
// format or private-use characters (newlines kept only when multiline),
// at most max runes.
func crmClean(s string, max int, multiline bool) string {
	s = strings.ToValidUTF8(s, "\uFFFD")
	var b strings.Builder
	n := 0
	for _, r := range s {
		if n >= max {
			break
		}
		switch {
		case r == '\n' && multiline:
		case r == '\t' || r == '\r' || r == '\n' || r == '\u2028' || r == '\u2029':
			r = ' '
		case unicode.IsControl(r), unicode.Is(unicode.Cf, r), unicode.Is(unicode.Co, r), unicode.Is(unicode.Cs, r):
			continue
		}
		b.WriteRune(r)
		n++
	}
	out := b.String()
	if !multiline {
		out = strings.Join(strings.Fields(out), " ")
	}
	return out
}

// crmJSONError is a decoding error's text without Go type names.
func crmJSONError(err error) string {
	msg := err.Error()
	msg = strings.TrimPrefix(msg, "json: ")
	if utf8.RuneCountInString(msg) > 200 {
		msg = string([]rune(msg)[:200])
	}
	return msg
}

func slicesContains(list []string, v string) bool {
	for _, e := range list {
		if e == v {
			return true
		}
	}
	return false
}

func strconvQuote(s string) string {
	b, _ := json.Marshal(crmClean(s, 64, false))
	return string(b)
}
