package accesstokenclient

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	fat "github.com/reliant-labs/forge/pkg/accesstoken"
	"github.com/reliant-labs/forge/pkg/observe"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"google.golang.org/protobuf/encoding/protojson"

	controlplanev1 "github.com/reliant-labs/reliant/gen/controlplane/controlplane/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/errreason"
	"github.com/reliant-labs/reliant/internal/logging"
)

// CacheTTL bounds how long CachedIntrospector trusts a positive OR negative
// introspection. It is the API interceptor's revocation window: a token
// revoked at control-plane stops working at reliant's API within CacheTTL.
const CacheTTL = 5 * time.Second

// ServicePath is the Connect path prefix of control-plane's internal service.
const ServicePath = "/controlplane.v1.AccessTokenInternalService/"

// ErrInactive reports a token control-plane says is not live (unknown,
// revoked, expired, malformed). Distinct from a transport error, which is our
// outage and must not be reported to the caller as "your token is bad".
var ErrInactive = fmt.Errorf("accesstokenclient: %w", auth.ErrAccessTokenInactive)

// Client calls control-plane's AccessTokenInternalService.
type Client struct {
	baseURL string
	http    *http.Client
	sign    Signer
}

// New returns a client for the control-plane at deps.BaseURL.
//
// forge:constructor
func New(deps Deps) Service {
	httpClient := deps.HTTPClient
	if httpClient == nil {
		httpClient = observe.NewHTTPClient(observe.HTTPClientOptions{Timeout: 10 * time.Second})
	}
	return &Client{
		baseURL: strings.TrimRight(strings.TrimSpace(deps.BaseURL), "/"),
		http:    httpClient,
		sign:    deps.Sign,
	}
}

// resourceJSON is InternalResourceBinding on the wire (protojson names).
type resourceJSON struct {
	Kind string `json:"kind,omitempty"`
	ID   string `json:"id,omitempty"`
}

type introspectResponse struct {
	Active       bool          `json:"active"`
	TokenID      string        `json:"tokenId"`
	OrgID        string        `json:"orgId"`
	ActingUserID string        `json:"actingUserId"`
	Scopes       []string      `json:"scopes"`
	Resource     *resourceJSON `json:"resource"`
	Ephemeral    bool          `json:"ephemeral"`
	ExpiresAt    *time.Time    `json:"expiresAt"`
	// AllScopes marks a daemon credential: Scopes is the control plane's
	// resolution of "every scope", against ITS catalog.
	AllScopes bool `json:"allScopes"`
	// ActingUserEmail is the acting user's email, read from control-plane's
	// users row at introspection. Absent from an older control plane.
	ActingUserEmail string `json:"actingUserEmail"`
	// DaemonOrgID is, for a token bound to a daemon, the org that owns that
	// machine (control-plane's daemons.org_id). Absent for any other token,
	// a machine with no recorded org, and from an older control plane.
	DaemonOrgID string `json:"daemonOrgId"`
	// ClientID and Audience are an MCP client token's (mcp:oauth or
	// mcp:forge) OAuth client and the RFC 8707 resource it was issued for.
	// Empty for every other token, and from an older control plane, so such
	// a token is never accepted as an MCP client's
	// (fat.Principal.IsMCPOAuthFor and IsMCPForgeFor need both).
	ClientID string `json:"clientId"`
	Audience string `json:"audience"`
	// ServiceAccount is true when the token's acting user is a service
	// account (control-plane's IntrospectResponse.service_account, field
	// 14): an org's app principal, never a person. Absent (false) from an
	// older control plane, which cannot have minted such a key.
	ServiceAccount bool `json:"serviceAccount"`
	// EndUserID is set for a Reliant Engine end-user session token: the
	// reliant engine_end_users.id it is bound to (control-plane's
	// IntrospectResponse.end_user_id, field 15; opaque to control-plane).
	// serviceAccount is then true too. Absent from an older control plane,
	// which cannot have minted one.
	EndUserID string `json:"endUserId"`
}

// Introspect resolves a presented token, uncached. A token that is not even
// shaped like an `rlat_` is refused locally without a round trip.
func (c *Client) Introspect(ctx context.Context, token string) (*fat.Principal, error) {
	a, err := c.IntrospectAccount(ctx, token)
	return a.Principal, err
}

// IntrospectAccount is Introspect plus the acting user's email, whether that
// user is a service account and, for a daemon-bound token, its machine's org,
// in the same single round trip. Each is ""/false from a control plane that
// predates it.
func (c *Client) IntrospectAccount(ctx context.Context, token string) (auth.AccessTokenAccount, error) {
	if !fat.HasFormat(token) {
		return auth.AccessTokenAccount{}, ErrInactive
	}
	var out introspectResponse
	if err := c.call(ctx, "Introspect", map[string]any{"token": token}, &out); err != nil {
		return auth.AccessTokenAccount{}, err
	}
	if !out.Active {
		return auth.AccessTokenAccount{}, ErrInactive
	}
	p, err := out.principal(ctx)
	if err != nil {
		return auth.AccessTokenAccount{}, err
	}
	endUser := strings.TrimSpace(out.EndUserID)
	if endUser != "" && !out.ServiceAccount {
		// An end-user session token always acts as the app's service
		// account. A binding on anything else is a shape control-plane never
		// mints: the token is not live, for every caller of this client.
		logging.ErrorContext(ctx, "[accesstokenclient] control-plane named an end-user binding on a token that is not a service account's; refusing it",
			"token_id", out.TokenID)
		return auth.AccessTokenAccount{}, ErrInactive
	}
	account := auth.AccessTokenAccount{Principal: p, Email: strings.TrimSpace(out.ActingUserEmail),
		ServiceAccount: out.ServiceAccount, EndUserID: endUser}
	if p.Resource != nil && p.Resource.Kind == fat.ResourceDaemon {
		// The machine's org is about the machine the token is bound to:
		// read only for such a token, whatever an authority sends.
		account.MachineOrgID = strings.TrimSpace(out.DaemonOrgID)
	}
	return account, nil
}

// ErrNoRecognisedScope is an active token that resolved to no scope this
// server recognises: refused, never authenticated as nothing. A token whose
// ceiling holds only environment-bound grants resolves so (the control plane
// clips it to org-wide grants), which ExchangeToken reports as such.
var ErrNoRecognisedScope = errors.New("the token carries no scope this server recognises")

// principal maps an active introspection onto forge's principal. A daemon's
// wildcard and an explicit list are read alike (ResolveStoredScopes): an
// entry this binary does not know is skipped, logged and counted, and a list
// that resolves to nothing is refused.
func (out introspectResponse) principal(ctx context.Context) (*fat.Principal, error) {
	scopes, err := ResolveStoredScopes(ctx, out.TokenID, out.Scopes)
	if err != nil {
		return nil, fmt.Errorf("accesstokenclient: token %s: %w", out.TokenID, err)
	}
	p := &fat.Principal{
		TokenID:      out.TokenID,
		OrgID:        out.OrgID,
		ActingUserID: out.ActingUserID,
		Scopes:       scopes,
		AllScopes:    out.AllScopes, // a daemon's wildcard: auth.MachineBound refuses it
		Ephemeral:    out.Ephemeral,
		ExpiresAt:    out.ExpiresAt,
		ClientID:     out.ClientID,
		Audience:     out.Audience,
	}
	if out.Resource != nil && out.Resource.Kind != "" {
		p.Resource = &fat.Resource{Kind: fat.ResourceKind(out.Resource.Kind), ID: out.Resource.ID}
	}
	return p, nil
}

// MintRequest is a mint on a user's behalf.
type MintRequest struct {
	UserID    string
	Name      string
	Scopes    []fat.Scope
	Resource  *fat.Resource
	Ephemeral bool
	ExpiresAt *time.Time
	// Rotate atomically replaces the user's live token(s) with this name and
	// scope set.
	Rotate bool
	// OrgID is the org to mint in; it must be one the user belongs to.
	// Empty: the user's default org.
	OrgID string
}

// Minted is a freshly minted token. Plaintext is returned exactly once.
type Minted struct {
	TokenID       string
	Plaintext     string
	DisplayPrefix string
	ExpiresAt     *time.Time
	Rotated       bool
	// Scopes is the authority actually minted, after current org grant clipping.
	Scopes []string
}

// MintForUser mints a token acting as req.UserID in req.OrgID, else their default org.
func (c *Client) MintForUser(ctx context.Context, req MintRequest) (Minted, error) {
	body := map[string]any{
		"userId":    req.UserID,
		"name":      req.Name,
		"scopes":    scopeStrings(req.Scopes),
		"ephemeral": req.Ephemeral,
		"rotate":    req.Rotate,
	}
	if req.OrgID != "" {
		body["orgId"] = req.OrgID
	}
	if req.Resource != nil {
		body["resource"] = resourceJSON{Kind: string(req.Resource.Kind), ID: req.Resource.ID}
	}
	if req.ExpiresAt != nil {
		body["expiresAt"] = req.ExpiresAt.UTC().Format(time.RFC3339Nano)
	}
	var out struct {
		TokenID       string     `json:"tokenId"`
		Secret        string     `json:"secret"`
		DisplayPrefix string     `json:"displayPrefix"`
		ExpiresAt     *time.Time `json:"expiresAt"`
		Rotated       bool       `json:"rotated"`
		Scopes        []string   `json:"scopes"`
	}
	if err := c.call(ctx, "MintForUser", body, &out); err != nil {
		return Minted{}, err
	}
	if !fat.HasFormat(out.Secret) {
		return Minted{}, fmt.Errorf("accesstokenclient: MintForUser returned a malformed token")
	}
	return Minted{TokenID: out.TokenID, Plaintext: out.Secret, DisplayPrefix: out.DisplayPrefix,
		ExpiresAt: out.ExpiresAt, Rotated: out.Rotated, Scopes: out.Scopes}, nil
}

// RevokeResource revokes every live token bound to resource.
func (c *Client) RevokeResource(ctx context.Context, resource fat.Resource) (int64, error) {
	var out struct {
		RevokedCount json.Number `json:"revokedCount"`
	}
	err := c.call(ctx, "RevokeResource",
		map[string]any{"resource": resourceJSON{Kind: string(resource.Kind), ID: resource.ID}}, &out)
	if err != nil {
		return 0, err
	}
	return numberOrZero(out.RevokedCount), nil
}

// RevokeEphemeral revokes a user's ephemeral tokens (session end).
func (c *Client) RevokeEphemeral(ctx context.Context, userID string) (int64, error) {
	var out struct {
		RevokedCount json.Number `json:"revokedCount"`
	}
	if err := c.call(ctx, "RevokeEphemeral", map[string]any{"userId": userID}, &out); err != nil {
		return 0, err
	}
	return numberOrZero(out.RevokedCount), nil
}

// TokenInfo is a token's metadata. It never carries the secret.
type TokenInfo struct {
	ID            string
	Name          string
	DisplayPrefix string
	Scopes        []string
	Resource      *fat.Resource
	Ephemeral     bool
	CreatedAt     time.Time
	ExpiresAt     *time.Time
	LastUsedAt    *time.Time
}

// ListForUser lists a user's live tokens, optionally narrowed to one scope.
func (c *Client) ListForUser(ctx context.Context, userID string, scope fat.Scope) ([]TokenInfo, error) {
	var out struct {
		Tokens []struct {
			ID            string        `json:"id"`
			Name          string        `json:"name"`
			DisplayPrefix string        `json:"displayPrefix"`
			Scopes        []string      `json:"scopes"`
			Resource      *resourceJSON `json:"resource"`
			Ephemeral     bool          `json:"ephemeral"`
			CreatedAt     time.Time     `json:"createdAt"`
			ExpiresAt     *time.Time    `json:"expiresAt"`
			LastUsedAt    *time.Time    `json:"lastUsedAt"`
		} `json:"tokens"`
	}
	body := map[string]any{"userId": userID}
	if scope != "" {
		body["scope"] = string(scope)
	}
	if err := c.call(ctx, "ListForUser", body, &out); err != nil {
		return nil, err
	}
	infos := make([]TokenInfo, 0, len(out.Tokens))
	for _, t := range out.Tokens {
		info := TokenInfo{ID: t.ID, Name: t.Name, DisplayPrefix: t.DisplayPrefix, Scopes: t.Scopes,
			Ephemeral: t.Ephemeral, CreatedAt: t.CreatedAt, ExpiresAt: t.ExpiresAt, LastUsedAt: t.LastUsedAt}
		if t.Resource != nil && t.Resource.Kind != "" {
			info.Resource = &fat.Resource{Kind: fat.ResourceKind(t.Resource.Kind), ID: t.Resource.ID}
		}
		infos = append(infos, info)
	}
	return infos, nil
}

// RevokeForUser revokes one of a user's tokens. A token belonging to someone
// else reports a not_found RPCError.
func (c *Client) RevokeForUser(ctx context.Context, userID, tokenID string) error {
	var out struct{}
	return c.call(ctx, "RevokeForUser", map[string]any{"userId": userID, "tokenId": tokenID}, &out)
}

// UpdateForUser changes one of a user's tokens' name and/or scopes. The secret
// is NOT reissued, so a live daemon keeps working with its new authority.
//
// A nil name or nil scopes leaves that half alone. scopes is sent as a nested
// object rather than a bare array precisely so that "not set" and "set to
// empty" stay distinguishable over the wire — otherwise a rename would strip
// every permission.
func (c *Client) UpdateForUser(
	ctx context.Context, userID, tokenID string, name *string, scopes fat.Set,
) (TokenInfo, error) {
	var out struct {
		Token struct {
			ID            string        `json:"id"`
			Name          string        `json:"name"`
			DisplayPrefix string        `json:"displayPrefix"`
			Scopes        []string      `json:"scopes"`
			Resource      *resourceJSON `json:"resource"`
			Ephemeral     bool          `json:"ephemeral"`
			CreatedAt     time.Time     `json:"createdAt"`
			ExpiresAt     *time.Time    `json:"expiresAt"`
			LastUsedAt    *time.Time    `json:"lastUsedAt"`
		} `json:"token"`
	}
	body := map[string]any{"userId": userID, "tokenId": tokenID}
	if name != nil {
		body["name"] = *name
	}
	if scopes != nil {
		body["scopes"] = map[string]any{"scopes": scopes.Strings()}
	}
	if err := c.call(ctx, "UpdateForUser", body, &out); err != nil {
		return TokenInfo{}, err
	}
	info := TokenInfo{
		ID: out.Token.ID, Name: out.Token.Name, DisplayPrefix: out.Token.DisplayPrefix,
		Scopes: out.Token.Scopes, Ephemeral: out.Token.Ephemeral,
		CreatedAt: out.Token.CreatedAt, ExpiresAt: out.Token.ExpiresAt,
		LastUsedAt: out.Token.LastUsedAt,
	}
	if out.Token.Resource != nil && out.Token.Resource.Kind != "" {
		info.Resource = &fat.Resource{
			Kind: fat.ResourceKind(out.Token.Resource.Kind), ID: out.Token.Resource.ID,
		}
	}
	return info, nil
}

// OrgMembership is control-plane's answer about one user and one org.
type OrgMembership struct {
	// OrgID is the org the answer is about: the one asked for, or the
	// user's default org when none was. "" when the user has no org.
	OrgID string
	// Member reports whether the user is a live member of OrgID.
	Member bool
	// Role is the member's role in OrgID: "owner", "admin" or "member". ""
	// when Member is false, and "" from a control plane that predates the
	// field: a caller reads "" as "unknown" and refuses
	// anything only an admin may do.
	Role string
	// MemberSince is when the member's CURRENT membership of OrgID began (a
	// rejoin's time, not the first join's). Zero when Member is false and
	// from a control plane that predates the field (control-plane#2662): a
	// caller then counts no grant made in the org (fail closed;
	// docs/design/org-provider-accounts.md §3.3 there).
	MemberSince time.Time
	// OrgLiveMembers is how many live members OrgID has, valid only when
	// OrgLiveMembersKnown (a member's answer from a control plane that has
	// the field). It only ever chooses a default, never grants anything.
	OrgLiveMembers      int32
	OrgLiveMembersKnown bool
	// OrgScopes are the org-administration scopes ("billing:read", ...) the
	// member is GRANTED org-wide in OrgID, read by control-plane at the call
	// (control-plane#2759). Empty when Member is false and from a control
	// plane that predates the field: a caller reads empty as "holds none" and
	// refuses what it gates (fail closed; docs/design/org-provider-accounts.md
	// §5 there). A set, not a slice, so an OrgMembership stays comparable.
	OrgScopes OrgScopeSet
	// DisplayName is the member's name as the org roster shows it, read with
	// membership. "" when Member is false, when they set none, and from a
	// control plane that predates the field: a caller renders "" as a neutral
	// fallback, never as an email or an id (docs/design/chat-collaboration.md
	// §6.2 there).
	DisplayName string
	// DepartedAt is when the user's MOST RECENT departure from OrgID began
	// (they left, or were removed; a rejoin clears it), on a negative about a
	// named org only. Zero when Member is true, when they never left, and
	// from a control plane that predates the field (control-plane#4547): a
	// caller then decides
	// from membership alone, as before.
	DepartedAt time.Time
}

// OrgScopeSet is a set of org-administration scopes, held as their names
// joined by single spaces in control-plane's order. The zero value holds none.
type OrgScopeSet string

// NewOrgScopeSet returns the set of scopes, dropping empty and repeated names.
func NewOrgScopeSet(scopes ...string) OrgScopeSet {
	var kept []string
	for _, s := range scopes {
		s = strings.TrimSpace(s)
		if s == "" || strings.ContainsAny(s, " \t\n") || slices.Contains(kept, s) {
			continue
		}
		kept = append(kept, s)
	}
	return OrgScopeSet(strings.Join(kept, " "))
}

// List returns the scopes in the set, in order; nil when it holds none.
func (s OrgScopeSet) List() []string { return strings.Fields(string(s)) }

// Has reports whether the set holds scope.
func (s OrgScopeSet) Has(scope string) bool {
	return scope != "" && slices.Contains(strings.Fields(string(s)), scope)
}

// ErrUnsupported reports a control plane that predates the rpc asked for. A
// caller treats it as "this deployment has no answer", never as a negative.
var ErrUnsupported = errors.New("accesstokenclient: the control plane does not support this call yet")

// ResolveOrgMembership asks control-plane whether userID is a live member of
// orgID, or, with orgID "", which org is their default.
func (c *Client) ResolveOrgMembership(ctx context.Context, userID, orgID string) (OrgMembership, error) {
	var out struct {
		OrgID          string     `json:"orgId"`
		Member         bool       `json:"member"`
		Role           string     `json:"role"`
		MemberSince    *time.Time `json:"memberSince"`
		OrgLiveMembers *int32     `json:"orgLiveMembers"`
		OrgScopes      []string   `json:"orgScopes"`
		DisplayName    string     `json:"displayName"`
		DepartedAt     *time.Time `json:"departedAt"`
	}
	body := map[string]any{"userId": userID}
	if orgID != "" {
		body["orgId"] = orgID
	}
	if err := c.call(ctx, "ResolveOrgMembership", body, &out); err != nil {
		if isUnsupported(err) {
			return OrgMembership{}, fmt.Errorf("%w: ResolveOrgMembership: %w", ErrUnsupported, err)
		}
		return OrgMembership{}, err
	}
	m := OrgMembership{OrgID: out.OrgID, Member: out.Member}
	if out.Member {
		// A role, a membership epoch and a member count are only ever a
		// member's: never carry one on a negative.
		m.Role = out.Role
		if out.MemberSince != nil {
			m.MemberSince = out.MemberSince.UTC()
		}
		if out.OrgLiveMembers != nil {
			m.OrgLiveMembers, m.OrgLiveMembersKnown = *out.OrgLiveMembers, true
		}
		m.OrgScopes = NewOrgScopeSet(out.OrgScopes...)
		m.DisplayName = strings.TrimSpace(out.DisplayName)
	} else if out.DepartedAt != nil && orgID != "" {
		// A departure is only ever a non-member's, about the org asked for.
		m.DepartedAt = out.DepartedAt.UTC()
	}
	return m, nil
}

// isUnsupported is a control plane without the method: Connect's
// unimplemented, or the 404 connect-go's service handler answers for a
// procedure it does not know.
func isUnsupported(err error) bool {
	var rpc *RPCError
	return errors.As(err, &rpc) && (rpc.Code == "unimplemented" || rpc.Code == http.StatusText(http.StatusNotFound))
}

// GoneOrg is an org control-plane reports gone: soft-deleted, or its owner's
// account deleted with no live member left. At is when it went.
type GoneOrg struct {
	OrgID string
	At    time.Time
}

// MaxResolveGoneOrgs is the most org ids one ResolveGoneOrgs call may name
// (control-plane refuses a longer list).
const MaxResolveGoneOrgs = 500

// ResolveGoneOrgs asks control-plane which of orgIDs are gone. An org it
// does not report is live, or unknown to it: a caller deletes nothing for
// one. A control plane that predates the rpc answers ErrUnsupported.
func (c *Client) ResolveGoneOrgs(ctx context.Context, orgIDs []string) ([]GoneOrg, error) {
	if len(orgIDs) == 0 {
		return nil, nil
	}
	if len(orgIDs) > MaxResolveGoneOrgs {
		return nil, fmt.Errorf("accesstokenclient: ResolveGoneOrgs: %d org ids, at most %d", len(orgIDs), MaxResolveGoneOrgs)
	}
	var out struct {
		Gone []struct {
			OrgID  string    `json:"orgId"`
			GoneAt time.Time `json:"goneAt"`
		} `json:"gone"`
	}
	if err := c.call(ctx, "ResolveGoneOrgs", map[string]any{"orgIds": orgIDs}, &out); err != nil {
		if isUnsupported(err) {
			return nil, fmt.Errorf("%w: ResolveGoneOrgs: %w", ErrUnsupported, err)
		}
		return nil, err
	}
	asked := make(map[string]bool, len(orgIDs))
	for _, id := range orgIDs {
		asked[id] = true
	}
	gone := make([]GoneOrg, 0, len(out.Gone))
	for _, g := range out.Gone {
		// Only an answer about an org asked for, with a time, counts: the
		// caller destroys what an answer names.
		if !asked[g.OrgID] || g.GoneAt.IsZero() {
			continue
		}
		gone = append(gone, GoneOrg{OrgID: g.OrgID, At: g.GoneAt.UTC()})
	}
	return gone, nil
}

// ErrUnknownFeature reports a control plane that does not know the feature
// ResolveEntitledOrgs asked about (it predates the feature). A caller reads it
// as "no org holds it here", the fail-closed answer.
var ErrUnknownFeature = errors.New("accesstokenclient: the control plane does not know this feature")

// ResolveEntitledOrgs asks control-plane which orgs hold feature now.
func (c *Client) ResolveEntitledOrgs(ctx context.Context, feature string) ([]string, error) {
	if feature == "" {
		return nil, errors.New("accesstokenclient: ResolveEntitledOrgs: feature is required")
	}
	var out struct {
		OrgIDs []string `json:"orgIds"`
	}
	if err := c.call(ctx, "ResolveEntitledOrgs", map[string]any{"feature": feature}, &out); err != nil {
		if isUnsupported(err) {
			return nil, fmt.Errorf("%w: ResolveEntitledOrgs: %w", ErrUnsupported, err)
		}
		var rpc *RPCError
		if errors.As(err, &rpc) && rpc.Code == "invalid_argument" {
			return nil, fmt.Errorf("%w: %q: %w", ErrUnknownFeature, feature, err)
		}
		return nil, err
	}
	orgs := make([]string, 0, len(out.OrgIDs))
	for _, id := range out.OrgIDs {
		if id = strings.TrimSpace(id); id != "" {
			orgs = append(orgs, id)
		}
	}
	return orgs, nil
}

// OrgPolicy is one version of an org's admin policy document
// (control-plane docs/design/org-policies.md).
type OrgPolicy struct {
	// Version is 0 while the org has no policy, then moves forward one per
	// accepted edit, never back.
	Version int64
	// Policy is the document; never nil, and empty when there is none.
	Policy *controlplanev1.OrgPolicy
	// TrialAICredit is the LLM gateway's limits on an org whose only Reliant
	// credit is the free sandbox trial's. It is not part of the document: an
	// admin neither sets nor lifts it. Nil when the org has no such limit,
	// or control-plane could not read it.
	TrialAICredit *TrialAICredit
}

// TrialAICredit is what the free sandbox trial's AI credit covers on the
// managed Reliant key. The gateway enforces it.
type TrialAICredit struct {
	// IncludedModels are the gateway model ids (api_model) the key may call;
	// every other managed model, image and video generation and voice are
	// refused.
	IncludedModels []string `json:"includedModels"`
	// MaxParallelRequests is how many LLM requests may be in flight at once.
	MaxParallelRequests int32 `json:"maxParallelRequests"`
}

// ResolveOrgPolicy asks control-plane for orgID's policy document. A control
// plane that predates the rpc answers ErrUnsupported.
func (c *Client) ResolveOrgPolicy(ctx context.Context, orgID string) (OrgPolicy, error) {
	var out struct {
		// Version is an int64, which protojson writes as a string.
		Version json.Number     `json:"version"`
		Policy  json.RawMessage `json:"policy"`
		// Absent for every org the limit does not apply to.
		TrialAICredit *TrialAICredit `json:"trialAiCredit"`
	}
	if err := c.call(ctx, "ResolveOrgPolicy", map[string]any{"orgId": orgID}, &out); err != nil {
		if isUnsupported(err) {
			return OrgPolicy{}, fmt.Errorf("%w: ResolveOrgPolicy: %w", ErrUnsupported, err)
		}
		return OrgPolicy{}, err
	}
	p := OrgPolicy{Policy: &controlplanev1.OrgPolicy{}, TrialAICredit: out.TrialAICredit}
	if out.Version != "" {
		v, err := out.Version.Int64()
		if err != nil || v < 0 {
			return OrgPolicy{}, fmt.Errorf("accesstokenclient: ResolveOrgPolicy: version %q is not a version", out.Version)
		}
		p.Version = v
	}
	if len(out.Policy) > 0 {
		// A section or field this release does not know is a rule it does
		// not enforce yet: it is dropped, never refused.
		if err := (protojson.UnmarshalOptions{DiscardUnknown: true}).Unmarshal(out.Policy, p.Policy); err != nil {
			return OrgPolicy{}, fmt.Errorf("accesstokenclient: ResolveOrgPolicy: decoding the policy: %w", err)
		}
	}
	return p, nil
}

// IsNotFound reports whether err is control-plane's not_found.
func IsNotFound(err error) bool {
	var rpc *RPCError
	return errors.As(err, &rpc) && rpc.Code == "not_found"
}

// AccountRequired is control-plane's refusal for want of an email
// (errreason.AccountRequired), as the error an rpc answers with: its code, text
// and reason are the person's to read and act on. nil for every other error.
func AccountRequired(err error) error {
	var rpc *RPCError
	if !errors.As(err, &rpc) || rpc.Code != "failed_precondition" || rpc.Reason != errreason.AccountRequired {
		return nil
	}
	return svcerr.WithReason(svcerr.WithCause(svcerr.FailedPrecondition(rpc.Message), err), errreason.AccountRequired)
}

// RPCError is a Connect error returned by control-plane.
type RPCError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Reason  string `json:"-"`
}

func (e *RPCError) Error() string {
	return "accesstokenclient: control-plane " + e.Code + ": " + e.Message
}

// ErrorClass implements svcerr.Classed, so the log and span layers grade a
// control-plane refusal by who must act on it, as control-plane itself did:
// without it every RPCError was an unrecognised error, a server fault at
// ERROR, even a refusal the user acts on.
//
// The codes control-plane answers for the user's state are user errors.
// permission_denied, unauthenticated and invalid_argument are user errors only
// with a reason: without one they are control-plane's internal-service door
// refusing OUR bearer (middleware.RequireInternalService) or our request,
// which is ours to fix. Any other code has no opinion, which svcerr reads as a
// server fault.
func (e *RPCError) ErrorClass() svcerr.Class {
	switch e.Code {
	case "canceled":
		return svcerr.ClassCanceled
	case "failed_precondition", "not_found", "already_exists", "out_of_range", "resource_exhausted":
		return svcerr.ClassUser
	case "permission_denied", "unauthenticated", "invalid_argument":
		if e.Reason != "" {
			return svcerr.ClassUser
		}
	}
	return svcerr.ClassNone
}

// replayable are the methods with no side effect a second delivery could
// repeat: the reads.
//
// net/http retries a request whose keep-alive connection turns out dead on its
// first read (the peer closed or reset it while it sat in the pool) only when
// the request is replayable, and a POST is not unless it carries an
// idempotency key. Marking these lets that one-time blip retry on a fresh
// connection instead of failing the call: in prod a stale connection's EOF or
// "connection reset by peer" on ResolveOrgMembership failed a ListChats as
// "could not resolve your default organization". The transport retries only a
// REUSED connection, never a fresh one, so a real outage still fails fast.
// call covers the case net/http leaves out, a dead connection that fails
// after part of the request was written, with one retry under the same rule.
//
// A method belongs here ONLY if its server-side effect is read-only or
// idempotent, because the server may have run the first delivery before the
// connection died. Each entry was checked against control-plane's handler and
// everything it calls (reliant#2915, "Answer to B1"): all six only read,
// except Introspect's `last_used_at = NOW()`, throttled to one write a
// minute, so a replay right after the first delivery changes nothing.
// Adding a method needs the same evidence.
var replayable = map[string]bool{
	"Introspect":           true,
	"ListForUser":          true,
	"ResolveOrgMembership": true,
	"ResolveGoneOrgs":      true,
	"ResolveOrgPolicy":     true,
	// A SELECT over controlplane.org_entitlements, nothing else
	// (access_token_internal.ResolveEntitledOrgs).
	"ResolveEntitledOrgs": true,
}

func (c *Client) call(ctx context.Context, method string, in, out any) error {
	if c.baseURL == "" {
		return errors.New("accesstokenclient: control-plane URL is not configured")
	}
	bearer, err := c.sign()
	if err != nil {
		return fmt.Errorf("accesstokenclient: signing internal-service token: %w", err)
	}
	payload, err := json.Marshal(in)
	if err != nil {
		return err
	}
	resp, reused, err := c.post(ctx, method, bearer, payload)
	if err != nil && replayable[method] && reused && retryableTransportError(ctx, err) {
		// The pooled connection died under the request after part of it was
		// written: net/http replays only a dead connection it wrote nothing to,
		// or one that failed on the response's first read. A dead connection
		// can fail on the write as well (EPIPE, ECONNRESET, or the transport
		// closing it once its reader saw the peer's EOF) — most often when
		// the headers go out in a write of their own, which net/http does for
		// any body it cannot prove is in memory, as otelhttp's wrapper is.
		// The method is replayable, so retry it once; a fresh connection
		// that fails is an outage and is never retried.
		resp, _, err = c.post(ctx, method, bearer, payload)
	}
	if err != nil {
		return fmt.Errorf("accesstokenclient: %s: %w", method, err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return fmt.Errorf("accesstokenclient: %s: reading response: %w", method, err)
	}
	if resp.StatusCode != http.StatusOK {
		rpcErr := &RPCError{Code: http.StatusText(resp.StatusCode)}
		_ = json.Unmarshal(body, rpcErr)
		rpcErr.Reason = resp.Header.Get("x-forge-error-reason")
		return rpcErr
	}
	if err := json.Unmarshal(body, out); err != nil {
		return fmt.Errorf("accesstokenclient: %s: decoding response: %w", method, err)
	}
	return nil
}

// post sends one request and reports whether the connection it last ran on
// came from the pool, which is what makes a transport failure a stale
// connection rather than an outage.
func (c *Client) post(ctx context.Context, method, bearer string, payload []byte) (*http.Response, bool, error) {
	var reused atomic.Bool
	ctx = httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{
		GotConn: func(info httptrace.GotConnInfo) { reused.Store(info.Reused) },
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+ServicePath+method, bytes.NewReader(payload))
	if err != nil {
		return nil, false, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Connect-Protocol-Version", "1")
	req.Header.Set("Authorization", "Bearer "+bearer)
	if replayable[method] {
		// A nil value marks the request idempotent without sending the
		// header (net/http's Transport documents this).
		req.Header["X-Idempotency-Key"] = nil
	}
	resp, err := c.http.Do(req)
	return resp, reused.Load(), err
}

// retryableTransportError reports whether a failed Do is a dead connection
// worth one more attempt: not the caller giving up, and not a timeout, which
// a retry would only double.
func retryableTransportError(ctx context.Context, err error) bool {
	if ctx.Err() != nil {
		return false
	}
	var netErr net.Error
	return !errors.As(err, &netErr) || !netErr.Timeout()
}

func scopeStrings(scopes []fat.Scope) []string {
	out := make([]string, 0, len(scopes))
	for _, s := range scopes {
		out = append(out, string(s))
	}
	return out
}

// numberOrZero parses a protojson int64 (encoded as a string or a number).
func numberOrZero(n json.Number) int64 {
	v, err := n.Int64()
	if err != nil {
		return 0
	}
	return v
}

// CachedIntrospector caches Introspect answers — positive AND negative — for
// CacheTTL, keyed by the token's SHA-256 (never the plaintext). Transport
// errors are NOT cached: our outage must not pin a live token as dead.
//
// It caches the whole account (auth.AccessTokenAccount), so a cached answer
// still says whether the token acts as a service account: Introspect and
// IntrospectAccount share one entry and one round trip.
type CachedIntrospector struct {
	inner Introspector
	now   func() time.Time
	mu    sync.Mutex
	cache map[string]cacheEntry
}

// The interceptor reads a token's service account through this.
var _ auth.AccessTokenAccountIntrospector = (*CachedIntrospector)(nil)

type cacheEntry struct {
	account  auth.AccessTokenAccount
	inactive bool
	expires  time.Time
}

// NewCachedIntrospector wraps inner with the CacheTTL cache.
func NewCachedIntrospector(inner Introspector) *CachedIntrospector {
	return &CachedIntrospector{inner: inner, now: time.Now, cache: map[string]cacheEntry{}}
}

// Introspect answers from the cache when fresh, else asks inner.
func (c *CachedIntrospector) Introspect(ctx context.Context, token string) (*fat.Principal, error) {
	a, err := c.IntrospectAccount(ctx, token)
	return a.Principal, err
}

// IntrospectAccount is Introspect with the rest of the account, from the same
// cache entry.
func (c *CachedIntrospector) IntrospectAccount(ctx context.Context, token string) (auth.AccessTokenAccount, error) {
	key := fat.Hash(token)
	now := c.now()

	c.mu.Lock()
	if e, ok := c.cache[key]; ok && now.Before(e.expires) {
		c.mu.Unlock()
		if e.inactive {
			return auth.AccessTokenAccount{}, ErrInactive
		}
		return e.account, nil
	}
	c.mu.Unlock()

	a, err := c.inner.IntrospectAccount(ctx, token)
	switch {
	case errors.Is(err, ErrInactive):
		c.store(key, cacheEntry{inactive: true, expires: now.Add(CacheTTL)})
	case err == nil:
		c.store(key, cacheEntry{account: a, expires: now.Add(CacheTTL)})
	}
	return a, err
}

func (c *CachedIntrospector) store(key string, e cacheEntry) {
	c.mu.Lock()
	defer c.mu.Unlock()
	// Opportunistic sweep so the map stays bounded by live traffic.
	if len(c.cache) > 10000 {
		now := c.now()
		for k, v := range c.cache {
			if !now.Before(v.expires) {
				delete(c.cache, k)
			}
		}
	}
	c.cache[key] = e
}
