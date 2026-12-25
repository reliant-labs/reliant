// Copyright (c) 2026 Reliant Labs

// Package attio is the Go half of attio/request@1
// (catalog/attio/manifest.yaml): one request to Attio's REST API at a path
// the caller supplies, relative to the manifest's fixed base URL. GTM's CRM
// sync renders its requests as paths ("/objects/people/records?matching_
// attribute=email_addresses", values already escaped), and a declarative
// request would escape the whole path again, so this executor checks the
// path and sends it as one literal request through httpaction's
// ExecutorCall.Do: authenticated, host-pinned, error-classified (the attio
// manifest's rules) and scrubbed exactly as every other Attio action.
//
// Importing the package registers the executor in httpaction.Executors().
//
// forge:outbound-io
//
// One request to the attio manifest's base_url, as the call's connection,
// through the guarded runner's HTTP client.
package attio

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/integrations/httpaction"
)

// Executor is the name the manifest writes after "go:".
const Executor = "attio.request"

func init() {
	httpaction.Executors().MustRegister(Executor, run)
}

// maxPathLen bounds a path, its query string included.
const maxPathLen = 2000

// pathChars are a path's characters: unreserved, sub-delims, ":", "@", "/"
// and "%" (a literal escape), and "?" "=" "&" for the query string. No
// brace, so a path is never read as a template.
var pathChars = regexp.MustCompile(`^[A-Za-z0-9\-._~!$&'()*+,;=:@/%?]*$`)

// CheckPath splits a path relative to the API's base into the part before
// its query string and the query, refusing anything that could name another
// host or climb out of the base: it starts with "/", has no "//", no dot
// segment (escaped or not), no escaped slash or backslash, no fragment, and
// only URL characters. GTM's CRM sync renders its paths to the same rule
// (internal/gtm/crm_http.go).
func CheckPath(p string) (string, url.Values, error) {
	switch {
	case len(p) > maxPathLen:
		return "", nil, fmt.Errorf("path is at most %d characters", maxPathLen)
	case !strings.HasPrefix(p, "/"):
		return "", nil, fmt.Errorf("path starts with / (it is relative to Attio's API)")
	case !pathChars.MatchString(p):
		return "", nil, fmt.Errorf("path has only URL characters (no space, backslash, brace, # or scheme)")
	}
	// An escaped slash or backslash reads as a separator to some servers
	// and proxies.
	if lower := strings.ToLower(p); strings.Contains(lower, "%2f") || strings.Contains(lower, "%5c") {
		return "", nil, fmt.Errorf("path has no escaped / or \\ (%%2F, %%5C)")
	}
	path, rawQuery, _ := strings.Cut(p, "?")
	if strings.Contains(path, "//") {
		return "", nil, fmt.Errorf("path has no // (no host, no empty segment)")
	}
	for _, seg := range strings.Split(path[1:], "/") {
		switch strings.ToLower(seg) {
		case ".", "..", "%2e", "%2e%2e", ".%2e", "%2e.":
			return "", nil, fmt.Errorf("path has no . or .. segment")
		}
	}
	if _, err := url.PathUnescape(path); err != nil {
		return "", nil, fmt.Errorf("path has an invalid escape: %w", err)
	}
	query, err := url.ParseQuery(rawQuery)
	if err != nil {
		return "", nil, fmt.Errorf("path has an invalid query string: %w", err)
	}
	return path, query, nil
}

func run(ctx context.Context, call httpaction.ExecutorCall) (*httpaction.Result, error) {
	p := call.Params
	method := strings.ToUpper(str(p["method"]))
	switch method {
	case "GET", "POST", "PUT", "PATCH":
	default:
		return nil, fmt.Errorf("invalid params: method %q is not GET, POST, PUT or PATCH", method)
	}
	path, query, err := CheckPath(str(p["path"]))
	if err != nil {
		return nil, fmt.Errorf("invalid params: %w", err)
	}
	body := p["body"]
	if method == "GET" {
		body = nil
	}
	errs, err := errorRules(call.Manifest)
	if err != nil {
		return nil, err
	}
	q := make(map[string]any, len(query))
	for k, vs := range query {
		list := make([]any, 0, len(vs))
		for _, v := range vs {
			list = append(list, v)
		}
		q[k] = list
	}
	// The path is checked above and holds no template: it reaches the URL as
	// written, appended to the manifest's base. The query and body travel as
	// params, so no value in them is ever read as a template.
	sub := &reliantv1.ActionSpec{
		Id: call.Action.GetId(),
		Request: &reliantv1.HttpRequestSpec{
			Method:         method,
			Path:           path,
			QueryExpr:      "params.query",
			BodyExpr:       "params.body",
			Errors:         errs,
			ResponseFormat: "json",
		},
		Output: &reliantv1.OutputSpec{Select: `{"status": status, "json": response}`},
	}
	params := map[string]any{"query": q, "body": body}
	res, err := call.Do(ctx, sub, params)
	if err != nil || res.StatusCode != http.StatusUnauthorized {
		return res, err
	}
	// Attio refused the token itself (a missing scope is a 403), so tell
	// the connection: a signed-in token has no expiry and no refresh token,
	// and this is how it is learned to be dead. With nothing to replace it,
	// the connection is marked for reconnecting and Attio's answer stands.
	if rc, ok := call.Credential.(httpaction.RejectableCredential); ok {
		if next, rerr := rc.Rejected(ctx); rerr == nil {
			call.Credential = next
			return call.Do(ctx, sub, params)
		}
	}
	return res, nil
}

// errorRules are the attio manifest's own error rules, read from its
// declarative self.get action: one source of how an Attio failure reads.
func errorRules(m *reliantv1.IntegrationManifest) ([]*reliantv1.ErrorRule, error) {
	for _, a := range m.GetActions() {
		if a.GetId() == "self.get" {
			return a.GetRequest().GetErrors(), nil
		}
	}
	return nil, fmt.Errorf("%s: the manifest has no self.get action to take Attio's error rules from", m.GetId())
}

func str(v any) string {
	switch s := v.(type) {
	case string:
		return s
	case nil:
		return ""
	default:
		return fmt.Sprint(s)
	}
}
