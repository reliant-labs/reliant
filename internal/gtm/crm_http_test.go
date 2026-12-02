// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"net/url"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The origin the CRM sync workflow prefixes; GTM never holds one.
const testCRMOrigin = "https://api.attio.com/v2"

// A path template is relative, one-slash, dot-free, with a literal query,
// and checked when the mapping is saved.
func TestCRMPathTemplates(t *testing.T) {
	for _, ok := range []string{
		"/notes",
		"/objects/people/records?matching_attribute=email_addresses",
		"/objects/deals/records/{{deal.id}}",
		"/objects/{{contact.crm_id}}/x:y@z",
	} {
		assert.NoError(t, checkCRMPathTemplate(ok), ok)
	}
	for name, bad := range map[string]string{
		"no leading slash":                 "objects/people",
		"a scheme":                         "https://evil.example/x",
		"a host":                           "//evil.example/x",
		"an empty segment":                 "/objects//people",
		"a dot segment":                    "/objects/../workspace_members",
		"an escaped dot":                   "/objects/%2e%2e/x",
		"a backslash":                      `/objects\people`,
		"a fragment":                       "/objects#x",
		"a space":                          "/objects/a b",
		"a value in the query":             "/objects?x={{contact.email}}",
		"an optional segment":              "/objects/{{deal.id?}}",
		"an unknown value":                 "/objects/{{nope}}",
		"an escaped slash":                 "/objects/a%2Fb",
		"an escaped slash, lower case":     "/objects/a%2fb",
		"an escaped backslash":             "/objects/a%5Cb",
		"an escaped backslash, lower case": "/objects/a%5cb",
		"an escaped slash in the query":    "/objects?x=%2F",
		"a placeholder in the query":       "/objects/records?matching_attribute={{contact.email}}",
		"a space in the query":             "/objects?x=a b",
		"a fragment in the query":          "/objects?x=1#y",
		"a brace in the query":             "/objects?x={y}",
		"a backslash in the query":         `/objects?x=\y`,
	} {
		assert.Error(t, checkCRMPathTemplate(bad), name)
	}
}

// No value, however hostile, changes the host or adds a segment: one with
// a slash or a backslash, or that is a dot segment, is refused; any other
// is escaped into its one segment.
func TestCRMPathRenderHostileValues(t *testing.T) {
	for _, v := range []string{"../../workspace_members", "a/b", "/", "http://evil.example/", "//evil.example", `\\evil.example`, `a\b`, ".", "..", ""} {
		_, err := renderCRMPath("/objects/deals/records/{{deal.id}}", crmVars{"deal.id": v})
		assert.Error(t, err, "%q is refused", v)
	}
	for _, v := range []string{
		"?x=1", "#frag", "%2e%2e", "%2f", "%5C", "@evil.example", "evil.example:443", "rec 1", "réc", "a;b,c", "\x00\r\n", "...",
	} {
		path, err := renderCRMPath("/objects/deals/records/{{deal.id}}", crmVars{"deal.id": v})
		require.NoError(t, err, "%q is escaped, not refused", v)
		u, err := url.Parse(testCRMOrigin + path)
		require.NoError(t, err, v)
		assert.Equal(t, "api.attio.com", u.Host, "%q stays on the API's host", v)
		assert.Nil(t, u.User, v)
		assert.Empty(t, u.RawQuery, "%q adds no query", v)
		assert.Empty(t, u.Fragment, "%q adds no fragment", v)
		assert.True(t, strings.HasPrefix(u.EscapedPath(), "/v2/objects/deals/records/"), "%q: %s", v, u.EscapedPath())
		assert.Equal(t, 5, strings.Count(u.EscapedPath(), "/"), "%q is one segment: %s", v, u.EscapedPath())
	}
	_, err := renderCRMPath("/objects/{{item.to}}", crmVars{"item.to": []string{"a", "b"}})
	assert.Error(t, err, "a list is no segment")
	path, err := renderCRMPath("/objects/people/records?matching_attribute=email_addresses", crmVars{})
	require.NoError(t, err)
	assert.Equal(t, "/objects/people/records?matching_attribute=email_addresses", path, "the literal query is kept")
}

// A body is rendered by the data-only engine: a value is inserted as data,
// never read as a template or able to break out of its string.
func TestCRMHTTPBodyIsData(t *testing.T) {
	m := mustMapping(t, `{"activity_log":{"http":{"method":"POST","path":"/notes","body":{"data":{"title":"{{activity.title}}","parent":"{{contact.crm_id}}"}},"id_path":"data.id.note_id"}}}`)
	call, err := renderCRMHTTP(*m.ActivityLog.HTTP, crmVars{"activity.title": `x"},"evil":{{contact.crm_id}}`, "contact.crm_id": "rec-1"})
	require.NoError(t, err)
	assert.JSONEq(t, `{"data":{"title":"x\"},\"evil\":{{contact.crm_id}}","parent":"rec-1"}}`, string(call.Body))
	assert.Equal(t, []string{"POST", "/notes", "data.id.note_id"}, []string{call.Method, call.Path, call.IDPath})
}

// HTTP and tools never mix: an HTTP connector maps every verb as a
// request, and only an HTTP connector may.
func TestCRMConnectorHTTPRules(t *testing.T) {
	httpMapping := mustMapping(t, `{"contact_upsert":{"http":{"method":"PUT","path":"/people","body":{"e":"{{contact.email}}"}}}}`)
	toolMapping := mustMapping(t, `{"contact_upsert":{"tool":"mcp__crm__upsert"}}`)
	assert.NoError(t, checkCRMTools(CRMConnectorIntegration, crmConnectorHTTP, httpMapping))
	assert.Error(t, checkCRMTools(CRMConnectorMCP, "crm", httpMapping), "an MCP connector makes no requests")
	assert.Error(t, checkCRMTools(CRMConnectorIntegration, crmConnectorHTTP, toolMapping), "an HTTP connector calls no tools")
	for name, bad := range map[string]string{
		"a GET write":         `{"contact_upsert":{"http":{"method":"GET","path":"/people","body":{}}}}`,
		"a DELETE":            `{"contact_upsert":{"http":{"method":"DELETE","path":"/people","body":{}}}}`,
		"a lower-case method": `{"contact_upsert":{"http":{"method":"put","path":"/people","body":{}}}}`,
		"a DELETE setup read": `{"setup":{"statuses":{"path":"/s","list_path":"data","id_path":"id","name_path":"t"},"members":{"path":"/m","list_path":"data","id_path":"id","name_path":"e"},"create_status":{"method":"DELETE","path":"/s","body":{}}}}`,
		"no body":             `{"contact_upsert":{"http":{"method":"PUT","path":"/people"}}}`,
		"a bad id path":       `{"contact_upsert":{"http":{"method":"PUT","path":"/people","body":{},"id_path":"data[0]"}}}`,
		"http and a tool":     `{"contact_upsert":{"tool":"mcp__crm__x","http":{"method":"PUT","path":"/people","body":{}}}}`,
		"a host in the path":  `{"contact_upsert":{"http":{"method":"PUT","path":"//evil.example/x","body":{}}}}`,
		"a deal without read": `{"deal_stage":{"http":{"update":{"method":"PATCH","path":"/d","body":{}},"create":{"method":"POST","path":"/d","body":{}},"list_path":"data","id_path":"id","stage_path":"s"}}}`,
	} {
		_, err := ParseCRMMapping(bad)
		assert.ErrorIs(t, err, ErrInvalidArgument, name)
	}
}

func TestCRMJSONAt(t *testing.T) {
	v := map[string]any{"data": []any{map[string]any{"values": map[string]any{"stage": []any{map[string]any{"status": map[string]any{"title": "Lead"}}}}}}}
	assert.Equal(t, "Lead", crmJSONString(crmJSONList(v, "data")[0], "values.stage.0.status.title"))
	assert.Equal(t, "", crmJSONString(v, "data.5.values"))
	assert.Nil(t, crmJSONList(v, "nope"))
}
