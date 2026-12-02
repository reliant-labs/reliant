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
//
// A server that needs a token (Attio) gets MCP_SNAPSHOT_BEARER as a bearer.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"gopkg.in/yaml.v3"
)

// bearerEnv names the environment variable holding a token for a server that
// refuses an anonymous tools/list.
const bearerEnv = "MCP_SNAPSHOT_BEARER" //nolint:gosec // G101: a variable name, not a credential.

// snapshotFile is the snapshot's file name beside an integration's manifest.
const snapshotFile = "mcp_tools.yaml"

func main() {
	id := flag.String("id", "", "integration id: read mcp.url from <catalog>/<id>/manifest.yaml and write <catalog>/<id>/"+snapshotFile)
	url := flag.String("url", "", "the MCP endpoint (streamable HTTP); overrides the manifest's mcp.url")
	out := flag.String("out", "", "the file to write (- for stdout); default <catalog>/<id>/"+snapshotFile)
	catalog := flag.String("catalog", filepath.Join("internal", "integrations", "catalog"), "the catalog directory")
	timeout := flag.Duration("timeout", 60*time.Second, "the timeout for the whole exchange")
	flag.Parse()
	if flag.NArg() > 0 {
		fatal(fmt.Errorf("unexpected arguments: %v", flag.Args()))
	}
	if err := run(*id, *url, *out, *catalog, *timeout); err != nil {
		fatal(err)
	}
}

func run(id, url, out, catalog string, timeout time.Duration) error {
	if id != "" {
		if url == "" {
			u, err := manifestURL(filepath.Join(catalog, id, "manifest.yaml"))
			if err != nil {
				return err
			}
			url = u
		}
		if out == "" {
			out = filepath.Join(catalog, id, snapshotFile)
		}
	}
	if url == "" || out == "" {
		return errors.New("give -id <integration>, or -url <endpoint> and -out <file>")
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	tools, err := fetchTools(ctx, http.DefaultClient, url, os.Getenv(bearerEnv))
	if err != nil {
		return err
	}
	data, err := render(url, tools)
	if err != nil {
		return err
	}
	if out == "-" {
		_, err = os.Stdout.Write(data)
		return err
	}
	if err := os.MkdirAll(filepath.Dir(out), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(out, data, 0o644); err != nil {
		return err
	}
	fmt.Fprintf(os.Stderr, "mcpsnapshot: wrote %d tools from %s to %s\n", len(tools), url, out)
	return nil
}

// manifestURL reads mcp.url from a manifest without the manifest package, so
// the tool works on a manifest the loader would still refuse (a new mcp block
// whose snapshot does not exist yet is exactly that).
func manifestURL(file string) (string, error) {
	data, err := os.ReadFile(file)
	if err != nil {
		return "", err
	}
	var m struct {
		MCP struct {
			URL string `yaml:"url"`
		} `yaml:"mcp"`
	}
	if err := yaml.Unmarshal(data, &m); err != nil {
		return "", fmt.Errorf("%s: %w", file, err)
	}
	if m.MCP.URL == "" {
		return "", fmt.Errorf("%s has no mcp.url", file)
	}
	return m.MCP.URL, nil
}

func fatal(err error) {
	fmt.Fprintln(os.Stderr, "mcpsnapshot:", err)
	os.Exit(1)
}
