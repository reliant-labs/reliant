// Copyright (c) 2026 Reliant Labs

package mcpserver

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	forgecli "github.com/reliant-labs/forge/cli"

	"github.com/reliant-labs/reliant/internal/integrations/httpaction"
	"github.com/reliant-labs/reliant/internal/integrations/reliantcloud"
)

// ForgeReader runs one read tool of the Reliant Cloud connector for a person
// signed in to Reliant itself, in this process: forge's own hosted tools
// (forgecli.AddHostedTools), as ForgeHTTPDeps serves them to an outside
// application, without the MCP client, OAuth and consent an application needs.
//
// WHO CALLS THE CONTROL PLANE. The credential is the reliant_cloud
// integration's delegated one (reliantcloud.Broker), the one an agent's
// Reliant Cloud reads use: a short-lived token minted for the person in one
// organization, asking for the broker's read scopes
// (reliantcloud.BrokerScopes), clipped by the control plane to what they hold
// there, and sent to that control plane alone. It can write nothing,
// whichever tool is run with it.
type ForgeReader struct {
	credentials ForgeCredentials
}

// ForgeCredentials mints a person's Reliant Cloud read credential in an
// organization ("" is their default one). *reliantcloud.Broker satisfies it.
type ForgeCredentials interface {
	OrgCredential(ctx context.Context, ownerUserID, orgID string) (httpaction.Credential, error)
}

// ForgeRead is one call.
type ForgeRead struct {
	UserID string
	// OrgID is the organization the call may read; "" is the person's default.
	OrgID string
	Tool  string
	// Arguments are the tool's own (forge's input schema): project, env, ….
	Arguments map[string]any
}

// ForgeReadResult is the tool's answer: its text (the CLI's --json document),
// or, when IsError, why there is none.
type ForgeReadResult struct {
	Text    string
	IsError bool
}

// NewForgeReader builds a reader over credentials.
func NewForgeReader(credentials ForgeCredentials) *ForgeReader {
	return &ForgeReader{credentials: credentials}
}

// Read runs r. An error is a call that was never made: an unknown or a
// mutating tool, or no credential (httpaction.CredentialError, whose message
// says why). Whatever the control plane answered is a result.
func (f *ForgeReader) Read(ctx context.Context, r ForgeRead) (*ForgeReadResult, error) {
	info, ok := ForgeToolByName(r.Tool)
	if !ok || info.Mutating {
		return nil, fmt.Errorf("mcpserver: forge: %q is not a read tool of Reliant Cloud", r.Tool)
	}
	cred, err := f.credentials.OrgCredential(ctx, r.UserID, r.OrgID)
	if err != nil {
		return nil, err
	}
	target, ok := cred.(reliantcloud.ControlPlaneTarget)
	if !ok {
		return nil, errors.New("mcpserver: forge: the credential names no control plane")
	}
	org := cred.Params()[reliantcloud.OrgParam]

	srv := mcp.NewServer(&mcp.Implementation{Name: "reliant-forge", Version: serverVersion}, nil)
	client := *target.Client()
	client.Transport = credentialTransport{cred: cred, base: client.Transport}
	if err := mountForgeTools(srv, forgecli.AccountToolsOptions{
		ControlPlaneURL: strings.TrimRight(target.Origin().String(), "/"),
		HTTPClient:      &client,
		Tools:           []string{r.Tool},
		// The credential applies itself, to its own origin alone
		// (credentialTransport); its token is never handed out.
		Token: func(context.Context, *mcp.CallToolRequest) (string, error) { return delegatedToken, nil },
		Authorize: func(_ context.Context, tool forgecli.AccountToolInfo, t forgecli.AccountTarget) error {
			if tool.Mutating || !slices.Contains([]string{r.Tool}, tool.Name) {
				return fmt.Errorf("%s is not available here", tool.Name)
			}
			if org == "" || t.OrgID != org {
				return fmt.Errorf("%s belongs to another organization than this chat", t.Project)
			}
			return nil
		},
	}); err != nil {
		return nil, err
	}
	return callInProcess(ctx, srv, r)
}

// delegatedToken stands in forge's client for the credential the transport
// applies; it is never sent.
const delegatedToken = "delegated"

// credentialTransport authenticates every request with cred, which refuses
// any origin but its own.
type credentialTransport struct {
	cred httpaction.Credential
	base http.RoundTripper
}

func (t credentialTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	out := req.Clone(req.Context())
	out.Header.Del("Authorization")
	if err := t.cred.Apply(out); err != nil {
		return nil, err
	}
	base := t.base
	if base == nil {
		base = http.DefaultTransport
	}
	return base.RoundTrip(out)
}

// callInProcess calls r's tool on srv over in-memory transports.
func callInProcess(ctx context.Context, srv *mcp.Server, r ForgeRead) (*ForgeReadResult, error) {
	serverSide, clientSide := mcp.NewInMemoryTransports()
	ss, err := srv.Connect(ctx, serverSide, nil)
	if err != nil {
		return nil, fmt.Errorf("mcpserver: forge: %w", err)
	}
	defer func() { _ = ss.Close() }()
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "reliant", Version: serverVersion}, nil).Connect(ctx, clientSide, nil)
	if err != nil {
		return nil, fmt.Errorf("mcpserver: forge: %w", err)
	}
	defer func() { _ = cs.Close() }()
	res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: r.Tool, Arguments: r.Arguments})
	if err != nil {
		return nil, fmt.Errorf("mcpserver: forge: %w", err)
	}
	var text []string
	for _, c := range res.Content {
		if t, ok := c.(*mcp.TextContent); ok {
			text = append(text, t.Text)
		}
	}
	return &ForgeReadResult{Text: strings.Join(text, "\n"), IsError: res.IsError}, nil
}
