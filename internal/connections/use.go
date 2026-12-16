// Copyright (c) 2025 Reliant Labs

package connections

import (
	"fmt"
	"sort"
	"strings"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/integrations/manifest"
)

// ReasonMissingScopes is the error reason of a use whose connection exists and
// is active but was never granted a scope the consuming integration needs
// (google_docs on a Google connection without `documents`). It is
// FailedPrecondition, not NeedsReauth: nothing is broken, the user has not yet
// allowed that access, and reconnecting the owning integration with the
// consumer's scopes fixes it.
const ReasonMissingScopes = "missing_scopes"

// Scopes is a set of OAuth scopes in a comparable form (sorted, deduplicated,
// space-separated), so a Ref that carries one stays usable as a map key. The
// zero value is the empty set.
type Scopes struct{ joined string }

// NewScopes builds the set of scopes, ignoring blanks and duplicates.
func NewScopes(scopes ...string) Scopes {
	seen := map[string]bool{}
	var out []string
	for _, s := range scopes {
		s = strings.TrimSpace(s)
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	sort.Strings(out)
	return Scopes{joined: strings.Join(out, " ")}
}

// List returns the scopes, sorted; nil for the empty set.
func (s Scopes) List() []string {
	if s.joined == "" {
		return nil
	}
	return strings.Split(s.joined, " ")
}

// IsZero reports whether the set is empty.
func (s Scopes) IsZero() bool { return s.joined == "" }

// String is the scopes space-separated, as OAuth spells them.
func (s Scopes) String() string { return s.joined }

// MissingScopes returns the scopes of required that granted lacks, sorted.
// Scopes compare as exact strings: only a consumer's product scopes are ever
// compared (design §6.2), never base scopes such as `email` that a provider
// reports back in another spelling.
func MissingScopes(required, granted []string) []string {
	have := make(map[string]bool, len(granted))
	for _, g := range granted {
		have[g] = true
	}
	var out []string
	for _, r := range NewScopes(required...).List() {
		if !have[r] {
			out = append(out, r)
		}
	}
	return out
}

// Consumer is an integration that authenticates through another
// integration's grant (its manifest declares connection.use): google_drive
// and google_docs use the google connection. It has no connections of its
// own. A call for it resolves the owner's connection, refreshes with the
// owner's provider, requires the consumer's scopes on that grant, and sends
// the credential only to the consumer's own hosts.
type Consumer struct {
	ID          string
	DisplayName string
	// Owner is the integration whose connection this one uses
	// (connection.use.integration).
	Owner string
	// Scopes are what this integration needs on the owner's grant
	// (connection.use.scopes), sorted.
	Scopes []string
	// Feature is the gated feature the integration exists for
	// (IntegrationManifest.feature); "" for every org.
	Feature string

	spec *reliantv1.ConnectionSpec
}

// Spec is the consumer's connection declaration.
func (c *Consumer) Spec() *reliantv1.ConnectionSpec { return c.spec }

// hosts is the set of hosts a credential used for this consumer may be
// written to: its own base_url (expanded with the owner connection's params)
// and allowed_hosts, never the owner's. So a google_docs credential reaches
// only docsmcp.googleapis.com even though it is the google connection's token.
func (c *Consumer) hosts(params map[string]string) (map[string]bool, error) {
	out := map[string]bool{}
	if raw := c.spec.GetBaseUrl(); raw != "" {
		u, err := manifest.ExpandURL(raw, paramVars(params))
		if err != nil {
			return nil, newError(CodeFailedPrecondition, "%s: %s", c.DisplayName, err.Error())
		}
		out[strings.ToLower(u.Host)] = true
	}
	for _, h := range c.spec.GetAllowedHosts() {
		out[strings.ToLower(h)] = true
	}
	if len(out) == 0 {
		// Never read "no host" as "any host": a credential with nowhere to
		// go is refused.
		return nil, newError(CodeFailedPrecondition, "%s declares no host its credential may be sent to", c.DisplayName)
	}
	return out, nil
}

// compileConsumers collects every manifest that declares connection.use,
// keyed by id, with the ids in catalog order. As with providers, the first
// (lowest) version of an id that declares it is the declaration. A manifest
// that also declares auth is a provider, never a consumer (the loader refuses
// both together).
func compileConsumers(ms []*reliantv1.IntegrationManifest) (map[string]*Consumer, []string) {
	out := map[string]*Consumer{}
	var order []string
	for _, m := range ms {
		conn := m.GetConnection()
		use := conn.GetUse()
		if use.GetIntegration() == "" || len(conn.GetAuth()) > 0 {
			continue
		}
		if _, dup := out[m.GetId()]; dup {
			continue
		}
		out[m.GetId()] = &Consumer{
			ID: m.GetId(), DisplayName: orDefault(m.GetDisplayName(), m.GetId()),
			Owner: use.GetIntegration(), Scopes: NewScopes(use.GetScopes()...).List(), Feature: m.GetFeature(), spec: conn,
		}
		order = append(order, m.GetId())
	}
	return out, order
}

// Consumer returns the integration id's `use` declaration, when it has one.
func (r *Registry) Consumer(id string) (*Consumer, bool) {
	if r == nil {
		return nil, false
	}
	c, ok := r.consumers[id]
	return c, ok
}

// Consumers returns every consumer in catalog order.
func (r *Registry) Consumers() []*Consumer {
	if r == nil {
		return nil
	}
	out := make([]*Consumer, 0, len(r.consumerOrder))
	for _, id := range r.consumerOrder {
		out = append(out, r.consumers[id])
	}
	return out
}

// Owner resolves the provider a connection for integration id is made and
// refreshed with. For a consumer that is its owner's provider, with the
// consumer's declaration as use; for any other integration it is the
// integration's own provider and use is nil. ok is false when id is not in
// the catalog, or names a consumer whose owner is not.
func (r *Registry) Owner(id string) (owner *Provider, use *Consumer, ok bool) {
	if c, isConsumer := r.Consumer(id); isConsumer {
		p, found := r.Get(c.Owner)
		return p, c, found
	}
	p, found := r.Get(id)
	return p, nil, found
}

// throughOwner is how lookup treats a ref for a consumer: which integration's
// connection it resolves, the scopes that connection must carry, and the
// consumer whose hosts pin the credential. It is nil for a ref that names an
// integration authenticating with connections of its own.
type throughOwner struct {
	consumer *Consumer
	scopes   []string
}

// useOf resolves ref's `use`. The catalog is the authority: a consumer
// resolves through its declared owner whether or not the ref says Via (a
// trigger or picker that does not fill it still gets the consumer's host pin
// and scope check), and a ref whose Via disagrees with the catalog, or names a
// Via for an integration that declares no use, is refused rather than
// resolved through an integration the catalog never connected it to. The
// scopes required are the catalog's and the ref's together.
func useOf(reg *Registry, ref Ref) (*throughOwner, error) {
	if ref.IntegrationID == "" {
		if ref.Via != "" {
			return nil, newError(CodeFailedPrecondition, "the action names a connection through %q but no integration", ref.Via)
		}
		return nil, nil
	}
	c, ok := reg.Consumer(ref.IntegrationID)
	if !ok {
		if ref.Via != "" && ref.Via != ref.IntegrationID {
			return nil, newError(CodeFailedPrecondition, "integration %q does not connect through %q", ref.IntegrationID, ref.Via)
		}
		return nil, nil
	}
	if ref.Via != "" && ref.Via != c.Owner {
		return nil, newError(CodeFailedPrecondition, "integration %q connects through %q, not %q", ref.IntegrationID, c.Owner, ref.Via)
	}
	return &throughOwner{consumer: c, scopes: NewScopes(append(append([]string{}, c.Scopes...), ref.RequiredScopes.List()...)...).List()}, nil
}

// missingScopesError is the refusal of a use whose owner connection lacks a
// scope the consumer needs: FailedPrecondition with ReasonMissingScopes.
// owner is the owning provider's display name.
func missingScopesError(c *Consumer, owner, connName string, missing []string) *Error {
	return &Error{
		Code:   CodeFailedPrecondition,
		Reason: ReasonMissingScopes,
		Message: fmt.Sprintf("your %s connection %q has not allowed %s access (missing %s): allow access for %s, which reconnects %s with it",
			owner, connName, c.DisplayName, strings.Join(missing, ", "), c.DisplayName, owner),
	}
}
