// Copyright (c) 2026 Reliant Labs

package mcpserver

import (
	"context"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	forgecli "github.com/reliant-labs/forge/cli"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/integrations/httpaction"
	"github.com/reliant-labs/reliant/internal/integrations/reliantcloud"
)

// forgeToolCall calls one tool and answers its text.
type forgeToolCall func(t *testing.T, tool string, args map[string]any) (text string, isError bool)

// forgeArgumentSamples are values a normal call carries.
var forgeArgumentSamples = map[string]any{
	"project": "shop", "env": "prod", "id": "ISS-1", "ref": "v1", "query": "timeout", "version": "v1",
	"envs": []any{"prod"}, "name": "forge", "workload": "api", "image": "registry.example/api@sha256:" + strings.Repeat("a", 64),
}

// isolateForge gives a test no project and no sign-in of this machine's.
func isolateForge(t *testing.T) {
	t.Helper()
	home := t.TempDir()
	t.Chdir(home)
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", home)
	t.Setenv("FORGE_CREDENTIAL_HELPER", "")
	t.Setenv("FORGE_CONTROL_PLANE_TOKEN", "")
}

// forgeTextArguments is every argument of schema that takes text: "env",
// "envs[]", "workloads[].image".
func forgeTextArguments(schema map[string]any) []string {
	var out []string
	props, _ := schema["properties"].(map[string]any)
	for name, p := range props {
		prop, _ := p.(map[string]any)
		types, _ := prop["type"].([]any)
		if s, ok := prop["type"].(string); ok {
			types = []any{s}
		}
		switch items, _ := prop["items"].(map[string]any); {
		case slices.Contains(types, any("string")):
			out = append(out, name)
		case slices.Contains(types, any("array")) && items["type"] == "string":
			out = append(out, name+"[]")
		case slices.Contains(types, any("array")) && items["type"] == "object":
			for _, nested := range forgeTextArguments(items) {
				out = append(out, name+"[]."+nested)
			}
		}
	}
	slices.Sort(out)
	return out
}

// forgeArgumentNames is every argument of schema, whatever it takes.
func forgeArgumentNames(schema map[string]any) []string {
	var out []string
	props, _ := schema["properties"].(map[string]any)
	for name, p := range props {
		out = append(out, name)
		prop, _ := p.(map[string]any)
		if items, _ := prop["items"].(map[string]any); items != nil {
			for _, nested := range forgeArgumentNames(items) {
				out = append(out, name+"[]."+nested)
			}
		}
	}
	slices.Sort(out)
	return out
}

// forgeSampleArguments is a normal call of schema, with argument set to value
// ("" leaves it a normal call).
func forgeSampleArguments(schema map[string]any, argument, value string) map[string]any {
	sample := func(name string) any {
		if v, ok := forgeArgumentSamples[name]; ok {
			return v
		}
		return "x"
	}
	args := map[string]any{}
	required, _ := schema["required"].([]any)
	for _, r := range required {
		args[r.(string)] = sample(r.(string))
	}
	switch name, nested, isList := strings.Cut(argument, "[]"); {
	case argument == "":
	case !isList:
		args[name] = value
	case nested == "":
		args[name] = []any{value}
	default:
		item := map[string]any{"workload": sample("workload"), "image": sample("image")}
		item[strings.TrimPrefix(nested, ".")] = value
		args[name] = []any{item}
	}
	return args
}

// forgeCommandWords are the words forge's own command tree reads as a command.
func forgeCommandWords(t *testing.T) []string {
	t.Helper()
	issue, _, err := forgecli.NewRootCmd().Find([]string{"obs", "issue"})
	require.NoError(t, err)
	require.Equal(t, "issue", issue.Name())
	words := slices.Clone(cobraWords)
	for _, c := range issue.Commands() {
		words = append(append(words, c.Name()), c.Aliases...)
	}
	require.Contains(t, words, "resolve")
	return words
}

// walkForgeArguments gives every text argument of every tool a value that is
// shaped like an option or a command, and expects it to be only ever a value.
// env, id and ref name things, so theirs is refused before anything is read.
func walkForgeArguments(t *testing.T, tools []*mcp.Tool, cp *fakeForgeControlPlane, call forgeToolCall) {
	t.Helper()
	options := []string{"--zz-probe", " --zz-probe", "--zz-probe=1", "-h"}
	words := forgeCommandWords(t)
	for _, tool := range tools {
		schema, _ := tool.InputSchema.(map[string]any)

		text, _ := call(t, tool.Name, forgeSampleArguments(schema, "", ""))
		for _, n := range forgeNames {
			assert.NotContains(t, text, n.must, "%s: a normal call is answered", tool.Name)
		}

		for _, argument := range forgeTextArguments(schema) {
			named := slices.IndexFunc(forgeNames, func(n forgeName) bool { return n.argument == argument })
			values := options
			switch argument {
			case "env":
				values = append(slices.Clone(options), cobraWords...)
			case "id":
				values = append(slices.Clone(options), words...)
			}
			for _, value := range values {
				before := len(cp.bearers())
				text, isError := call(t, tool.Name, forgeSampleArguments(schema, argument, value))
				at := tool.Name + " " + argument + "=" + value
				if named >= 0 {
					assert.True(t, isError, at)
					assert.Contains(t, text, forgeNames[named].must, at)
					assert.Len(t, cp.bearers(), before, "%s: nothing is run", at)
					continue
				}
				// What forge says when it reads a value as an option or a command.
				for _, sign := range []string{"unknown flag", "unknown shorthand", "unknown command", "no answer"} {
					if isError {
						assert.NotContains(t, text, sign, at)
					}
				}
			}
		}
	}
}

// forgeServerCaller lists and calls the connector's own server, in memory.
func forgeServerCaller(t *testing.T, controlPlaneURL string) ([]*mcp.Tool, forgeToolCall) {
	t.Helper()
	var names []string
	for _, tool := range ForgeTools() {
		names = append(names, tool.Name)
	}
	store := newMemStore()
	grant := forgeGrant("g-forge", nil, names)
	require.NoError(t, store.CreateGrant(context.Background(), grant))
	srv, err := NewForgeServer(forgeSessionForGrant(grant), ForgeServerDeps{
		Store: store, ControlPlaneURL: controlPlaneURL, SessionToken: "user-jwt",
		BoundGrant: func(context.Context, string) (string, error) { return grant.ID, nil },
	})
	require.NoError(t, err)
	cs := connectInMemory(t, srv)
	list, err := cs.ListTools(context.Background(), nil)
	require.NoError(t, err)
	require.Len(t, list.Tools, len(names), "every tool that is served is walked")
	return list.Tools, func(t *testing.T, tool string, args map[string]any) (string, bool) {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: tool, Arguments: args})
		if !assert.NoError(t, err, "%s %v", tool, args) {
			return err.Error(), true
		}
		var text []string
		for _, c := range res.Content {
			if tc, ok := c.(*mcp.TextContent); ok {
				text = append(text, tc.Text)
			}
		}
		return strings.Join(text, "\n"), res.IsError
	}
}

func TestForgeToolArgumentsAreValues(t *testing.T) {
	isolateForge(t)
	cp := &fakeForgeControlPlane{}
	srv := httptest.NewServer(cp)
	t.Cleanup(srv.Close)
	tools, call := forgeServerCaller(t, srv.URL)
	walkForgeArguments(t, tools, cp, call)

	for _, tool := range []string{"envs_list", "obs_status", "obs_check", "obs_issue", "obs_logs", "releases_list"} {
		args := map[string]any{"project": "shop", "env": "prod"}
		switch tool {
		case "envs_list":
			delete(args, "env")
		case "obs_issue":
			args["id"] = "ISS-1"
		}
		text, isError := call(t, tool, args)
		assert.False(t, isError, "%s: a normal call is answered: %s", tool, text)
	}

	// A search may open with a negated term, and is only ever the search.
	text, _ := call(t, "obs_logs", map[string]any{"project": "shop", "env": "prod", "query": "-timeout"})
	assert.Contains(t, text, "SearchLogs", "a negated term is searched for")
	args, err := forgeArguments("obs_logs", []byte(`{"query":"-timeout","limit":5}`))
	require.NoError(t, err)
	assert.JSONEq(t, `{"query":" -timeout","limit":5}`, string(args))
}

// The list is forge's tools and arguments as they are pinned, but for the tools
// that are not served on purpose: a change to either is read here before it is
// served.
func TestForgeToolArgumentsAreListed(t *testing.T) {
	want := map[string][]string{}
	refused := maps.Clone(forgeNotServed)
	for _, tool := range forgesOwnTools(t) {
		if refused[tool.Name] != "" {
			delete(refused, tool.Name)
			continue
		}
		schema, _ := tool.InputSchema.(map[string]any)
		want[tool.Name] = forgeArgumentNames(schema)
	}
	got := map[string][]string{}
	for name, arguments := range forgeToolArguments {
		got[name] = slices.Sorted(slices.Values(arguments))
	}
	assert.Equal(t, want, got, "forge's tools or arguments differ from forgeToolArguments (forge_arguments.go): "+
		"read each new or renamed one, then list it there or in forgeNotServed, and drop what forge no longer has")
	assert.Empty(t, refused, "forge no longer has these: drop them from forgeNotServed")
}

// forgesOwnTools is every tool forge registers, served here or not.
func forgesOwnTools(t *testing.T) []*mcp.Tool {
	t.Helper()
	srv := mcp.NewServer(&mcp.Implementation{Name: "forge", Version: "1"}, nil)
	require.NoError(t, forgecli.AddHostedTools(srv, forgecli.AccountToolsOptions{
		ControlPlaneURL: "http://cp.invalid",
		Token:           func(context.Context, *mcp.CallToolRequest) (string, error) { return "t", nil },
	}))
	list, err := connectInMemory(t, srv).ListTools(context.Background(), nil)
	require.NoError(t, err)
	require.Len(t, list.Tools, len(forgecli.HostedTools()))
	return list.Tools
}

func connectInMemory(t *testing.T, srv *mcp.Server) *mcp.ClientSession {
	t.Helper()
	serverSide, clientSide := mcp.NewInMemoryTransports()
	ss, err := srv.Connect(context.Background(), serverSide, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = ss.Close() })
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil).Connect(context.Background(), clientSide, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = cs.Close() })
	return cs
}

// Declaring maintenance cannot be withdrawn, so it is not served: not in the
// catalog a person grants from, not to a grant that names it, and not to the
// in-process reader. Reading what is declared is.
func TestForgeMaintenanceIsReadOnly(t *testing.T) {
	const declare, list = "obs_maintenance_declare", "obs_maintenance_list"
	assert.Equal(t, []string{declare}, slices.Collect(maps.Keys(forgeNotServed)))
	command, _, err := forgecli.NewRootCmd().Find([]string{"obs", "maintenance", "declare"})
	require.NoError(t, err)
	assert.Contains(t, forgeNotServed[declare], "`reliant forge obs maintenance "+command.Use+"`", "the refusal names forge's command as it is")
	_, offered := ForgeToolByName(declare)
	assert.False(t, offered)
	read, offered := ForgeToolByName(list)
	assert.True(t, offered)
	assert.False(t, read.Mutating)

	cp := &fakeForgeControlPlane{}
	web := httptest.NewServer(cp)
	t.Cleanup(web.Close)
	store := newMemStore()
	grant := forgeGrant("g-forge", nil, []string{declare, list})
	require.NoError(t, store.CreateGrant(context.Background(), grant))
	srv, err := NewForgeServer(forgeSessionForGrant(grant), ForgeServerDeps{
		Store: store, ControlPlaneURL: web.URL, SessionToken: "user-jwt",
		BoundGrant: func(context.Context, string) (string, error) { return grant.ID, nil },
	})
	require.NoError(t, err)
	cs := connectInMemory(t, srv)
	tools, err := cs.ListTools(context.Background(), nil)
	require.NoError(t, err)
	require.Len(t, tools.Tools, 1)
	assert.Equal(t, list, tools.Tools[0].Name)
	args := map[string]any{"project": "shop", "env": "prod", "from": "now", "to": "2030-01-01T00:00:00Z", "reason": "x"}
	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: declare, Arguments: args})
	require.NoError(t, err)
	assert.True(t, res.IsError)
	assert.Equal(t, []mcp.Content{&mcp.TextContent{Text: "Error: " + forgeNotServed[declare]}}, res.Content)

	origin, err := url.Parse(web.URL)
	require.NoError(t, err)
	_, err = NewForgeReader(fakeForgeCredential{origin}).Read(context.Background(), ForgeRead{UserID: "user-1", Tool: declare, Arguments: args})
	require.ErrorContains(t, err, "not a read tool")
	assert.Empty(t, cp.bearers(), "nothing reaches the control plane")
}

// What the list does not have is refused before it reaches a tool, even one
// that would take it.
func TestForgeUnlistedCallsAreRefused(t *testing.T) {
	srv := mcp.NewServer(&mcp.Implementation{Name: "reliant-forge", Version: serverVersion}, nil)
	require.NoError(t, mountForgeTools(srv, forgecli.AccountToolsOptions{
		ControlPlaneURL: "http://cp.invalid",
		Token:           func(context.Context, *mcp.CallToolRequest) (string, error) { return "t", nil },
	}))
	var ran []string
	// Stand-ins that take anything: a tool forge could add, and one it has
	// with an argument it could add.
	for _, name := range []string{"obs_new", "skill_load", "release_record"} {
		srv.AddTool(&mcp.Tool{Name: name, InputSchema: map[string]any{"type": "object"}},
			func(_ context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
				ran = append(ran, req.Params.Name)
				return &mcp.CallToolResult{}, nil
			})
	}
	cs := connectInMemory(t, srv)

	for _, c := range []struct {
		tool string
		args map[string]any
		says string
	}{
		{"obs_new", nil, "obs_new is not a tool of Reliant Cloud"},
		{"obs_new", map[string]any{"env": "prod"}, "obs_new is not a tool of Reliant Cloud"},
		{"skill_load", map[string]any{"name": "db", "path": "x"}, `skill_load takes no argument "path"`},
		{"skill_load", map[string]any{"Name": "db"}, `skill_load takes no argument "Name"`},
		{"release_record", map[string]any{"workloads": []any{map[string]any{"file": "x"}}}, `release_record takes no argument "workloads[].file"`},
	} {
		res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: c.tool, Arguments: c.args})
		require.NoError(t, err)
		assert.True(t, res.IsError, "%s %v", c.tool, c.args)
		assert.Equal(t, []mcp.Content{&mcp.TextContent{Text: "Error: " + c.says}}, res.Content, "%s %v", c.tool, c.args)
	}
	assert.Empty(t, ran, "nothing is run")

	_, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "skill_load", Arguments: map[string]any{"name": "db"}})
	require.NoError(t, err)
	assert.Equal(t, []string{"skill_load"}, ran, "a listed call is passed on")
}

// fakeForgeCredential is a person's delegated credential for one control plane.
type fakeForgeCredential struct{ origin *url.URL }

func (c fakeForgeCredential) OrgCredential(context.Context, string, string) (httpaction.Credential, error) {
	return c, nil
}
func (fakeForgeCredential) ConnectionID() string      { return "conn" }
func (fakeForgeCredential) Apply(*http.Request) error { return nil }
func (fakeForgeCredential) Scrub(s string) string     { return s }
func (fakeForgeCredential) Params() map[string]string {
	return map[string]string{reliantcloud.OrgParam: "org-1"}
}
func (c fakeForgeCredential) Origin() *url.URL   { return c.origin }
func (fakeForgeCredential) Client() *http.Client { return &http.Client{} }

// The in-process reader reads its arguments the same way.
func TestForgeReaderArgumentsAreValues(t *testing.T) {
	isolateForge(t)
	cp := &fakeForgeControlPlane{}
	srv := httptest.NewServer(cp)
	t.Cleanup(srv.Close)
	origin, err := url.Parse(srv.URL)
	require.NoError(t, err)
	reader := NewForgeReader(fakeForgeCredential{origin})

	listed, _ := forgeServerCaller(t, srv.URL)
	reads := slices.DeleteFunc(slices.Clone(listed), func(tool *mcp.Tool) bool {
		info, ok := ForgeToolByName(tool.Name)
		return !ok || info.Mutating
	})
	call := func(t *testing.T, tool string, args map[string]any) (string, bool) {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		res, err := reader.Read(ctx, ForgeRead{UserID: "user-1", Tool: tool, Arguments: maps.Clone(args)})
		if !assert.NoError(t, err, "%s %v", tool, args) {
			return err.Error(), true
		}
		return res.Text, res.IsError
	}
	walkForgeArguments(t, reads, cp, call)

	text, isError := call(t, "obs_check", map[string]any{"project": "shop", "env": "prod"})
	assert.False(t, isError, "a normal call is answered: %s", text)
}
