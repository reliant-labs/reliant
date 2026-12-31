// Copyright (c) 2025 Reliant Labs
package cmd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/reliant-labs/forge/pkg/oauth2"
	"github.com/spf13/cobra"

	"github.com/reliant-labs/reliant/cmd/reliant/cliconn"
	"github.com/reliant-labs/reliant/gen/controlplane/services/secret_store/v1/controlplanev1connect"
	"github.com/reliant-labs/reliant/internal/llm/tools"
	"github.com/reliant-labs/reliant/internal/secretlisting"
)

// `reliant secret` is the stored secrets a person (or an agent's shell, as
// that person) can USE, across every org they belong to — by name, never by
// value. `list` answers "which secrets can I use, and where" in one call,
// through the control plane's SecretStoreService.ListUsableSecrets as the CLI
// login. It prints each as <project>/<env>/<NAME>, the form `reliant secret
// exec` takes (secret_exec.go). Setting and rotating stay with `reliant forge
// env secret` and the console's Secrets page; nothing here prints a value.

// secretListClient is the control plane's SecretStoreService as the CLI
// login; tests replace it.
var secretListClient = func(ctx context.Context, cmd *cobra.Command) (secretlisting.Client, error) {
	conn, err := cliconn.ResolveConnection(cmd)
	if err != nil {
		return nil, err
	}
	meta, err := oauth2.DiscoverAuthorizationServer(ctx, conn.HTTPClientWithBearer(""), conn.ServerURL)
	if err != nil {
		return nil, fmt.Errorf("finding the control plane for %s: %w", conn.ServerURL, err)
	}
	issuer := strings.TrimRight(strings.TrimSpace(meta.Issuer), "/")
	if issuer == "" {
		return nil, fmt.Errorf("%s names no control plane; hosted secrets exist only on hosted Reliant", conn.ServerURL)
	}
	return controlplanev1connect.NewSecretStoreServiceClient(conn.HTTPClient(), issuer), nil
}

func newSecretCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:     "secret",
		Aliases: []string{"secrets"},
		Short:   "Find the stored secrets you can use, and run a command with them after approval",
		Long: `Find the hosted secrets you can use, across every org you belong to.

Secrets are listed by NAME, never by value: no reliant command prints a
secret's value. Each is named <project>/<env>/<NAME>, the form 'reliant
secret exec' takes to run a command with it, once a person approves that use
in the Reliant app. To set or rotate one, use 'reliant forge env secret' or
the Secrets page.`,
	}
	cmd.AddCommand(newSecretListCmd(), newSecretExecCmd())

	return cmd
}

type secretListFlags struct {
	name, project, env, org string
	metadata, json          bool
}

func newSecretListCmd() *cobra.Command {
	var f secretListFlags
	cmd := &cobra.Command{
		Use:     "list",
		Aliases: []string{"ls"},
		Short:   "List the hosted secrets you can use, by name, never by value",
		Long: `List the hosted secrets you can use, across every org you belong to,
named <project>/<env>/<NAME>.

Each row shows the org, the store (hosted, or self-run for a platform
project's own store), whether the environment is protected, and whether the
secret is orphaned: kept in the store for an environment that was deleted,
named <org>/(orphaned env <id>)/<NAME>. --metadata adds the current version
and when it was last updated (one read per secret, so slower).

An environment that could not be listed is reported on stderr and the rest
are still printed. The command fails only when nothing could be listed.`,
		Example: `  reliant secret list
  reliant secret list --name cloudflare
  reliant secret list --project shop --env prod --metadata
  reliant secret list --json`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			client, err := secretListClient(cmd.Context(), cmd)
			if err != nil {
				return err
			}
			return runSecretList(cmd.Context(), client, f, cmd.OutOrStdout(), cmd.ErrOrStderr())
		},
	}
	cmd.Flags().StringVar(&f.name, "name", "", "only secrets whose name contains this (case-insensitive)")
	cmd.Flags().StringVar(&f.project, "project", "", "only this forge project (its forge.yaml name)")
	cmd.Flags().StringVar(&f.env, "env", "", "only this environment: a name, <project>/<env>, or an environment id")
	cmd.Flags().StringVar(&f.org, "org", "", "only this org (an org id); default every org you belong to")
	cmd.Flags().BoolVar(&f.metadata, "metadata", false, "also show each secret's current version and last update")
	cmd.Flags().BoolVar(&f.json, "json", false, "print the listing as JSON")
	return cmd
}

// secretListDocument is `reliant secret list --json`: a stable shape, one
// object per secret with its ref, and the environments that failed.
type secretListDocument struct {
	Secrets []secretListEntry         `json:"secrets"`
	Errors  []tools.UsableSecretError `json:"errors"`
}

type secretListEntry struct {
	Ref string `json:"ref"`
	tools.UsableSecret
}

func runSecretList(ctx context.Context, client secretlisting.Client, f secretListFlags, out, errOut io.Writer) error {
	listing, err := secretlisting.List(ctx, client, "", tools.SecretFilter{
		OrgID: f.org, Project: f.project, Environment: f.env, NameContains: f.name, IncludeMetadata: f.metadata,
	})
	if err != nil {
		return fmt.Errorf("listing secrets: %w", secretlisting.Explain(err))
	}
	tools.SortSecrets(listing.Secrets)
	for _, e := range listing.Errors {
		fmt.Fprintf(errOut, "warning: could not list %s: %s\n", e.Where(), e.Message)
	}
	if f.json {
		doc := secretListDocument{Secrets: make([]secretListEntry, 0, len(listing.Secrets)), Errors: listing.Errors}
		if doc.Errors == nil {
			doc.Errors = []tools.UsableSecretError{}
		}
		for _, s := range listing.Secrets {
			doc.Secrets = append(doc.Secrets, secretListEntry{Ref: s.Ref(), UsableSecret: s})
		}
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		if err := enc.Encode(doc); err != nil {
			return err
		}
	} else if err := printSecrets(out, listing.Secrets, f.metadata); err != nil {
		return err
	}
	if len(listing.Secrets) == 0 && len(listing.Errors) > 0 {
		return errors.New("no environment could be listed")
	}
	return nil
}

func printSecrets(out io.Writer, secrets []tools.UsableSecret, metadata bool) error {
	if len(secrets) == 0 {
		// The control plane answers a caller in no org with an empty list.
		_, err := fmt.Fprintln(out, "No usable secrets found (or you are not signed in as a member of an org that has any).")
		return err
	}
	w := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	header := "SECRET\tORG\tSTORE\tPROTECTED"
	if metadata {
		header += "\tVERSION\tUPDATED"
	}
	fmt.Fprintln(w, header+"\tNOTE")
	for _, s := range secrets {
		org := s.OrgName
		if org == "" {
			org = s.OrgID
		}
		row := fmt.Sprintf("%s\t%s\t%s\t%s", s.Ref(), org, s.Store, yesNo(s.Protected))
		if metadata {
			version, updated := "-", "-"
			if m := s.Metadata; m != nil {
				version = "not set"
				if m.IsSet {
					version = fmt.Sprintf("%d", m.CurrentVersion)
				}
				if m.UpdatedAt != nil && !m.UpdatedAt.IsZero() {
					updated = m.UpdatedAt.UTC().Format(time.RFC3339)
				}
			}
			row += "\t" + version + "\t" + updated
		}
		note := ""
		if s.Orphaned {
			note = "orphaned: its environment was deleted"
		}
		fmt.Fprintln(w, row+"\t"+note)
	}
	return w.Flush()
}

func yesNo(b bool) string {
	if b {
		return "yes"
	}
	return "no"
}
