// Copyright (c) 2025 Reliant Labs

package connections

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/integrations/tmpl"
	"github.com/reliant-labs/reliant/internal/mcp/serverclient"
)

// mcpProbeTimeout bounds the identity probe's tool call.
const mcpProbeTimeout = 30 * time.Second

// hasMCPProbe reports whether the integration identifies its accounts by
// calling an MCP tool (IdentityProbe.mcp_tool, design §7.6).
func (p *Provider) hasMCPProbe() bool { return p.spec.GetProbe().GetMcpTool() != "" }

// identifyMCP calls the probe's no-argument MCP tool with a fresh access
// token, through serverclient, and reads the account from its result with the
// probe's expressions, exactly as an HTTP probe reads its response body:
// `response` is the tool's structured content when it returned any, else its
// text parsed as JSON, else the text itself; `connection.params` are the
// connection's params.
func (p *Provider) identifyMCP(ctx context.Context, params map[string]string, accessToken string) (Identity, error) {
	probe := p.spec.GetProbe()
	if probe.GetMcpTool() == "" || p.mcp == nil {
		return Identity{}, &probeError{class: "no_probe"}
	}
	hosts, err := p.hosts(params)
	if err != nil {
		return Identity{}, &probeError{class: "unreachable"}
	}
	endpoint, err := p.mcpURL(params)
	if err != nil {
		return Identity{}, &probeError{class: "unreachable"}
	}
	ep := serverclient.Endpoint{
		URL: endpoint, Timeout: mcpProbeTimeout,
		MaxResponseBytes: maxProviderResponse, ClientName: serverclient.DefaultClientName,
	}
	res, err := p.mcp.mcp.Call(ctx, ep, bearerAuthorizer{token: accessToken, hosts: hosts}, serverclient.CallRequest{
		Tool: probe.GetMcpTool(), Arguments: map[string]any{},
	})
	if err != nil {
		var serr *serverclient.Error
		if errors.As(err, &serr) && (serr.Status == http.StatusUnauthorized || serr.Status == http.StatusForbidden) {
			return Identity{}, &probeError{class: "unauthorized"}
		}
		return Identity{}, &probeError{class: "unreachable"}
	}
	if res.IsError {
		return Identity{}, &probeError{class: "unauthorized"}
	}
	var response any = res.Text
	if res.Structured != nil {
		response = res.Structured
	} else {
		var parsed any
		if json.Unmarshal([]byte(strings.TrimSpace(res.Text)), &parsed) == nil {
			response = parsed
		}
	}
	// connection.params is there too: a server whose url names the
	// account (Cogny's workspace) may identify it by that param.
	cp := make(map[string]any, len(params))
	for k, v := range params {
		cp[k] = v
	}
	return probeIdentity(probe, map[string]any{"response": response, "connection": map[string]any{"params": cp}})
}

// probeIdentity evaluates a probe's ok, external_id, label and sender_id
// expressions over vars.
func probeIdentity(probe *reliantv1.IdentityProbe, vars map[string]any) (Identity, error) {
	if expr := probe.GetOk(); expr != "" {
		ok, err := tmpl.EvalExpr(expr, vars)
		if err != nil || ok != true {
			return Identity{}, &probeError{class: "unauthorized"}
		}
	}
	id, err := tmpl.EvalExpr(probe.GetExternalId(), vars)
	if err != nil {
		return Identity{}, &probeError{class: "unreachable"}
	}
	who := Identity{ExternalAccountID: identityString(id)}
	if who.ExternalAccountID == "" {
		return Identity{}, &probeError{class: "unreachable"}
	}
	if expr := probe.GetLabel(); expr != "" {
		if label, err := tmpl.EvalExpr(expr, vars); err == nil {
			who.AccountLabel = identityString(label)
		}
	}
	if expr := probe.GetSenderId(); expr != "" {
		if sender, err := tmpl.EvalExpr(expr, vars); err == nil {
			who.SenderID = identityString(sender)
		}
	}
	return who, nil
}

// bearerAuthorizer writes an access token into a request bound for one of
// the connection's hosts, and refuses any other host.
type bearerAuthorizer struct {
	token string
	hosts map[string]bool
}

func (a bearerAuthorizer) Apply(r *http.Request) error {
	if a.hosts != nil && !a.hosts[strings.ToLower(r.URL.Host)] {
		return errors.New("connections: the credential may not be sent to " + r.URL.Hostname())
	}
	r.Header.Set("Authorization", "Bearer "+a.token)
	return nil
}
