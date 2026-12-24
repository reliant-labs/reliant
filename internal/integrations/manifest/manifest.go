// Package manifest loads and validates integration manifests: YAML authored,
// proto typed (reliantv1.IntegrationManifest), decoded strictly so an unknown
// field is a load error.
package manifest

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"net/url"
	"path"
	"regexp"
	"slices"
	"sort"
	"strings"
	"unicode/utf8"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/integrations/tmpl"
	"google.golang.org/protobuf/encoding/protojson"
	"gopkg.in/yaml.v3"
)

// Trust says who authored a manifest. Only curated manifests (embedded in the
// binary) may claim server or any placement; see TOOL_PLACEMENT.md §2.3.
type Trust int

const (
	TrustUser Trust = iota
	TrustCurated
)

const (
	PlacementServer = "server"
	PlacementAny    = "any"
	PlacementDaemon = "daemon"

	ConnectionNone = "none"

	// Request body encodings (HttpRequestSpec.body_format).
	BodyFormatJSON = "json"
	BodyFormatForm = "form"
	BodyFormatText = "text"

	// How a response body is read (HttpRequestSpec.response_format).
	ResponseFormatAuto = "auto"
	ResponseFormatJSON = "json"
	ResponseFormatText = "text"

	// What a 3xx does (HttpRequestSpec.redirects).
	RedirectsFollow = "follow"
	RedirectsReturn = "return"
)

// FeatureGTM is the gated feature a manifest's feature field may name
// (featuregate.GTM, which this package cannot import).
const FeatureGTM = "gtm"

// Features are the values a manifest's feature field may take besides ""
// (no gate).
var Features = []string{FeatureGTM}

// validateFeature holds a manifest's feature to a known gated feature, on a
// curated manifest: hiding an integration is the catalog's decision.
func validateFeature(m *reliantv1.IntegrationManifest, trust Trust) error {
	f := m.GetFeature()
	if f == "" {
		return nil
	}
	if trust != TrustCurated {
		return fmt.Errorf("feature may only be declared by curated integrations")
	}
	if !slices.Contains(Features, f) {
		return fmt.Errorf("feature %q must be one of %s", f, strings.Join(Features, ", "))
	}
	return nil
}

// The values each templatable enum-like request field may take, the first
// being the default an empty value means.
var (
	BodyFormats     = []string{BodyFormatJSON, BodyFormatForm, BodyFormatText}
	ResponseFormats = []string{ResponseFormatAuto, ResponseFormatJSON, ResponseFormatText}
	RedirectModes   = []string{RedirectsFollow, RedirectsReturn}
)

// MaxTimeoutSeconds bounds request.timeout_seconds and request.timeout_expr.
const MaxTimeoutSeconds = 120

// MaxToolDeprecated bounds tool.deprecated, in characters: one line naming
// the replacement.
const MaxToolDeprecated = 200

var (
	IDPattern       = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)
	ActionIDPattern = regexp.MustCompile(`^[a-z][a-z0-9_]*(\.[a-z][a-z0-9_]*)*$`)
	ToolNamePattern = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,64}$`)
)

// HTTPMethods are the request methods an action may use.
var HTTPMethods = []string{"GET", "POST", "PUT", "PATCH", "DELETE"}

// PaginationStyles are the values of pagination.style.
var PaginationStyles = []string{"link_header", "cursor", "page", "next_url"}

// Placements are the values of an action's placement.
var Placements = []string{PlacementServer, PlacementAny, PlacementDaemon}

// MaxResponseBytesLimit bounds request.max_response_bytes; MaxPaginationPages
// bounds pagination.max_pages.
const (
	MaxResponseBytesLimit = 10 << 20
	MaxPaginationPages    = 100
)

// Parse decodes and validates one manifest document.
func Parse(data []byte, trust Trust) (*reliantv1.IntegrationManifest, error) {
	var root yaml.Node
	if err := yaml.Unmarshal(data, &root); err != nil {
		return nil, fmt.Errorf("manifest yaml: %w", err)
	}
	return parseNode(&root, trust)
}

// parseNode decodes and validates a manifest from its YAML tree, which
// LoadFS assembles from fragments before it gets here.
func parseNode(root *yaml.Node, trust Trust) (*reliantv1.IntegrationManifest, error) {
	var doc any
	if err := root.Decode(&doc); err != nil {
		return nil, fmt.Errorf("manifest yaml: %w", err)
	}
	asJSON, err := json.Marshal(normalize(doc))
	if err != nil {
		return nil, fmt.Errorf("manifest yaml: %w", err)
	}
	m := &reliantv1.IntegrationManifest{}
	if err := (protojson.UnmarshalOptions{DiscardUnknown: false}).Unmarshal(asJSON, m); err != nil {
		return nil, fmt.Errorf("manifest: %w", err)
	}
	if err := fillParamOrder(root, m); err != nil {
		return nil, fmt.Errorf("manifest %q: %w", m.GetId(), err)
	}
	// After fillParamOrder, which refuses an authored param_order: a derived
	// action's order comes from its snapshot schema.
	if err := expandMcp(root, m, trust); err != nil {
		return nil, fmt.Errorf("manifest %q: %w", m.GetId(), err)
	}
	if err := Validate(m, trust); err != nil {
		return nil, fmt.Errorf("manifest %q: %w", m.GetId(), err)
	}
	return m, nil
}

// fillParamOrder records each action's params.properties keys in the order the
// YAML declares them. Decoding into maps (and then a Struct) loses it, and the
// declared order is the one a form should list params in: an author puts
// Channel and Text before Blocks for a reason.
func fillParamOrder(root *yaml.Node, m *reliantv1.IntegrationManifest) error {
	actions := yamlChild(yamlDocument(root), "actions")
	for i, a := range m.GetActions() {
		if len(a.GetParamOrder()) > 0 {
			return fmt.Errorf("action %q: param_order is derived from the order of params.properties; do not set it", a.GetId())
		}
		if actions == nil || actions.Kind != yaml.SequenceNode || i >= len(actions.Content) {
			continue
		}
		props := yamlChild(yamlChild(resolveAlias(actions.Content[i]), "params"), "properties")
		if props == nil || props.Kind != yaml.MappingNode {
			continue
		}
		for j := 0; j+1 < len(props.Content); j += 2 {
			if key := props.Content[j].Value; key != "<<" {
				a.ParamOrder = append(a.ParamOrder, key)
			}
		}
	}
	return nil
}

func yamlDocument(n *yaml.Node) *yaml.Node {
	if n.Kind == yaml.DocumentNode && len(n.Content) > 0 {
		return resolveAlias(n.Content[0])
	}
	return resolveAlias(n)
}

// yamlChild is the value under key in a mapping node, or nil.
func yamlChild(n *yaml.Node, key string) *yaml.Node {
	n = resolveAlias(n)
	if n == nil || n.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(n.Content); i += 2 {
		if n.Content[i].Value == key {
			return resolveAlias(n.Content[i+1])
		}
	}
	return nil
}

func resolveAlias(n *yaml.Node) *yaml.Node {
	for n != nil && n.Kind == yaml.AliasNode {
		n = n.Alias
	}
	return n
}

// normalize turns yaml.v3's map[string]any / map[any]any into JSON-encodable maps.
func normalize(v any) any {
	switch t := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(t))
		for k, val := range t {
			out[k] = normalize(val)
		}
		return out
	case map[any]any:
		out := make(map[string]any, len(t))
		for k, val := range t {
			out[fmt.Sprint(k)] = normalize(val)
		}
		return out
	case []any:
		out := make([]any, len(t))
		for i, val := range t {
			out[i] = normalize(val)
		}
		return out
	default:
		return v
	}
}

// LoadFS loads every manifest under fsys: <dir>/manifest.yaml, plus the
// fragments beside it (see Assemble). Manifests are returned sorted by id then
// version, and an id@version pair may appear only once.
func LoadFS(fsys fs.FS, trust Trust) ([]*reliantv1.IntegrationManifest, error) {
	files, err := fs.Glob(fsys, "*/manifest*.yaml")
	if err != nil {
		return nil, err
	}
	seen := map[string]string{}
	var out []*reliantv1.IntegrationManifest
	for _, file := range files {
		root, err := assemble(fsys, file)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", file, err)
		}
		m, err := parseNode(root, trust)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", file, err)
		}
		if dir := path.Dir(file); dir != m.GetId() {
			return nil, fmt.Errorf("%s: directory %q must match manifest id %q", file, dir, m.GetId())
		}
		key := fmt.Sprintf("%s@%d", m.GetId(), m.GetVersion())
		if prev, dup := seen[key]; dup {
			return nil, fmt.Errorf("%s: %s is already defined by %s", file, key, prev)
		}
		seen[key] = file
		out = append(out, m)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].GetId() != out[j].GetId() {
			return out[i].GetId() < out[j].GetId()
		}
		return out[i].GetVersion() < out[j].GetVersion()
	})
	if err := CheckTypeRefs(out); err != nil {
		return nil, err
	}
	if err := CheckConnectionUses(out); err != nil {
		return nil, err
	}
	return out, nil
}

// CheckConnectionUses checks what connection.use links across manifests:
// each use names a loaded manifest that connects with oauth2, and each
// connection-only manifest (auth, no actions or triggers) is used by another.
func CheckConnectionUses(ms []*reliantv1.IntegrationManifest) error {
	byID := map[string][]*reliantv1.IntegrationManifest{}
	for _, m := range ms {
		byID[m.GetId()] = append(byID[m.GetId()], m)
	}
	used := map[string]bool{}
	for _, m := range ms {
		u := m.GetConnection().GetUse()
		if u == nil {
			continue
		}
		owners := byID[u.GetIntegration()]
		if len(owners) == 0 {
			return fmt.Errorf("manifest %q: connection.use.integration %q is not a loaded integration", m.GetId(), u.GetIntegration())
		}
		for _, o := range owners {
			if _, ok := Method(o.GetConnection(), AuthOAuth2); !ok {
				return fmt.Errorf("manifest %q: connection.use.integration %q must connect with oauth2", m.GetId(), u.GetIntegration())
			}
		}
		used[u.GetIntegration()] = true
	}
	for _, m := range ms {
		if connectionOnly(m) && !used[m.GetId()] {
			return fmt.Errorf("manifest %q: it has no actions or triggers, so another integration must connect through it with connection.use", m.GetId())
		}
	}
	return nil
}

// connectionOnly says m only holds a grant other manifests use.
func connectionOnly(m *reliantv1.IntegrationManifest) bool {
	return len(m.GetActions()) == 0 && len(m.GetTriggers()) == 0
}

// ToolName is the agent tool name for an action.
func ToolName(m *reliantv1.IntegrationManifest, a *reliantv1.ActionSpec) string {
	if n := a.GetTool().GetName(); n != "" {
		return n
	}
	return m.GetId() + "__" + strings.ReplaceAll(a.GetId(), ".", "_")
}

// Validate applies the load-time rules.
func Validate(m *reliantv1.IntegrationManifest, trust Trust) error {
	if !IDPattern.MatchString(m.GetId()) {
		return fmt.Errorf("id %q must match %s", m.GetId(), IDPattern)
	}
	if m.GetVersion() < 1 {
		return fmt.Errorf("version must be >= 1 (the manifest major version)")
	}
	if err := validateKeywords("", m.GetKeywords()); err != nil {
		return err
	}
	if err := validateFeature(m, trust); err != nil {
		return err
	}
	conn := m.GetConnection()
	allowed, _, err := validateConnection(conn, trust)
	if err != nil {
		return err
	}
	if connectionOnly(m) && len(conn.GetAuth()) == 0 {
		// A manifest that declares auth may hold only the grant (google, for
		// google_drive and google_docs); LoadFS checks that one uses it.
		return fmt.Errorf("at least one action or trigger is required")
	}
	if err := validateMcp(m, conn, allowed, trust); err != nil {
		return err
	}
	if err := validateMcpOAuth(m, trust); err != nil {
		return err
	}
	if err := validateReliantToken(conn, trust); err != nil {
		return err
	}
	if err := validateTriggers(m); err != nil {
		return err
	}
	if err := validateTypes(m); err != nil {
		return err
	}
	ids := map[string]bool{}
	tools := map[string]bool{}
	for _, a := range m.GetActions() {
		if ids[a.GetId()] {
			return fmt.Errorf("duplicate action id %q", a.GetId())
		}
		ids[a.GetId()] = true
		if err := validateAction(m, a, conn, allowed, trust); err != nil {
			return fmt.Errorf("action %q: %w", a.GetId(), err)
		}
		if a.GetTool().GetExpose() {
			name := ToolName(m, a)
			if tools[name] {
				return fmt.Errorf("action %q: duplicate tool name %q", a.GetId(), name)
			}
			tools[name] = true
		}
	}
	return nil
}

func parseHTTPS(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return nil, err
	}
	if u.Scheme != "https" {
		return nil, fmt.Errorf("%q must be an https URL", raw)
	}
	if u.Hostname() == "" || u.User != nil {
		return nil, fmt.Errorf("%q must have a host and no userinfo", raw)
	}
	return u, nil
}

// validateFileWriteParams holds tool.file_write_params to its rules: the
// tool is exposed (only an agent's call asks for approval), and each entry
// names a distinct top-level string param of the action.
func validateFileWriteParams(a *reliantv1.ActionSpec) error {
	names := a.GetTool().GetFileWriteParams()
	if len(names) == 0 {
		return nil
	}
	if !a.GetTool().GetExpose() {
		return fmt.Errorf("tool.file_write_params needs tool.expose: it asks an agent's call for approval")
	}
	props, _ := a.GetParams().AsMap()["properties"].(map[string]any)
	seen := map[string]bool{}
	for _, n := range names {
		prop, _ := props[n].(map[string]any)
		switch {
		case seen[n]:
			return fmt.Errorf("tool.file_write_params names %q twice", n)
		case prop == nil:
			return fmt.Errorf("tool.file_write_params: %q is not a top-level param", n)
		case prop["type"] != "string":
			return fmt.Errorf("tool.file_write_params: %q must be a string param (a path)", n)
		}
		seen[n] = true
	}
	return nil
}

func validateAction(m *reliantv1.IntegrationManifest, a *reliantv1.ActionSpec, conn *reliantv1.ConnectionSpec, allowed map[string]bool, trust Trust) error {
	if !ActionIDPattern.MatchString(a.GetId()) {
		return fmt.Errorf("id must match %s", ActionIDPattern)
	}
	switch a.GetKind() {
	case "", "call":
	default:
		return fmt.Errorf("kind %q is not supported (only call)", a.GetKind())
	}
	switch a.GetPlacement() {
	case PlacementServer, PlacementAny:
		if trust != TrustCurated {
			return fmt.Errorf("placement %q may only be claimed by curated integrations", a.GetPlacement())
		}
	case PlacementDaemon:
	case "":
		return fmt.Errorf("placement is required (server, any or daemon)")
	default:
		return fmt.Errorf("unknown placement %q", a.GetPlacement())
	}
	if a.GetTool().GetName() != "" && !ToolNamePattern.MatchString(a.GetTool().GetName()) {
		return fmt.Errorf("tool.name %q must match %s", a.GetTool().GetName(), ToolNamePattern)
	}
	if d := a.GetTool().GetDeprecated(); d != "" {
		switch {
		case !a.GetTool().GetExpose():
			return fmt.Errorf("tool.deprecated needs tool.expose: it retires an agent tool")
		case strings.TrimSpace(d) == "" || strings.ContainsAny(d, "\r\n"):
			return fmt.Errorf("tool.deprecated must be one non-empty line naming the replacement")
		case utf8.RuneCountInString(d) > MaxToolDeprecated:
			return fmt.Errorf("tool.deprecated must be at most %d characters", MaxToolDeprecated)
		}
	}
	if strings.ContainsAny(a.GetSummary(), "\r\n") || len(a.GetSummary()) > 200 {
		return fmt.Errorf("summary must be one line of at most 200 characters")
	}
	if err := validateKeywords("", a.GetKeywords()); err != nil {
		return err
	}
	if err := validateActionMcp(m, a); err != nil {
		return err
	}
	if err := validateFileWriteParams(a); err != nil {
		return err
	}
	if a.GetParams() != nil {
		if t, _ := a.GetParams().AsMap()["type"].(string); t != "object" {
			return fmt.Errorf("params must be a JSON Schema with type: object")
		}
		if err := validateSchema("params", a.GetParams().AsMap()); err != nil {
			return err
		}
	} else if a.GetTool().GetExpose() {
		return fmt.Errorf("params are required when tool.expose is set")
	}
	if s := a.GetOutput().GetSchema(); s != nil {
		if err := validateSchema("output.schema", s.AsMap()); err != nil {
			return err
		}
	}
	if err := validateAccessScopes("required_scopes", a.GetRequiredScopes()); err != nil {
		return err
	}
	if a.GetExecutor() != "" {
		if _, ok := ExecutorName(a); !ok {
			return fmt.Errorf("executor %q must be go:<name> (%s)", a.GetExecutor(), ExecutorPattern)
		}
		if a.GetRequest() != nil {
			return fmt.Errorf("executor and request are mutually exclusive")
		}
		if a.GetParams() == nil {
			return fmt.Errorf("params are required with an executor: the schema is the executor's contract")
		}
		if a.GetPlacement() == PlacementDaemon {
			return fmt.Errorf("an executor runs on the server; placement must be server or any")
		}
		if sel := a.GetOutput().GetSelect(); sel != "" {
			return fmt.Errorf("output.select applies to an HTTP response; an executor returns its data directly")
		}
		return nil
	}
	req := a.GetRequest()
	if req == nil {
		return fmt.Errorf("request is required (or an executor)")
	}
	if err := validateRequest(req); err != nil {
		return err
	}
	if a.GetPlacement() != PlacementDaemon {
		if err := checkHost(req, conn, allowed); err != nil {
			return err
		}
	}
	if fo := req.GetFanOut(); fo != nil {
		if err := validateFanOut(fo, a, conn, allowed); err != nil {
			return fmt.Errorf("request.fan_out: %w", err)
		}
	}
	return validateOutput(a.GetOutput(), req.GetPagination())
}

// DefaultFanOutItems and MaxFanOutItems bound the parents a fan-out walks.
const (
	DefaultFanOutItems = 50
	MaxFanOutItems     = 200
)

// validateFanOut applies the rules of a walk: both requests page (the output is
// a list), the walk is one level deep, and the per-parent request is held to
// the same host rules as the first.
func validateFanOut(fo *reliantv1.FanOutSpec, a *reliantv1.ActionSpec, conn *reliantv1.ConnectionSpec, allowed map[string]bool) error {
	req := a.GetRequest()
	if req.GetPagination() == nil {
		return fmt.Errorf("the request lists the parents and must paginate (pagination: ...), even for a single page")
	}
	if fo.GetItems() == "" {
		return fmt.Errorf("items is required: the CEL over each page that yields the list of parents")
	}
	if err := tmpl.ValidateExpr(fo.GetItems()); err != nil {
		return fmt.Errorf("items: %w", err)
	}
	if fo.GetMaxItems() < 0 || fo.GetMaxItems() > MaxFanOutItems {
		return fmt.Errorf("max_items must be 0..%d", MaxFanOutItems)
	}
	child := fo.GetRequest()
	if child == nil {
		return fmt.Errorf("request is required: what runs once for each parent")
	}
	if child.GetFanOut() != nil {
		return fmt.Errorf("request may not fan out again; a walk is one level deep")
	}
	if child.GetPagination() == nil {
		return fmt.Errorf("request must paginate (pagination: ...), even for a single page: its pages are concatenated")
	}
	if err := validateRequest(child); err != nil {
		return fmt.Errorf("request: %w", err)
	}
	if a.GetPlacement() != PlacementDaemon {
		if err := checkHost(child, conn, allowed); err != nil {
			return fmt.Errorf("request: %w", err)
		}
	}
	for _, s := range fo.GetSkipStatus() {
		if s < 400 || s > 599 {
			return fmt.Errorf("skip_status %d must be an error status (400..599)", s)
		}
	}
	return nil
}

// validateEnumTemplate checks an enum-like request field at load time: a
// template is checked for syntax (its value is checked per call, by
// CheckEnum), a literal must be one of allowed. Empty means the default.
func validateEnumTemplate(name, value string, allowed []string) error {
	if tmpl.HasExpr(value) {
		if err := tmpl.Validate(value); err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
		return nil
	}
	return CheckEnum(name, value, allowed)
}

// CheckEnum reports whether value is empty (the default) or one of allowed.
func CheckEnum(name, value string, allowed []string) error {
	if value == "" || slices.Contains(allowed, value) {
		return nil
	}
	return fmt.Errorf("%s %q must be one of %s", name, value, strings.Join(allowed, ", "))
}

func validateRequest(req *reliantv1.HttpRequestSpec) error {
	if (req.GetUrl() == "") == (req.GetPath() == "") {
		return fmt.Errorf("request needs exactly one of url or path")
	}
	method := req.GetMethod()
	if tmpl.HasExpr(method) {
		if err := tmpl.Validate(method); err != nil {
			return fmt.Errorf("request.method: %w", err)
		}
	} else if !slices.Contains(HTTPMethods, method) {
		return fmt.Errorf("request.method %q must be one of GET, POST, PUT, PATCH, DELETE", method)
	}
	if req.GetTimeoutSeconds() < 0 || req.GetTimeoutSeconds() > MaxTimeoutSeconds {
		return fmt.Errorf("request.timeout_seconds must be 0..%d", MaxTimeoutSeconds)
	}
	if req.GetMaxResponseBytes() < 0 || req.GetMaxResponseBytes() > MaxResponseBytesLimit {
		return fmt.Errorf("request.max_response_bytes must be 0..10485760")
	}
	for _, s := range []string{req.GetUrl(), req.GetPath()} {
		if err := tmpl.Validate(s); err != nil {
			return fmt.Errorf("request: %w", err)
		}
	}
	for k, v := range req.GetQuery() {
		if err := tmpl.Validate(v); err != nil {
			return fmt.Errorf("request.query.%s: %w", k, err)
		}
	}
	for k, v := range req.GetHeaders() {
		if err := tmpl.Validate(v); err != nil {
			return fmt.Errorf("request.headers.%s: %w", k, err)
		}
	}
	for name, expr := range map[string]string{"headers_expr": req.GetHeadersExpr(), "query_expr": req.GetQueryExpr(), "body_expr": req.GetBodyExpr(), "timeout_expr": req.GetTimeoutExpr()} {
		if expr == "" {
			continue
		}
		if err := tmpl.ValidateExpr(expr); err != nil {
			return fmt.Errorf("request.%s: %w", name, err)
		}
	}
	if req.GetBody() != nil && req.GetBodyExpr() != "" {
		return fmt.Errorf("request.body and request.body_expr are mutually exclusive")
	}
	for _, field := range []struct {
		name, value string
		allowed     []string
	}{
		{"body_format", req.GetBodyFormat(), BodyFormats},
		{"response_format", req.GetResponseFormat(), ResponseFormats},
		{"redirects", req.GetRedirects(), RedirectModes},
	} {
		if err := validateEnumTemplate("request."+field.name, field.value, field.allowed); err != nil {
			return err
		}
	}
	if req.GetBody() != nil {
		if err := validateBodyTemplates(req.GetBody().AsInterface()); err != nil {
			return fmt.Errorf("request.body: %w", err)
		}
	}
	for i, rule := range req.GetErrors() {
		if rule.GetStatus() == 0 && rule.GetStatusMin() == 0 {
			return fmt.Errorf("request.errors[%d] needs status or status_min/status_max", i)
		}
		if err := tmpl.Validate(rule.GetMessage()); err != nil {
			return fmt.Errorf("request.errors[%d].message: %w", i, err)
		}
		if when := rule.GetWhen(); when != "" {
			if err := tmpl.ValidateExpr(when); err != nil {
				return fmt.Errorf("request.errors[%d].when: %w", i, err)
			}
		} else if rule.GetAccept() {
			// An unguarded accept would turn every failure at its status
			// into a success.
			return fmt.Errorf("request.errors[%d] has accept and needs a when that says which responses it covers", i)
		} else if ruleCovers2xx(rule) {
			// A 2xx rule turns a success into a failure (Slack's 200 with
			// ok:false); unguarded it would fail every call.
			return fmt.Errorf("request.errors[%d] covers a 2xx status and needs a when that says which bodies are failures", i)
		}
		if rule.GetAccept() && ruleCovers2xx(rule) {
			return fmt.Errorf("request.errors[%d] has accept on a 2xx status, which is already a success", i)
		}
	}
	if p := req.GetPagination(); p != nil {
		if err := validatePagination(p); err != nil {
			return err
		}
	}
	return nil
}

// ruleCovers2xx reports whether an error rule's status or range includes a
// success status.
func ruleCovers2xx(rule *reliantv1.ErrorRule) bool {
	lo, hi := rule.GetStatus(), rule.GetStatus()
	if rule.GetStatusMin() != 0 {
		lo, hi = rule.GetStatusMin(), rule.GetStatusMax()
		if hi == 0 {
			hi = lo
		}
	}
	return lo <= 299 && hi >= 200
}

func validateBodyTemplates(v any) error {
	switch t := v.(type) {
	case string:
		return tmpl.Validate(t)
	case []any:
		for _, e := range t {
			if err := validateBodyTemplates(e); err != nil {
				return err
			}
		}
	case map[string]any:
		for _, e := range t {
			if err := validateBodyTemplates(e); err != nil {
				return err
			}
		}
	}
	return nil
}

func validatePagination(p *reliantv1.PaginationSpec) error {
	if p.GetMaxPages() < 0 || p.GetMaxPages() > MaxPaginationPages {
		return fmt.Errorf("pagination.max_pages must be 0..%d", MaxPaginationPages)
	}
	switch p.GetStyle() {
	case "link_header":
	case "cursor":
		if p.GetCursorParam() == "" || p.GetNextCursor() == "" {
			return fmt.Errorf("cursor pagination needs cursor_param and next_cursor")
		}
		if err := tmpl.ValidateExpr(p.GetNextCursor()); err != nil {
			return fmt.Errorf("pagination.next_cursor: %w", err)
		}
	case "page":
		if p.GetPageParam() == "" {
			return fmt.Errorf("page pagination needs page_param")
		}
	case "next_url":
		if p.GetNextUrl() == "" {
			return fmt.Errorf("next_url pagination needs next_url, the CEL expression naming the next page")
		}
		if err := tmpl.ValidateExpr(p.GetNextUrl()); err != nil {
			return fmt.Errorf("pagination.next_url: %w", err)
		}
	default:
		return fmt.Errorf("pagination.style %q must be link_header, cursor, page or next_url", p.GetStyle())
	}
	return nil
}

func validateOutput(o *reliantv1.OutputSpec, p *reliantv1.PaginationSpec) error {
	sel := o.GetSelect()
	if sel != "" && sel != "$" && sel != "$raw" {
		if err := tmpl.ValidateExpr(sel); err != nil {
			return fmt.Errorf("output.select: %w", err)
		}
	}
	if p != nil && (sel == "$" || sel == "$raw") && sel != "" {
		return fmt.Errorf("a paginated action needs an output.select expression that yields a list")
	}
	return nil
}

// checkHost enforces the catalog-level SSRF rule: a server/any action may only
// target the manifest's base_url host or an allowed_hosts entry. The runtime
// re-checks the rendered URL and refuses private addresses after DNS.
func checkHost(req *reliantv1.HttpRequestSpec, conn *reliantv1.ConnectionSpec, allowed map[string]bool) error {
	if conn.GetAllowAnyPublicHost() {
		if req.GetUrl() == "" {
			return fmt.Errorf("allow_any_public_host actions take a url, not a path")
		}
		return nil
	}
	if req.GetPath() != "" {
		if conn.GetBaseUrl() == "" {
			return fmt.Errorf("request.path needs connection.base_url")
		}
		if err := checkPath(req.GetPath()); err != nil {
			return fmt.Errorf("request.path: %w", err)
		}
		return nil
	}
	raw := req.GetUrl()
	prefixEnd := strings.Index(raw, "://")
	if prefixEnd < 0 {
		return fmt.Errorf("request.url %q must be an absolute https URL", raw)
	}
	rest := raw[prefixEnd+3:]
	hostEnd := strings.IndexAny(rest, "/?#")
	if hostEnd < 0 {
		hostEnd = len(rest)
	}
	authority := rest[:hostEnd]
	if tmpl.HasExpr(authority) || tmpl.HasExpr(raw[:prefixEnd]) {
		return fmt.Errorf("request.url host must be a literal in base_url or allowed_hosts, not templated")
	}
	u, err := parseHTTPS(raw)
	if err != nil {
		return fmt.Errorf("request.url: %w", err)
	}
	if !allowed[strings.ToLower(u.Host)] {
		return fmt.Errorf("request.url host %q is outside base_url and allowed_hosts", u.Host)
	}
	return nil
}
