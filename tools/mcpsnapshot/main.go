// Copyright (c) 2025 Reliant Labs

// Command mcpsnapshot writes an integration's checked-in snapshot of a hosted
// MCP server's tools: it asks the server for tools/list and writes the answer,
// normalised to the manifest's McpToolSnapshot fields, as
//
//	internal/integrations/catalog/<id>/mcp_tools.yaml
//
// which the manifest's `mcp.snapshot: {$ref: mcp_tools.yaml}` pulls in. The
// catalog expands every exposed tool from that file at load, so a vendor
// cannot change Reliant's tool surface without a reviewed PR: a refresh is
// that PR. It runs on a developer's machine, never in CI. See
// dev-docs/design/integration-mcp-backend.md, "The snapshot".
//
// Usage:
//
//	go run ./tools/mcpsnapshot -id <id>               reads mcp.url from catalog/<id>/manifest.yaml
//	go run ./tools/mcpsnapshot -url <endpoint> -out <file>
//	go run ./tools/mcpsnapshot -id <id> -from-file <tools.json> -source <url>
//
// A templated mcp.url (a per-connection path segment, Cogny's workspace)
// has no endpoint of its own: pass -url with one connection's endpoint, or
// -from-file with a saved tools/list answer. The file's header then names
// -source, default the template, so a connection's params never land in it.
//
// A server that needs a token (Attio) gets MCP_SNAPSHOT_BEARER as a bearer,
// or -oauth: a browser sign-in with the developer's own account, by the MCP
// authorization spec (discovery, dynamic client registration, PKCE), with
// the manifest's mcp_oauth settings when -id names one:
//
//	task integrations:mcp-snapshot ID=attio -- --oauth
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/reliant-labs/forge/pkg/observe"
	"gopkg.in/yaml.v3"

	"github.com/reliant-labs/reliant/internal/cliauth"
)

// bearerEnv names the environment variable holding a token for a server that
// refuses an anonymous tools/list.
const bearerEnv = "MCP_SNAPSHOT_BEARER" //nolint:gosec // G101: a variable name, not a credential.

// snapshotFile is the snapshot's file name beside an integration's manifest.
const snapshotFile = "mcp_tools.yaml"

// options are one run's inputs.
type options struct {
	id, url, out, catalog string
	// source is the endpoint the snapshot's header names; default url, or
	// the manifest's template when its mcp.url is templated.
	source string
	// fromFile reads a saved tools/list answer instead of asking a server.
	fromFile string
	// timeout bounds the tools/list exchange (not the browser sign-in).
	timeout time.Duration
	// bearer is MCP_SNAPSHOT_BEARER.
	bearer string

	// oauth signs in by the MCP authorization spec instead of bearer.
	oauth bool
	// authorizationServer and scopes override the manifest's mcp_oauth.
	authorizationServer string
	scopes              []string
	signIn              signIn

	// hc makes every request; nil uses the defaults (see signIn.hc).
	hc *http.Client
}

func main() {
	o := options{bearer: os.Getenv(bearerEnv)}
	flag.StringVar(&o.id, "id", "", "integration id: read mcp.url from <catalog>/<id>/manifest.yaml and write <catalog>/<id>/"+snapshotFile)
	flag.StringVar(&o.url, "url", "", "the MCP endpoint (streamable HTTP); overrides the manifest's mcp.url")
	flag.StringVar(&o.source, "source", "", "the endpoint the snapshot's header names; default -url, or the manifest's mcp.url when it is templated")
	flag.StringVar(&o.fromFile, "from-file", "", "read a saved tools/list answer (a JSON array of tools, or an object with a tools array) instead of asking the server")
	flag.StringVar(&o.out, "out", "", "the file to write (- for stdout); default <catalog>/<id>/"+snapshotFile)
	flag.StringVar(&o.catalog, "catalog", filepath.Join("internal", "integrations", "catalog"), "the catalog directory")
	flag.DurationVar(&o.timeout, "timeout", 60*time.Second, "the timeout for the tools/list exchange")
	flag.BoolVar(&o.oauth, "oauth", false, "sign in with your own account in a browser (MCP authorization spec: discovery, dynamic client registration, PKCE), instead of "+bearerEnv)
	flag.StringVar(&o.authorizationServer, "authorization-server", "", "with -oauth: the issuer to pin; default the manifest's mcp_oauth.authorization_server")
	scopes := flag.String("scopes", "", "with -oauth: space- or comma-separated scopes; default the manifest's mcp_oauth.scopes, else the server's hint")
	flag.DurationVar(&o.signIn.timeout, "oauth-timeout", 5*time.Minute, "with -oauth: how long to wait for the browser sign-in")
	flag.Parse()
	if flag.NArg() > 0 {
		fatal(fmt.Errorf("unexpected arguments: %v", flag.Args()))
	}
	o.scopes = splitScopes(*scopes)
	o.signIn.openURL = cliauth.OpenBrowser
	o.signIn.out = os.Stderr
	if err := run(o); err != nil {
		fatal(err)
	}
}

func run(o options) error {
	var auth oauthConfig
	if o.id != "" {
		m, err := readManifest(filepath.Join(o.catalog, o.id, "manifest.yaml"))
		if err != nil {
			return err
		}
		templated := strings.Contains(m.MCP.URL, "{{")
		if templated && o.source == "" {
			o.source = m.MCP.URL
		}
		if o.url == "" && o.fromFile == "" {
			if m.MCP.URL == "" {
				return fmt.Errorf("%s has no mcp.url", filepath.Join(o.catalog, o.id, "manifest.yaml"))
			}
			if templated {
				return fmt.Errorf("%s's mcp.url %s is templated: pass -url with one connection's endpoint (its params filled in), or -from-file", o.id, m.MCP.URL)
			}
			o.url = m.MCP.URL
		}
		if o.out == "" {
			o.out = filepath.Join(o.catalog, o.id, snapshotFile)
		}
		auth = m.oauthConfig()
	}
	if o.source == "" {
		o.source = o.url
	}
	if o.fromFile != "" {
		if o.source == "" || o.out == "" {
			return errors.New("-from-file needs -id <integration>, or -source <endpoint> and -out <file>")
		}
		data, err := os.ReadFile(o.fromFile)
		if err != nil {
			return err
		}
		tools, err := decodeToolsList(data)
		if err != nil {
			return fmt.Errorf("%s: %w", o.fromFile, err)
		}
		return write(o, tools)
	}
	if o.url == "" || o.out == "" {
		return errors.New("give -id <integration>, or -url <endpoint> and -out <file>")
	}
	bearer := o.bearer
	if o.oauth {
		if bearer != "" {
			return fmt.Errorf("give -oauth or %s, not both", bearerEnv)
		}
		if o.authorizationServer != "" {
			auth.AuthorizationServer = o.authorizationServer
		}
		if len(o.scopes) > 0 {
			auth.Scopes = o.scopes
		}
		if o.signIn.hc == nil {
			o.signIn.hc = o.hc
		}
		tok, err := o.signIn.token(context.Background(), o.id, o.url, auth)
		if err != nil {
			return fmt.Errorf("sign in: %w", err)
		}
		bearer = tok
	}
	ctx, cancel := context.WithTimeout(context.Background(), o.timeout)
	defer cancel()
	hc := o.hc
	if hc == nil {
		hc = observe.NewHTTPClient(observe.HTTPClientOptions{Timeout: o.timeout})
	}
	tools, err := fetchTools(ctx, hc, o.url, bearer)
	if err != nil {
		return err
	}
	return write(o, tools)
}

// write renders tools under o.source's header to o.out.
func write(o options, tools []json.RawMessage) error {
	data, err := render(o.source, tools)
	if err != nil {
		return err
	}
	if o.out == "-" {
		_, err = os.Stdout.Write(data)
		return err
	}
	if err := os.MkdirAll(filepath.Dir(o.out), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(o.out, data, 0o644); err != nil {
		return err
	}
	fmt.Fprintf(os.Stderr, "mcpsnapshot: wrote %d tools from %s to %s\n", len(tools), o.source, o.out)
	return nil
}

// decodeToolsList reads a saved tools/list answer: the tools array itself,
// the result object ({"tools": [...]}) or the whole JSON-RPC response.
func decodeToolsList(data []byte) ([]json.RawMessage, error) {
	var tools []json.RawMessage
	if err := json.Unmarshal(data, &tools); err == nil {
		return tools, nil
	}
	var res struct {
		Tools  []json.RawMessage `json:"tools"`
		Result *struct {
			Tools []json.RawMessage `json:"tools"`
		} `json:"result"`
	}
	if err := json.Unmarshal(data, &res); err != nil {
		return nil, err
	}
	if res.Result != nil {
		return res.Result.Tools, nil
	}
	if res.Tools == nil {
		return nil, errors.New("no tools array")
	}
	return res.Tools, nil
}

// manifestFields is what the tool reads from a manifest, without the manifest
// package, so it works on a manifest the loader would still refuse (a new mcp
// block whose snapshot does not exist yet is exactly that).
type manifestFields struct {
	Connection struct {
		Auth []struct {
			McpOAuth *struct {
				AuthorizationServer string            `yaml:"authorization_server"`
				Scopes              []string          `yaml:"scopes"`
				Resource            string            `yaml:"resource"`
				AuthorizeParams     map[string]string `yaml:"authorize_params"`
			} `yaml:"mcp_oauth"`
		} `yaml:"auth"`
	} `yaml:"connection"`
	MCP struct {
		URL string `yaml:"url"`
	} `yaml:"mcp"`
}

func readManifest(file string) (*manifestFields, error) {
	data, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	var m manifestFields
	if err := yaml.Unmarshal(data, &m); err != nil {
		return nil, fmt.Errorf("%s: %w", file, err)
	}
	return &m, nil
}

// oauthConfig is the manifest's mcp_oauth method as the sign-in takes it;
// zero when the manifest declares none.
func (m *manifestFields) oauthConfig() oauthConfig {
	for _, a := range m.Connection.Auth {
		if o := a.McpOAuth; o != nil {
			return oauthConfig{
				AuthorizationServer: o.AuthorizationServer,
				Scopes:              o.Scopes,
				OmitResource:        o.Resource == "omit",
				AuthorizeParams:     o.AuthorizeParams,
			}
		}
	}
	return oauthConfig{}
}

func splitScopes(s string) []string {
	return strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == ' ' })
}

func fatal(err error) {
	fmt.Fprintln(os.Stderr, "mcpsnapshot:", err)
	os.Exit(1)
}
