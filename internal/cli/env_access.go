package cli

// `forge env access` — the bypass tokens and share links that pass an env's
// access gate (forge.Protection; deploy/protection), on the control plane
// that holds them.
//
// A TOKEN OR A LINK IS SHOWN ONCE, by the verb that made it, on stdout: the
// control plane keeps no plaintext to show again. forge registers it with
// deployredact the moment it arrives, and no other verb, error or document
// carries one.
//
// THE CONTROL PLANE DECIDES who may do what. Making one (share, token create,
// token rotate) is a person's act it refuses to every credential held by
// software, a host application's session included; listing and revoking are
// open to those too. forge adds no rule of its own and explains the refusal.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/reliant-labs/forge/internal/cli/cmdutil"
	"github.com/reliant-labs/forge/internal/cloud"
	"github.com/reliant-labs/forge/internal/deployredact"
)

const (
	procCreateBypassToken = "controlplane.v1.DeployService/CreateProtectionBypassToken"
	procRotateBypassToken = "controlplane.v1.DeployService/RotateProtectionBypassToken"
	procCreateShareLink   = "controlplane.v1.DeployService/CreateProtectionShareLink"
	procListBypassTokens  = "controlplane.v1.DeployService/ListProtectionBypassTokens"
	procRevokeBypassToken = "controlplane.v1.DeployService/RevokeProtectionBypassToken"

	// accessSchema names every `forge env access --json` document.
	accessSchema = "forge.env.access/v1"

	// accessTokenHeader is the request header a bypass token is sent in.
	accessTokenHeader = "X-Reliant-Protection-Bypass"
	// accessLinkParam is the query parameter a share link carries it in.
	accessLinkParam = "__reliant_bypass"

	// reasonAccessPersonRequired is the control plane's reason for refusing
	// software a new token or link.
	reasonAccessPersonRequired = "protection_person_login_required"

	// accessTokenDefaultFor is how long a token lives unless --for says
	// otherwise. The control plane's own default is no end, which forge sends
	// only for an explicit --for never.
	accessTokenDefaultFor = "90d"
	accessForNever        = "never"
)

// wireBypassToken is controlplane.v1.ProtectionBypassToken, a token's or a
// link's record; it never carries the secret.
type wireBypassToken struct {
	ID              string `json:"id"`
	Kind            string `json:"kind"`
	Name            string `json:"name"`
	DisplayPrefix   string `json:"displayPrefix"`
	CreatedByUserID string `json:"createdByUserId"`
	CreatedAt       string `json:"createdAt"`
	ExpiresAt       string `json:"expiresAt"`
	LastUsedAt      string `json:"lastUsedAt"`
	RevokedAt       string `json:"revokedAt"`
}

// accessCredential is one token or link in a --json document.
type accessCredential struct {
	ID string `json:"id"`
	// Kind is "token" or "share_link".
	Kind string `json:"kind"`
	Name string `json:"name"`
	// Prefix is its first characters, enough to tell it from another.
	Prefix    string `json:"prefix"`
	CreatedBy string `json:"created_by,omitempty"`
	CreatedAt string `json:"created_at,omitempty"`
	// NeverExpires is true exactly when ExpiresAt is absent.
	NeverExpires bool   `json:"never_expires"`
	ExpiresAt    string `json:"expires_at,omitempty"`
	LastUsedAt   string `json:"last_used_at,omitempty"`
	RevokedAt    string `json:"revoked_at,omitempty"`
}

// accessDocument is the --json document of the verbs that act on one token or
// link. Secret and URL are set only by the verb that made it.
type accessDocument struct {
	Schema     string           `json:"schema"`
	Env        string           `json:"env"`
	Credential accessCredential `json:"credential"`
	// Secret is a new token's plaintext (token create, token rotate).
	Secret string `json:"secret,omitempty"`
	// URL is a new link (share).
	URL string `json:"url,omitempty"`
	// Previous is the token a rotation replaced.
	Previous *accessCredential `json:"previous,omitempty"`
}

// accessListDocument is `forge env access list --json`.
type accessListDocument struct {
	Schema      string             `json:"schema"`
	Env         string             `json:"env"`
	Credentials []accessCredential `json:"credentials"`
}

func (w wireBypassToken) credential() accessCredential {
	return accessCredential{
		ID: w.ID, Kind: w.Kind, Name: w.Name, Prefix: w.DisplayPrefix, CreatedBy: w.CreatedByUserID, CreatedAt: w.CreatedAt,
		NeverExpires: w.ExpiresAt == "", ExpiresAt: w.ExpiresAt, LastUsedAt: w.LastUsedAt, RevokedAt: w.RevokedAt,
	}
}

// noun is what a person calls the credential.
func (c accessCredential) noun() string {
	if c.Kind == "share_link" {
		return "share link"
	}
	return "token"
}

// label is the name as safe terminal text: another member chose it.
func (c accessCredential) label() string { return sanitizeConnectHint(c.Name) }

func (c accessCredential) ends() string {
	if c.NeverExpires {
		return "NO END"
	}
	return wireTime(c.ExpiresAt)
}

func newEnvAccessCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "access",
		Short: "Bypass tokens and share links for an environment behind an access gate",
		Long: `Tokens and links that pass the access gate of a hosted environment
(forge.Protection in its KCL; load the deploy/protection skill). They work on a
gate whose modes include bypass_token, on that environment's hosts only, and
on all of them: a link starts at one page but is not limited to it.

  share        <env> <url>          a link for someone without an account (24h, at most 7 days)
  token create <env> --name "..."   a token for CI, tests or a webhook (90 days)
  token rotate <env> <id>           replace a token; the old one works on for a grace window
  list         <env> [--all]        what exists, who made it, when it ends (never the token)
  revoke       <env> <id>           end a token or link at once

A token or link is printed once, by the command that makes it. Making one is a
person's act: run it signed in with ` + "`forge login`" + `. The control plane refuses it to
software, including the sign-in a host application such as Reliant gives forge.
Listing and revoking work there too.`,
	}
	token := &cobra.Command{Use: "token", Short: "Create or replace a bypass token"}
	token.AddCommand(newEnvAccessTokenCreateCmd(), newEnvAccessTokenRotateCmd())
	cmd.AddCommand(newEnvAccessShareCmd(), cmdutil.StrictGroup(token), newEnvAccessListCmd(), newEnvAccessRevokeCmd())
	return cmdutil.StrictGroup(cmd)
}

func newEnvAccessShareCmd() *cobra.Command {
	var lifetime time.Duration
	var name string
	var jsonOut bool
	cmd := &cobra.Command{
		Use:          "share <env> <url>",
		Short:        "Make a link that lets anyone who has it past the access gate for a while",
		Args:         cobra.ExactArgs(2),
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			env, page := args[0], args[1]
			req := map[string]any{"url": page}
			retry := []string{"share", env, page}
			if cmd.Flags().Changed("for") {
				ttl, err := accessSeconds("--for", lifetime)
				if err != nil {
					return err
				}
				req["ttl"] = ttl
				retry = append(retry, "--for", lifetime.String())
			}
			if name != "" {
				req["name"] = name
				retry = append(retry, "--name", name)
			}
			var resp struct {
				URL  string          `json:"url"`
				Link wireBypassToken `json:"link"`
			}
			if err := callAccess(cmd.Context(), env, "", procCreateShareLink, "make a share link for "+env, retry, req, &resp); err != nil {
				return err
			}
			deployredact.Secret(resp.URL)
			if u, err := url.Parse(resp.URL); err == nil {
				deployredact.Secret(u.Query().Get(accessLinkParam))
			}
			link := resp.Link.credential()
			return showAccessSecret(cmd.OutOrStdout(), jsonOut, accessDocument{Schema: accessSchema, Env: env, Credential: link, URL: resp.URL},
				fmt.Sprintf("%s\n\nAnyone with this link can open this page and everything else behind the access gate of %s until %s. It is shown only once.\nEnd it sooner: %s env access revoke %s %s\n",
					resp.URL, env, link.ends(), Name(), env, link.ID))
		},
	}
	obsDurationVar(cmd.Flags(), &lifetime, "for", 0, "How long the link works, e.g. 48h or 3d; at most 7 days (default 24h)")
	cmd.Flags().StringVar(&name, "name", "", "What the link is for, shown in the list")
	cmd.Flags().BoolVar(&jsonOut, "json", false, "Print one machine-readable document ("+accessSchema+"), the link included")
	return cmd
}

func newEnvAccessTokenCreateCmd() *cobra.Command {
	var lifetime, name string
	var jsonOut bool
	cmd := &cobra.Command{
		Use:   "create <env> --name <name>",
		Short: "Make a bypass token for CI, tests or a webhook",
		Long: `Make a token that passes the environment's access gate, and print it once. Send it
as the ` + accessTokenHeader + ` header.

It ends after 90 days unless --for says otherwise. --for never makes one without
an end: it keeps working after the person who made it loses their access, until
somebody revokes it.`,
		Args:         cobra.ExactArgs(1),
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			env := args[0]
			if strings.TrimSpace(name) == "" {
				return exitCodeError{code: exitWrong, msg: "forge env access token create needs --name \"<what the token is for>\": the list shows it"}
			}
			req := map[string]any{"name": name}
			if lifetime != accessForNever {
				d, err := parseObsDuration(lifetime)
				if err != nil {
					return exitCodeError{code: exitWrong, msg: fmt.Sprintf("--for: %v, or %q for a token without an end", err, accessForNever)}
				}
				if req["ttl"], err = accessSeconds("--for", d); err != nil {
					return err
				}
			}
			var resp struct {
				Token  wireBypassToken `json:"token"`
				Secret string          `json:"secret"`
			}
			retry := []string{"token", "create", env, "--name", name, "--for", lifetime}
			if err := callAccess(cmd.Context(), env, "", procCreateBypassToken, "make a bypass token for "+env, retry, req, &resp); err != nil {
				return err
			}
			deployredact.Secret(resp.Secret)
			tok := resp.Token.credential()
			return showAccessSecret(cmd.OutOrStdout(), jsonOut, accessDocument{Schema: accessSchema, Env: env, Credential: tok, Secret: resp.Secret},
				fmt.Sprintf("%s\n\nThis token is shown only once. Send it as the header %s.\n%s", resp.Secret, accessTokenHeader, accessTokenEnd(env, tok)))
		},
	}
	cmd.Flags().StringVar(&name, "name", "", "What the token is for, shown in the list (required)")
	cmd.Flags().StringVar(&lifetime, "for", accessTokenDefaultFor, "How long the token works, e.g. 30d or 12h, at most 365 days; \"never\" for no end")
	cmd.Flags().BoolVar(&jsonOut, "json", false, "Print one machine-readable document ("+accessSchema+"), the token included")
	return cmd
}

func newEnvAccessTokenRotateCmd() *cobra.Command {
	var grace time.Duration
	var jsonOut bool
	cmd := &cobra.Command{
		Use:   "rotate <env> <id>",
		Short: "Replace a bypass token; the old one works on for a grace window",
		Long: `Make a replacement with the same name and lifetime, and print it once. The old
token keeps working for the grace window, so what uses it can be updated first.
A token without an end is replaced by one without an end.`,
		Args:         cobra.ExactArgs(2),
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			env, id := args[0], args[1]
			req := map[string]any{"id": id}
			retry := []string{"token", "rotate", env, id}
			if cmd.Flags().Changed("grace") {
				window, err := accessSeconds("--grace", grace)
				if err != nil {
					return err
				}
				req["grace"] = window
				retry = append(retry, "--grace", grace.String())
			}
			var resp struct {
				Token    wireBypassToken `json:"token"`
				Secret   string          `json:"secret"`
				Previous wireBypassToken `json:"previous"`
			}
			if err := callAccess(cmd.Context(), env, "", procRotateBypassToken, "replace a bypass token of "+env, retry, req, &resp); err != nil {
				return err
			}
			deployredact.Secret(resp.Secret)
			tok, old := resp.Token.credential(), resp.Previous.credential()
			return showAccessSecret(cmd.OutOrStdout(), jsonOut,
				accessDocument{Schema: accessSchema, Env: env, Credential: tok, Secret: resp.Secret, Previous: &old},
				fmt.Sprintf("%s\n\nThis token is shown only once. Send it as the header %s.\n%sThe old token (%s) works until %s.\n",
					resp.Secret, accessTokenHeader, accessTokenEnd(env, tok), old.Prefix, old.ends()))
		},
	}
	obsDurationVar(cmd.Flags(), &grace, "grace", 0, "How long the old token keeps working, e.g. 1h or 3d; at most 7 days (default 24h)")
	cmd.Flags().BoolVar(&jsonOut, "json", false, "Print one machine-readable document ("+accessSchema+"), the new token included")
	return cmd
}

func newEnvAccessListCmd() *cobra.Command {
	var all, jsonOut bool
	var token string
	cmd := &cobra.Command{
		Use:          "list <env>",
		Short:        "List an environment's bypass tokens and share links (never the tokens themselves)",
		Args:         cobra.ExactArgs(1),
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			env := args[0]
			req := map[string]any{}
			if all {
				req["includeInactive"] = true
			}
			var resp struct {
				Tokens []wireBypassToken `json:"tokens"`
			}
			if err := callAccess(cmd.Context(), env, token, procListBypassTokens, "list the bypass tokens of "+env, nil, req, &resp); err != nil {
				return err
			}
			doc := accessListDocument{Schema: accessSchema, Env: env, Credentials: []accessCredential{}}
			for _, w := range resp.Tokens {
				doc.Credentials = append(doc.Credentials, w.credential())
			}
			if jsonOut {
				return writeJSONDocument(cmd.OutOrStdout(), doc)
			}
			return writeAccessList(cmd.OutOrStdout(), doc, all, time.Now())
		},
	}
	cmd.Flags().BoolVar(&all, "all", false, "Include revoked and expired ones")
	cmd.Flags().BoolVar(&jsonOut, "json", false, "Print one machine-readable document ("+accessSchema+")")
	cmd.Flags().StringVar(&token, "token", "", "Credential to use, ahead of the env var and the credentials file")
	return cmd
}

func newEnvAccessRevokeCmd() *cobra.Command {
	var jsonOut bool
	var token string
	cmd := &cobra.Command{
		Use:          "revoke <env> <id>",
		Short:        "End a bypass token or share link at once",
		Args:         cobra.ExactArgs(2),
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			env, id := args[0], args[1]
			var resp struct {
				Token wireBypassToken `json:"token"`
			}
			if err := callAccess(cmd.Context(), env, token, procRevokeBypassToken, "revoke "+id+" on "+env, nil, map[string]any{"id": id}, &resp); err != nil {
				return err
			}
			gone := resp.Token.credential()
			if jsonOut {
				return writeJSONDocument(cmd.OutOrStdout(), accessDocument{Schema: accessSchema, Env: env, Credential: gone})
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Revoked the %s %q (%s) on %s. Every new request with it is refused, also from browsers it had already let in. "+
				"What a browser has loaded stays there, and a connection that is already open lasts until it closes.\n",
				gone.noun(), gone.label(), gone.Prefix, env)
			return nil
		},
	}
	cmd.Flags().BoolVar(&jsonOut, "json", false, "Print one machine-readable document ("+accessSchema+")")
	cmd.Flags().StringVar(&token, "token", "", "Credential to use, ahead of the env var and the credentials file")
	return cmd
}

// callAccess calls one of the access rpcs for env. retry is the command after
// `env access` for a person to run when the control plane refuses it to this
// credential; nil for a verb software may run.
func callAccess(ctx context.Context, env, flagToken, proc, what string, retry []string, req map[string]any, out any) error {
	t, err := resolveLifecycleTarget(ctx, env, "access", flagToken, "")
	if err != nil {
		return err
	}
	req["environmentId"] = t.EnvironmentID
	err = t.Client.Call(ctx, proc, req, out)
	switch {
	case err == nil:
		return nil
	case rpcUnserved(err):
		return exitCodeError{code: exitWrong, msg: fmt.Sprintf("%s has no bypass tokens or share links: it is an older control plane, or has them turned off", t.Endpoint)}
	case retry != nil && accessNeedsPerson(err):
		return accessPersonRefusal(what, err, retry)
	}
	return freezeCallError(what, err)
}

// accessNeedsPerson reports a refusal of the credential's kind rather than of
// the person's rights. The control plane's reason decides; its message only
// where it sends none, as an older one does.
func accessNeedsPerson(err error) bool {
	if reason := hostedErrorReason(err); reason != "" {
		return reason == reasonAccessPersonRequired
	}
	return hostedErrorHasCode(err, cloud.CodePermissionDenied) && strings.Contains(appCallMessage(err), "is a person's act")
}

// accessPersonRefusal names the way through: the person's own `forge login`,
// which a host application's forge never uses, so the command runs elsewhere.
func accessPersonRefusal(what string, err error, retry []string) error {
	words := make([]string, len(retry))
	for i, w := range retry {
		words[i] = shellWord(w)
	}
	unset := ""
	if os.Getenv(cloud.DefaultTokenEnv) != "" {
		unset = " and " + cloud.DefaultTokenEnv + " unset"
	}
	return exitCodeError{code: exitNeedsHuman, msg: fmt.Sprintf("%s: %s\n"+
		"fix: a person runs it with standalone forge (https://github.com/reliant-labs/forge), in their own terminal%s, from this project's directory:\n"+
		"  forge login\n"+
		"  forge env access %s\n"+
		"If agents work on the same computer, sign out again afterwards: forge logout", what, appCallMessage(err), unset, strings.Join(words, " "))}
}

// accessSeconds is d as the wire's duration. Under a second is refused here:
// the control plane reads a zero lifetime as no end.
func accessSeconds(flag string, d time.Duration) (string, error) {
	if d < time.Second {
		return "", exitCodeError{code: exitWrong, msg: fmt.Sprintf("%s must be at least a second, not %s", flag, d)}
	}
	return fmt.Sprintf("%ds", int64(d/time.Second)), nil
}

// accessTokenEnd says when a new token ends, and what having no end means.
func accessTokenEnd(env string, tok accessCredential) string {
	revoke := fmt.Sprintf("%s env access revoke %s %s", Name(), env, tok.ID)
	if tok.NeverExpires {
		return fmt.Sprintf("It has NO END: it keeps working after you lose your own access, until somebody revokes it: %s\n", revoke)
	}
	return fmt.Sprintf("It ends %s. End it sooner: %s\n", tok.ends(), revoke)
}

// showAccessSecret prints a new token or link, the one time it can be. When
// that fails nobody has it, so the error names the record to revoke, never
// the secret.
func showAccessSecret(out io.Writer, jsonOut bool, doc accessDocument, text string) error {
	var err error
	if jsonOut {
		err = writeJSONDocument(out, doc)
	} else {
		_, err = io.WriteString(out, text)
	}
	if err != nil {
		return errors.Join(fmt.Errorf("the %s was made but could not be printed, and it cannot be shown again\nfix: `%s env access revoke %s %s`, then make another",
			doc.Credential.noun(), Name(), doc.Env, doc.Credential.ID), err)
	}
	return nil
}

func writeAccessList(out io.Writer, doc accessListDocument, all bool, now time.Time) error {
	if len(doc.Credentials) == 0 {
		if all {
			fmt.Fprintf(out, "%s has never had a bypass token or share link.\n", doc.Env)
		} else {
			fmt.Fprintf(out, "%s has no live bypass token or share link (--all lists ended ones).\n", doc.Env)
		}
		return nil
	}
	tw := tabwriter.NewWriter(out, 0, 0, 3, ' ', 0)
	fmt.Fprintln(tw, "ID\tKIND\tNAME\tSTARTS WITH\tCREATED BY\tENDS\tLAST USED")
	endless := 0
	for _, c := range doc.Credentials {
		ends := c.ends()
		expires, perr := time.Parse(time.RFC3339Nano, c.ExpiresAt)
		switch {
		case c.RevokedAt != "":
			ends = "revoked " + wireTime(c.RevokedAt)
		case perr == nil && !expires.After(now):
			ends = "ended " + ends
		case c.NeverExpires:
			endless++
		}
		used := "never"
		if c.LastUsedAt != "" {
			used = wireTime(c.LastUsedAt)
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\n", c.ID, c.noun(), dashIfEmpty(c.label()), c.Prefix, dashIfEmpty(c.CreatedBy), ends, used)
	}
	if err := tw.Flush(); err != nil {
		return err
	}
	if endless > 0 {
		fmt.Fprintf(out, "\n%d with NO END: each works until somebody revokes it, also after its creator loses access.\n", endless)
	}
	return nil
}
