// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// A CRM connector of kind INTEGRATION on the http integration
// (server_or_integration "http") maps each verb to a request to the CRM's
// REST API instead of an MCP tool call: a method, a path RELATIVE to the
// API's origin, a JSON body template and where the response holds the
// record's id. GTM never holds the origin or the key: the CRM sync
// workflow (gtm-crm-sync) prefixes every rendered path with the origin
// written in its own definition and sends the key from a workflow secret,
// so a path GTM renders, or a value inside it, can never choose the host.
//
// A path template is checked when the mapping is saved: it starts with
// "/", has no "//", "..", "\", "#", whitespace or scheme, and its query
// string (after "?") is literal, and it holds no escaped slash or
// backslash (%2F, %5C). Every placeholder value is path-escaped ("?", "#",
// "%" and the rest are encoded), may not be "." or "..", and may hold no
// "/" or "" at all; the rendered path is checked again, so a contact's
// name, an email's subject or a CRM id can add neither a segment nor a
// host.

// crmConnectorHTTP is the server_or_integration of a connector whose verbs
// are HTTP requests (with kind INTEGRATION): the http integration's id,
// whose http/request@1 action the sync workflow runs.
const crmConnectorHTTP = "http"

// CRMHTTPMapping is one request to the CRM's API.
type CRMHTTPMapping struct {
	// Method is POST, PUT or PATCH (a sync verb writes, with a body), or
	// GET for a setup read.
	Method string `json:"method"`
	// Path is relative to the API's origin, e.g.
	// "/objects/people/records?matching_attribute=email_addresses".
	Path string `json:"path"`
	// Body is the JSON body's template (as args are).
	Body json.RawMessage `json:"body,omitempty"`
	// IDPath is where the response holds the record's id, as a dot path
	// ("data.id.record_id"; a number indexes a list). The acknowledgement
	// reads crm_ref there.
	IDPath string `json:"id_path,omitempty"`
}

// CRMDealHTTP is the deal stage verb over HTTP: read the person's deals
// (Read), then GTM decides (ResolveCrmStage): their open deal is updated
// (Update) when its stage is the one GTM set last, left alone when a
// person set it, and a deal is created (Create) when they have no open
// deal. A deal is open unless its stage is one of ClosedStages.
type CRMDealHTTP struct {
	Read   *CRMHTTPMapping `json:"read"`
	Update *CRMHTTPMapping `json:"update"`
	Create *CRMHTTPMapping `json:"create"`
	// ListPath is where Read's response holds the deals (a list); IDPath
	// and StagePath where a deal holds its id and its stage's title.
	ListPath  string `json:"list_path"`
	IDPath    string `json:"id_path"`
	StagePath string `json:"stage_path"`
	// ClosedStages are the stage titles of a won or lost deal (compared
	// case-insensitively). WonStages are the won ones: a person whose newest
	// deal is won gets no new deal.
	ClosedStages []string `json:"closed_stages,omitempty"`
	WonStages    []string `json:"won_stages,omitempty"`
}

// CRMSetup is an HTTP connector's setup (mapping.setup), run by the CRM
// sync workflow before it syncs: the deal pipeline's stages (every
// stage_map value, created where the CRM lacks it) and the deals' owner (a
// workspace member found by the workflow's owner_email input).
type CRMSetup struct {
	// Statuses reads the pipeline's stages (GET), archived ones included.
	Statuses *CRMSetupList `json:"statuses"`
	// CreateStatus adds a stage: its body template names {{stage.title}}.
	CreateStatus *CRMHTTPMapping `json:"create_status"`
	// Members reads the workspace's members (GET).
	Members *CRMSetupList `json:"members"`
}

// CRMSetupList is a setup read: a GET of Path whose response holds a list
// at ListPath, each item's id at IDPath and its name at NamePath (a stage's
// title, a member's email). ArchivedPath is where a stage says it is
// archived (true), InactivePath where a member's access level is, which
// makes them no owner when it is one of InactiveValues.
type CRMSetupList struct {
	Path           string   `json:"path"`
	ListPath       string   `json:"list_path"`
	IDPath         string   `json:"id_path"`
	NamePath       string   `json:"name_path"`
	ArchivedPath   string   `json:"archived_path,omitempty"`
	InactivePath   string   `json:"inactive_path,omitempty"`
	InactiveValues []string `json:"inactive_values,omitempty"`
}

const (
	maxCRMPathLen     = 1000
	maxCRMJSONPathLen = 200
	maxCRMClosed      = 20
)

var (
	reCRMJSONPath = regexp.MustCompile(`^[A-Za-z0-9_]+(\.[A-Za-z0-9_]+)*$`)
	// reCRMPathChars are a path template's characters outside placeholders:
	// unreserved, sub-delims, ":", "@", "/" and "%" (a literal escape), and
	// "?" "=" "&" for the literal query.
	reCRMPathChars = regexp.MustCompile(`^[A-Za-z0-9\-._~!$&'()*+,;=:@/%?]*$`)
)

// checkCRMHTTP checks one request mapping. writes: the method writes (a
// sync verb); a setup read is a GET.
func checkCRMHTTP(name string, h CRMHTTPMapping, writes bool) error {
	field := func(reason string) error { return invalid("mapping_json", name+".http: "+reason) }
	switch {
	case writes && h.Method != "POST" && h.Method != "PUT" && h.Method != "PATCH":
		return field("method is POST, PUT or PATCH")
	case !writes && h.Method != "GET":
		return field("method is GET")
	case writes && len(h.Body) == 0:
		return field("a body template is required")
	case h.IDPath != "" && !checkCRMJSONPath(h.IDPath):
		return field("id_path is a dot path into the response, like data.id.record_id")
	}
	if err := checkCRMPathTemplate(h.Path); err != nil {
		return field(err.Error())
	}
	if len(h.Body) > 0 {
		if err := checkCRMTemplate(name+".http.body", h.Body); err != nil {
			return err
		}
	}
	return nil
}

func checkCRMJSONPath(p string) bool {
	return len(p) <= maxCRMJSONPathLen && reCRMJSONPath.MatchString(p)
}

// checkCRMPathTemplate checks a path template's literal text: placeholders
// may name known values and stand only before the query string.
func checkCRMPathTemplate(p string) error {
	if len(p) > maxCRMPathLen {
		return fmt.Errorf("path is at most %d characters", maxCRMPathLen)
	}
	// An escaped slash or backslash reads as a separator to some servers
	// and proxies: never in a template.
	if lower := strings.ToLower(p); strings.Contains(lower, "%2f") || strings.Contains(lower, "%5c") {
		return fmt.Errorf("path has no escaped / or \\ (%%2F, %%5C)")
	}
	path, query, _ := strings.Cut(p, "?")
	if reCRMPlaceholder.MatchString(query) {
		return fmt.Errorf("path: the query string is literal (no {{...}})")
	}
	for _, m := range reCRMPlaceholder.FindAllStringSubmatch(path, -1) {
		if !crmPaths[m[1]] {
			return fmt.Errorf("path: unknown value {{%s}}", m[1])
		}
		if m[2] == "?" {
			return fmt.Errorf("path: a value in a path is required ({{%s}}, not {{%s?}})", m[1], m[1])
		}
	}
	// Each placeholder stands for one escaped segment's worth of text.
	literal := reCRMPlaceholder.ReplaceAllString(path, "x")
	if err := checkCRMRelativePath(literal); err != nil {
		return err
	}
	if !reCRMPathChars.MatchString(query) || strings.Contains(query, "#") {
		return fmt.Errorf("path: the query string has characters a URL would read otherwise")
	}
	return nil
}

// checkCRMRelativePath is the rule for a path before its query string:
// relative to the origin, one slash between segments, no dot segments.
func checkCRMRelativePath(p string) error {
	switch {
	case !strings.HasPrefix(p, "/"):
		return fmt.Errorf("path starts with / (it is relative to the CRM's API origin)")
	case strings.Contains(p, "//"):
		return fmt.Errorf("path has no // (no host, no empty segment)")
	case !reCRMPathChars.MatchString(p) || strings.ContainsAny(p, "?#"):
		return fmt.Errorf("path has only URL path characters (no space, \\, # or scheme)")
	}
	for _, seg := range strings.Split(p[1:], "/") {
		if seg == "." || seg == ".." || strings.EqualFold(seg, "%2e") || strings.EqualFold(seg, "%2e%2e") ||
			strings.EqualFold(seg, ".%2e") || strings.EqualFold(seg, "%2e.") {
			return fmt.Errorf("path has no . or .. segment")
		}
	}
	return nil
}

// renderCRMPath renders a path template: each placeholder's value is
// path-escaped (a list's, or an empty one's, is an error), and the result
// is checked as the template was.
func renderCRMPath(tmpl string, vars crmVars) (string, error) {
	path, query, hasQuery := strings.Cut(tmpl, "?")
	var err error
	out := reCRMPlaceholder.ReplaceAllStringFunc(path, func(ph string) string {
		if err != nil {
			return ""
		}
		m := reCRMPlaceholder.FindStringSubmatch(ph)
		var v any
		if v, err = crmLookup(vars, m[1], false); err != nil {
			return ""
		}
		s, ok := v.(string)
		if !ok {
			err = fmt.Errorf("%s is a list, not a path segment", m[1])
			return ""
		}
		// A CRM id or an address never holds a slash or a backslash, and a
		// value that does is refused rather than escaped: some servers read
		// an escaped one as a separator.
		if s == "." || s == ".." || strings.ContainsAny(s, "/\\") {
			err = fmt.Errorf("%s is not a path segment", m[1])
			return ""
		}
		return url.PathEscape(s)
	})
	if err != nil {
		return "", err
	}
	if err := checkCRMRelativePath(out); err != nil {
		return "", err
	}
	if hasQuery {
		out += "?" + query
	}
	// The origin the workflow prefixes stays the origin.
	const probe = "https://crm.invalid/v2"
	u, perr := url.Parse(probe + out)
	if perr != nil || u.Host != "crm.invalid" || u.User != nil || !strings.HasPrefix(u.EscapedPath(), "/v2/") {
		return "", fmt.Errorf("the rendered path leaves the CRM's API")
	}
	if len(out) > maxCRMPathLen*2 {
		return "", fmt.Errorf("the rendered path is too long")
	}
	return out, nil
}

// renderCRMHTTP renders a request mapping to a call.
func renderCRMHTTP(h CRMHTTPMapping, vars crmVars) (*CRMCall, error) {
	path, err := renderCRMPath(h.Path, vars)
	if err != nil {
		return nil, err
	}
	call := &CRMCall{Method: h.Method, Path: path, IDPath: h.IDPath}
	if len(h.Body) > 0 {
		if call.Body, err = renderCRMArgs(h.Body, vars); err != nil {
			return nil, err
		}
	}
	return call, nil
}

// checkCRMDealHTTP checks the deal stage verb over HTTP.
func checkCRMDealHTTP(d CRMDealHTTP) error {
	field := func(reason string) error { return invalid("mapping_json", "deal_stage.http: "+reason) }
	if d.Read == nil || d.Update == nil || d.Create == nil {
		return field("read, update and create are required")
	}
	for _, c := range []struct {
		name string
		h    *CRMHTTPMapping
	}{{"deal_stage.http.read", d.Read}, {"deal_stage.http.update", d.Update}, {"deal_stage.http.create", d.Create}} {
		if err := checkCRMHTTP(c.name, *c.h, true); err != nil {
			return err
		}
	}
	switch {
	case !checkCRMJSONPath(d.ListPath) || !checkCRMJSONPath(d.IDPath) || !checkCRMJSONPath(d.StagePath):
		return field("list_path, id_path and stage_path are dot paths into the read's response")
	case len(d.ClosedStages) > maxCRMClosed || len(d.WonStages) > maxCRMClosed:
		return field(fmt.Sprintf("at most %d closed_stages and won_stages", maxCRMClosed))
	}
	for _, s := range append(slices.Clone(d.ClosedStages), d.WonStages...) {
		if strings.TrimSpace(s) == "" || len(s) > maxCRMStageLen {
			return field("a closed stage is a stage's title")
		}
	}
	return nil
}

// checkCRMSetupBlock checks a setup block: every request, every path.
func checkCRMSetupBlock(c CRMSetup) error {
	field := func(reason string) error { return invalid("mapping_json", "setup: "+reason) }
	if c.Statuses == nil || c.CreateStatus == nil || c.Members == nil {
		return field("statuses, create_status and members are required")
	}
	for _, l := range []struct {
		name string
		l    *CRMSetupList
	}{{"statuses", c.Statuses}, {"members", c.Members}} {
		if err := checkCRMHTTP("setup."+l.name, CRMHTTPMapping{Method: "GET", Path: l.l.Path}, false); err != nil {
			return err
		}
		if reCRMPlaceholder.MatchString(l.l.Path) {
			return field(l.name + ".path is literal")
		}
		for _, p := range []string{l.l.ListPath, l.l.IDPath, l.l.NamePath} {
			if !checkCRMJSONPath(p) {
				return field(l.name + ": list_path, id_path and name_path are dot paths into the response")
			}
		}
		for _, p := range []string{l.l.ArchivedPath, l.l.InactivePath} {
			if p != "" && !checkCRMJSONPath(p) {
				return field(l.name + ": archived_path and inactive_path are dot paths")
			}
		}
	}
	if err := checkCRMHTTP("setup.create_status", *c.CreateStatus, true); err != nil {
		return err
	}
	return nil
}

// crmJSONAt is v at a dot path (a number indexes a list); ok false when
// the path leads nowhere.
func crmJSONAt(v any, path string) (any, bool) {
	if path == "" {
		return v, true
	}
	for _, seg := range strings.Split(path, ".") {
		switch x := v.(type) {
		case map[string]any:
			next, ok := x[seg]
			if !ok {
				return nil, false
			}
			v = next
		case []any:
			i, err := strconv.Atoi(seg)
			if err != nil || i < 0 || i >= len(x) {
				return nil, false
			}
			v = x[i]
		default:
			return nil, false
		}
	}
	return v, true
}

// crmJSONString is the string at path, or "".
func crmJSONString(v any, path string) string {
	s, _ := func() (string, bool) {
		at, ok := crmJSONAt(v, path)
		if !ok {
			return "", false
		}
		s, ok := at.(string)
		return s, ok
	}()
	return s
}

// crmJSONList is the list at path, or nil.
func crmJSONList(v any, path string) []any {
	at, ok := crmJSONAt(v, path)
	if !ok {
		return nil
	}
	l, _ := at.([]any)
	return l
}

// decodeCRMResponse decodes a CRM response the sync workflow handed over.
func decodeCRMResponse(raw json.RawMessage) (any, error) {
	if len(raw) == 0 {
		return nil, invalid("response", "the CRM's response is required")
	}
	if len(raw) > maxCRMResponseBytes {
		return nil, invalid("response", fmt.Sprintf("at most %d bytes", maxCRMResponseBytes))
	}
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		return nil, invalid("response", "the CRM's JSON response")
	}
	return v, nil
}

// maxCRMResponseBytes bounds a response handed back (http/request@1's own
// cap is 1 MiB).
const maxCRMResponseBytes = 1 << 20
