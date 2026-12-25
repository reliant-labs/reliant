// Copyright (c) 2025 Reliant Labs
package linearaccess

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/reliant-labs/forge/pkg/observe"

	"github.com/reliant-labs/reliant/internal/connections"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/integrations/accessrefresh"
	"github.com/reliant-labs/reliant/internal/netguard"
)

const (
	// DefaultAPIBaseURL is Linear's API; GraphQL is at /graphql.
	DefaultAPIBaseURL = "https://api.linear.app"

	// perPage is the most teams Linear returns in one page.
	perPage = 250
	// maxPages bounds one connection's listing: 10,000 teams. A listing
	// longer than this is an error, never a silently partial set.
	maxPages = 40
	// maxBody bounds one response.
	maxBody = 8 << 20

	userAgent = "reliant-trigger-access"

	// teamsQuery lists the teams the token's user can access, with the
	// workspace the token is for. Linear's `teams`: "all teams whose issues
	// the user can access: public teams and private teams the user is a
	// member of".
	teamsQuery = `query ReliantTeamAccess($first: Int!, $after: String) {
  organization { id }
  teams(first: $first, after: $after) {
    nodes { id key name }
    pageInfo { hasNextPage endCursor }
  }
}`
)

// Options configure a Refresher.
type Options struct {
	// APIBaseURL overrides Linear's API (tests). Empty is DefaultAPIBaseURL.
	APIBaseURL string
	// HTTPClient performs the calls. nil is an SSRF-guarded client with a
	// 30s timeout.
	HTTPClient *http.Client
	Logger     *slog.Logger
}

// Refresher re-reads users' Linear access. The schedule, leases, what a
// success or a failure does to the grants, and pruning are accessrefresh's
// (Refresh, RefreshDue, Run); this type reads Linear for it.
type Refresher struct {
	*accessrefresh.Refresher

	conns  Connections
	tokens Tokens
	base   string
	client *http.Client
	logger *slog.Logger
}

// New builds a Refresher.
func New(grants accessrefresh.Grants, refreshes accessrefresh.Refreshes, conns Connections, tokens Tokens, opts Options) *Refresher {
	base := strings.TrimSuffix(strings.TrimSpace(opts.APIBaseURL), "/")
	if base == "" {
		base = DefaultAPIBaseURL
	}
	client := opts.HTTPClient
	if client == nil {
		client = observe.NewHTTPClient(observe.HTTPClientOptions{Timeout: 30 * time.Second, Base: netguard.New().Transport()})
	}
	logger := opts.Logger
	if logger == nil {
		logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	r := &Refresher{conns: conns, tokens: tokens, base: base, client: client, logger: logger}
	r.Refresher = accessrefresh.New(accessrefresh.Config{
		IntegrationID: IntegrationID,
		Label:         "Linear",
		Package:       "linearaccess",
		Source:        source{r},
		Grants:        grants,
		Refreshes:     refreshes,
		Logger:        opts.Logger,
	})
	return r
}

// source is the Refresher as accessrefresh reads it.
type source struct{ r *Refresher }

var _ accessrefresh.Source = source{}

func (s source) Read(ctx context.Context, userID string) ([]core.IntegrationAccessGrant, string, error) {
	return s.r.read(ctx, userID)
}

func (source) IsPermanent(err error) bool { return IsPermanent(err) }

// errDead marks one connection that contributes nothing: it needs
// reconnecting, or Linear rejected its token. It never leaves read.
var errDead = errors.New("linearaccess: connection is dead")

// read lists the teams every one of userID's active Linear connections can
// see. The subject id is always "": a person's Linear id differs per
// workspace, and the grants are one set per user.
func (r *Refresher) read(ctx context.Context, userID string) ([]core.IntegrationAccessGrant, string, error) {
	conns, err := r.conns.ListConnections(ctx, userID, IntegrationID)
	if err != nil {
		return nil, "", fmt.Errorf("linearaccess: list Linear connections: %w", err)
	}
	var (
		grants  []core.IntegrationAccessGrant
		seen    = map[[2]string]bool{}
		counted int
		alive   int
	)
	for _, c := range conns {
		account := routableAccount(c)
		if account == "" {
			continue
		}
		counted++
		if c.Status != core.ConnectionStatusActive {
			continue
		}
		teams, err := r.readConnection(ctx, userID, c, account)
		if errors.Is(err, errDead) {
			r.logger.InfoContext(ctx, "a Linear connection contributes no team access", "user_id", userID, "connection_id", c.ID, "reason", err)
			continue
		}
		if err != nil {
			// One connection's listing could not be completed: the whole
			// set is unknown, so the last snapshot stands.
			return nil, "", err
		}
		alive++
		for _, g := range teams {
			k := [2]string{g.AccountKey, g.ResourceKey}
			if !seen[k] {
				seen[k] = true
				grants = append(grants, g)
			}
		}
	}
	switch {
	case counted == 0:
		return nil, "", fmt.Errorf("%w: connect Linear in Settings", ErrNotConnected)
	case alive == 0:
		return nil, "", fmt.Errorf("%w: reconnect Linear in Settings", ErrNeedsReconnect)
	}
	return grants, "", nil
}

// routableAccount is the workspace a connection can route events of, "" for
// one that can route none: a grants-mode connection (never opened unaudited,
// never routes inbound events), one that is not OAuth (Linear's webhook comes
// only with its OAuth app), and one with no recorded workspace.
func routableAccount(c *core.Connection) string {
	if c == nil || c.IntegrationID != IntegrationID || c.AuthKind != core.ConnectionAuthOAuth2 ||
		c.AccessMode == core.ConnectionAccessGrants || c.ExternalAccountID == nil {
		return ""
	}
	return strings.TrimSpace(*c.ExternalAccountID)
}

// readConnection pages through the teams one connection can see. It returns
// an error wrapping errDead when the connection contributes nothing, any
// other error when its listing could not be completed.
func (r *Refresher) readConnection(ctx context.Context, userID string, c *core.Connection, account string) ([]core.IntegrationAccessGrant, error) {
	secret, err := r.tokens.Token(ctx, userID, c.ID)
	if err != nil {
		switch connections.CodeOf(err) {
		case connections.CodeNeedsReauth:
			return nil, fmt.Errorf("%w: it needs reconnecting", errDead)
		case connections.CodeFailedPrecondition, connections.CodeNotFound:
			// Deleted since it was listed, or no longer usable here.
			return nil, fmt.Errorf("%w: its token cannot be opened", errDead)
		}
		return nil, fmt.Errorf("linearaccess: Linear connection token: %w", err)
	}
	var token string
	_ = secret.Use(func(b []byte) error { token = string(b); return nil })
	if token == "" {
		return nil, fmt.Errorf("%w: empty token", errDead)
	}

	var grants []core.IntegrationAccessGrant
	var after *string
	for page := 0; ; page++ {
		if page == maxPages {
			return nil, fmt.Errorf("linearaccess: more than %d pages of teams", maxPages)
		}
		resp, err := r.query(ctx, token, after)
		if err != nil {
			return nil, err
		}
		org := ""
		if resp.Organization != nil {
			org = resp.Organization.ID
		}
		if org != account {
			// The token is not for the workspace the connection records:
			// nothing it lists can be trusted to belong to that workspace.
			return nil, fmt.Errorf("%w: the token is for another workspace", errDead)
		}
		if resp.Teams == nil {
			return nil, errors.New("linearaccess: Linear returned no teams")
		}
		for _, t := range resp.Teams.Nodes {
			if t.ID == "" {
				continue
			}
			label := t.Key
			if label == "" {
				label = t.Name
			}
			grants = append(grants, core.IntegrationAccessGrant{AccountKey: account, ResourceKey: t.ID, ResourceLabel: label})
		}
		info := resp.Teams.PageInfo
		if !info.HasNextPage {
			return grants, nil
		}
		if info.EndCursor == "" || (after != nil && *after == info.EndCursor) {
			return nil, errors.New("linearaccess: Linear's next page has no new cursor")
		}
		next := info.EndCursor
		after = &next
	}
}

type teamsData struct {
	Organization *struct {
		ID string `json:"id"`
	} `json:"organization"`
	Teams *struct {
		Nodes []struct {
			ID   string `json:"id"`
			Key  string `json:"key"`
			Name string `json:"name"`
		} `json:"nodes"`
		PageInfo struct {
			HasNextPage bool   `json:"hasNextPage"`
			EndCursor   string `json:"endCursor"`
		} `json:"pageInfo"`
	} `json:"teams"`
}

type gqlError struct {
	Message    string `json:"message"`
	Extensions struct {
		Code string `json:"code"`
	} `json:"extensions"`
}

// query performs one teams page. Errors never carry the token.
func (r *Refresher) query(ctx context.Context, token string, after *string) (*teamsData, error) {
	body, err := json.Marshal(map[string]any{
		"query":     teamsQuery,
		"variables": map[string]any{"first": perPage, "after": after},
	})
	if err != nil {
		return nil, fmt.Errorf("linearaccess: encode query: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, r.base+"/graphql", bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("linearaccess: build request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", userAgent)
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := r.client.Do(req)
	if err != nil {
		// A transport error can quote the URL, never the header.
		return nil, fmt.Errorf("linearaccess: POST /graphql: %w", err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
	if err != nil {
		return nil, fmt.Errorf("linearaccess: read /graphql: %w", err)
	}
	if len(raw) > maxBody {
		return nil, fmt.Errorf("linearaccess: /graphql response exceeds %d bytes", maxBody)
	}
	var out struct {
		Data   *teamsData `json:"data"`
		Errors []gqlError `json:"errors"`
	}
	decodeErr := json.Unmarshal(raw, &out)
	// Linear reports a refused token as AUTHENTICATION_ERROR at any status.
	for _, e := range out.Errors {
		if e.Extensions.Code == "AUTHENTICATION_ERROR" {
			return nil, fmt.Errorf("%w: Linear rejected the token", errDead)
		}
	}
	switch {
	case resp.StatusCode == http.StatusUnauthorized:
		return nil, fmt.Errorf("%w: Linear rejected the token", errDead)
	case resp.StatusCode < 200 || resp.StatusCode > 299:
		return nil, fmt.Errorf("linearaccess: Linear answered /graphql with %d", resp.StatusCode)
	case decodeErr != nil:
		return nil, fmt.Errorf("linearaccess: decode /graphql: %w", decodeErr)
	case len(out.Errors) != 0:
		// A GraphQL error at 200 is a listing that did not complete.
		code := out.Errors[0].Extensions.Code
		if code == "" {
			code = "unknown"
		}
		return nil, fmt.Errorf("linearaccess: Linear answered with a GraphQL error (%s)", code)
	case out.Data == nil:
		return nil, errors.New("linearaccess: Linear returned no data")
	}
	return out.Data, nil
}
