// Copyright (c) 2026 Reliant Labs

package mcpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	forgecli "github.com/reliant-labs/forge/cli"
)

// mountForgeTools puts forge's hosted tools on srv, for both servers that have
// them: the connector's and the in-process reader's. Each call's arguments are
// read first, inside any outer middleware, which so sees a refusal too. A tool
// that is not served is not mounted either, whatever a grant names.
func mountForgeTools(srv *mcp.Server, opts forgecli.AccountToolsOptions, outer ...mcp.Middleware) error {
	served := []string{}
	for _, t := range ForgeTools() {
		if opts.Tools == nil || slices.Contains(opts.Tools, t.Name) {
			served = append(served, t.Name)
		}
	}
	opts.Tools = served
	srv.AddReceivingMiddleware(append(outer, forgeArgumentsMiddleware)...)
	return forgecli.AddHostedTools(srv, opts)
}

// forgeToolArguments is every tool and argument this package has read and
// serves. A tool that is not here is not offered, and a call naming anything
// else is refused, so what forge adds is listed here first.
var forgeToolArguments = map[string][]string{
	"benefits":             {"all", "category"},
	"envs_list":            {"project"},
	"explain_error":        {"env", "error", "error_reason", "exit_code"},
	"obs_changes":          {"env", "limit", "project", "since"},
	"obs_check":            {"env", "project", "promotion", "release", "window"},
	"obs_digest":           {"env", "limit", "project", "since"},
	"obs_init":             {"envs", "project", "service", "token_name", "ttl"},
	"obs_issue":            {"env", "events", "id", "project"},
	"obs_issues":           {"env", "from", "limit", "page_token", "project", "services", "since", "since_release", "sort", "status", "to"},
	"obs_logs":             {"env", "from", "limit", "oldest", "page_token", "project", "query", "services", "severity", "since", "to", "trace"},
	"obs_maintenance_list": {"env", "project", "since"},
	"obs_ops":              {"env", "from", "kind", "name", "project", "services", "since", "sort", "to", "top"},
	"obs_status":           {"env", "from", "limit", "project", "services", "since", "to"},
	"obs_traces":           {"env", "errors", "from", "limit", "min_duration", "page_token", "project", "route", "services", "since", "slow", "to"},
	"release_record":       {"commit", "env", "project", "run_id", "run_url", "version", "workloads", "workloads[].image", "workloads[].workload"},
	"release_show":         {"env", "project", "ref"},
	"releases_list":        {"env", "health", "limit", "project", "since"},
	"skill_list":           {"all", "group", "include_migrations"},
	"skill_load":           {"name"},
	"skill_search":         {"query"},
	"why":                  {"at", "cloud", "reason"},
}

// forgeNotServed are forge's tools that were read and are not served, each with
// what a call is told.
var forgeNotServed = map[string]string{
	// It keeps new server errors from opening an issue for up to 24 hours and
	// cannot be withdrawn. Whether a person is asked first is up to the
	// application that calls: the connector has no approval of its own.
	"obs_maintenance_declare": "obs_maintenance_declare is not available through Reliant Cloud's connector: a window keeps new errors from opening an issue and cannot be withdrawn. " +
		"A person declares it with `reliant forge obs maintenance declare <env>`; obs_maintenance_list shows what is declared",
}

// cobraWords are the command words every forge verb answers to.
var cobraWords = []string{"help", "completion", "__complete", "__completeNoDesc"}

// forgeName is an argument that names a thing: what it must be, and the words
// it cannot be.
type forgeName struct {
	argument, must string
	words          []string
}

var forgeNames = []forgeName{
	{"env", "env must be the name of an environment (envs_list names them)", cobraWords},
	{"id", "id must be an issue id (obs_issues lists them)", append([]string{
		"resolve", "ignore", "unresolve", "comment", "edit-comment", "delete-comment", "assign",
	}, cobraWords...)},
	{"ref", "ref must be a release version or promotion id (releases_list names them)", nil},
}

func forgeArgumentsMiddleware(next mcp.MethodHandler) mcp.MethodHandler {
	return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
		call, ok := req.(*mcp.CallToolRequest)
		if method != "tools/call" || !ok || call.Params == nil {
			return next(ctx, method, req)
		}
		args, err := forgeArguments(call.Params.Name, call.Params.Arguments)
		if err != nil {
			return &mcp.CallToolResult{IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: "Error: " + err.Error()}}}, nil
		}
		// Forge reads exactly what was read here.
		call.Params.Arguments = args
		return next(ctx, method, req)
	}
}

// forgeArguments checks a call of tool and returns its arguments as forge gets
// them.
func forgeArguments(tool string, raw json.RawMessage) (json.RawMessage, error) {
	if why := forgeNotServed[tool]; why != "" {
		return nil, errors.New(why)
	}
	known, ok := forgeToolArguments[tool]
	if !ok {
		return nil, fmt.Errorf("%s is not a tool of Reliant Cloud", tool)
	}
	if len(raw) == 0 {
		return raw, nil
	}
	var args map[string]any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&args); err != nil {
		return nil, errors.New("arguments must be a JSON object")
	}
	if name := unknownForgeArgument(known, "", args); name != "" {
		return nil, fmt.Errorf("%s takes no argument %q", tool, name)
	}
	for _, n := range forgeNames {
		v, _ := args[n.argument].(string)
		if v = strings.TrimSpace(v); strings.HasPrefix(v, "-") || slices.Contains(n.words, v) {
			return nil, errors.New(n.must)
		}
	}
	// A search is free text. One that opens with "-" (a negated term) gets a
	// space in front, which the query language skips.
	if q, _ := args["query"].(string); strings.HasPrefix(q, "-") {
		args["query"] = " " + q
	}
	out, err := json.Marshal(args)
	if err != nil {
		return nil, fmt.Errorf("arguments: %w", err)
	}
	return out, nil
}

// unknownForgeArgument is an argument of args, or of an object listed in one,
// that known does not have; "" when there is none.
func unknownForgeArgument(known []string, prefix string, args map[string]any) string {
	for name, v := range args {
		name = prefix + name
		if !slices.Contains(known, name) {
			return name
		}
		items, _ := v.([]any)
		for _, item := range items {
			object, _ := item.(map[string]any)
			if unknown := unknownForgeArgument(known, name+"[].", object); unknown != "" {
				return unknown
			}
		}
	}
	return ""
}
