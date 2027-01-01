package secretaccess

// The five typed grant requests. A request names WHAT is wanted: an org, an
// env, exact secret names. Everything that decides how much that grants (the
// policy text, the role, the subject, the audience, the token life) comes from
// the store's [Layout] and from what the store's owner declared, never from the
// request. No request carries policy text.

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
)

const (
	// MaxNameLen bounds a secret name to the Kubernetes Secret data-key limit.
	MaxNameLen = 253
	// CopyTokenTTL is the lifetime of a copy grant's token.
	CopyTokenTTL = "5m"
	// CopyTokenMaxTTL is the maximum lifetime of a copy grant's token.
	CopyTokenMaxTTL = "10m"
	// DestroyTokenTTL is the lifetime of a destroy grant's token.
	DestroyTokenTTL = "5m"
	// DestroyTokenMaxTTL is the maximum lifetime of a destroy grant's token.
	DestroyTokenMaxTTL = "10m"
)

// PurposeCopy and PurposeDestroy are the two grant families that are not
// declared reads. No [Reader] may take either name: their grant names are built
// the same way a reader's are.
const (
	PurposeCopy    = "app-move"
	PurposeDestroy = "destroy"
)

var (
	purposeForm = regexp.MustCompile(`^[a-z]([-a-z0-9]{0,38}[a-z0-9])?$`)
	subjectForm = regexp.MustCompile(`^system:serviceaccount:[a-z0-9]([-a-z0-9]*[a-z0-9])?:[a-z0-9]([-a-z0-9.]*[a-z0-9])?$`)
)

// ValidClusterID reports whether id can name a cluster and its mount.
func ValidClusterID(id string) bool { return clusterIDForm.MatchString(id) }

// Layout is what one store decides about every grant.
type Layout struct {
	// KVMount is the KV-v2 mount. Default [DefaultKVMount].
	KVMount string `json:"kv_mount,omitempty"`
	// ReaderMount is the JWT auth mount that declared readers, copiers and
	// destroyers log in on: the store's own cluster's ("jwt-<cluster id>").
	ReaderMount string `json:"reader_mount"`
	// ReaderAudience is the audience those logins present.
	ReaderAudience string `json:"reader_audience"`
	// ClusterAudienceBase is the store's address as clusters know it. A
	// cluster's audience is <base>/c/<cluster id>.
	ClusterAudienceBase string `json:"cluster_audience_base"`
}

// ClusterAudience is the token audience a cluster's namespace roles require.
func (l Layout) ClusterAudience(clusterID string) string {
	return strings.TrimRight(l.ClusterAudienceBase, "/") + "/c/" + clusterID
}

// Grant is one ACL policy and the login role that carries it. The two share a
// name. The policy is written first, so a role never names a missing policy.
type Grant struct {
	Policy Policy
	// RolePath and RoleData are the API path and body of the role.
	RolePath string
	RoleData map[string]any
}

// ClusterRequest trusts one cluster's service-account issuer: its JWT mount.
type ClusterRequest struct {
	// ID names the cluster and its mount. It is the request's path, not body.
	ID string `json:"-"`
	// Issuer is the "iss" claim the cluster's tokens carry.
	Issuer string `json:"issuer"`
	// OIDCDiscoveryURL says the store fetches the signing keys itself. Exactly
	// one of it and PublicKeys is set.
	OIDCDiscoveryURL string `json:"oidc_discovery_url,omitempty"`
	// PublicKeys are the cluster's signing keys, PEM encoded.
	PublicKeys []string `json:"public_keys,omitempty"`
}

// Mount is the auth mount the request asks for. Discovery requires
// [ClusterRequest.MountWithDiscoveryBoundary]; this method accepts public keys only.
func (r ClusterRequest) Mount() (Mount, error) {
	return r.MountWithDiscoveryBoundary(nil)
}

// MountWithDiscoveryBoundary derives a mount after the applier verifies its
// server-side discovery egress boundary. authorize must refuse unless the
// OpenBao server is constrained to public destinations for EVERY discovery and
// key fetch, including resolved IPv4/IPv6 addresses, redirects and discovery's
// jwks_uri. This must hold at connection time (including DNS rebinding), not
// merely during a client-side DNS preflight. A firewall or enforcing egress
// proxy can supply that boundary. Without one, use PublicKeys instead.
//
// authorize is trusted applier configuration, never a request-supplied check.
// Neither this package nor OpenBao's URL configuration enforces that boundary.
func (r ClusterRequest) MountWithDiscoveryBoundary(authorize func(string) error) (Mount, error) {
	var errs []error
	if !clusterIDForm.MatchString(r.ID) {
		errs = append(errs, fmt.Errorf("cluster id %q is not a plain identifier", r.ID))
	}
	if r.Issuer == "" || strings.ContainsAny(r.Issuer, " \t\r\n") {
		errs = append(errs, errors.New("an issuer without whitespace is required"))
	}
	switch {
	case (r.OIDCDiscoveryURL == "") == (len(r.PublicKeys) == 0):
		errs = append(errs, errors.New("set exactly one of oidc_discovery_url and public_keys"))
	case r.OIDCDiscoveryURL != "":
		if err := checkDiscoveryURL(r.OIDCDiscoveryURL); err != nil {
			errs = append(errs, err)
		} else if authorize == nil {
			errs = append(errs, errors.New("oidc discovery requires an applier-enforced server-side egress boundary; use public_keys without one"))
		} else if err := authorize(r.OIDCDiscoveryURL); err != nil {
			errs = append(errs, fmt.Errorf("oidc discovery egress boundary: %w", err))
		}
	}
	if len(errs) > 0 {
		return Mount{}, errors.Join(errs...)
	}
	return Mount{Cluster: r.ID, Trust: Trust{OIDCDiscoveryURL: r.OIDCDiscoveryURL, BoundIssuer: r.Issuer, PublicKeys: slices.Clone(r.PublicKeys)}}, nil
}

// checkDiscoveryURL is only a syntactic filter for obvious internal hosts.
// It does not resolve DNS or constrain redirects or discovery-provided key URLs;
// MountWithDiscoveryBoundary requires the applier's server-side boundary too.
func checkDiscoveryURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil {
		return errors.New("oidc_discovery_url must be an https URL with a host and no userinfo")
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	ip := net.ParseIP(host)
	if (ip == nil && !strings.Contains(host, ".")) || strings.Contains(host, "%") || strings.HasSuffix(host, ".localhost") || strings.HasSuffix(host, ".internal") || strings.HasSuffix(host, ".local") || strings.HasSuffix(host, ".svc") ||
		(ip != nil && (!ip.IsGlobalUnicast() || ip.IsPrivate())) {
		return fmt.Errorf("oidc_discovery_url host %q is not allowed", host)
	}
	return nil
}

// NamespaceReadRequest lets one namespace of one cluster read exact names.
type NamespaceReadRequest struct {
	Org       string   `json:"org"`
	Env       string   `json:"env"`
	Cluster   string   `json:"cluster"`
	Namespace string   `json:"namespace"`
	Names     []string `json:"names"`
}

// Grant derives the policy and role through [Derive], so a grant written for a
// request is the grant a converge run writes for the same binding.
func (r NamespaceReadRequest) Grant(l Layout) (Grant, error) {
	if l.ClusterAudienceBase == "" {
		return Grant{}, errors.New("the layout needs a cluster audience base")
	}
	if err := checkSecretNames(r.Names); err != nil {
		return Grant{}, err
	}
	doc, err := Derive(Request{
		Scope:    Scope{Mount: l.KVMount, Org: r.Org, Env: r.Env},
		Clusters: []Cluster{{ID: r.Cluster, Audience: l.ClusterAudience(r.Cluster)}},
		Bindings: []Binding{{Cluster: r.Cluster, Namespace: r.Namespace, Names: r.Names}},
	})
	if err != nil {
		return Grant{}, err
	}
	role := doc.Roles[0]
	return Grant{Policy: doc.Policies[0], RolePath: role.Path(), RoleData: role.Payload()}, nil
}

// Reader is one declared reader: who may read, and for how long.
type Reader struct {
	// Purpose names the grant family: env-<purpose>-<hash>.
	Purpose string `json:"purpose"`
	// Subject is the service account that logs in:
	// system:serviceaccount:<namespace>:<name>.
	Subject string `json:"subject"`
	// TokenTTL is the issued token's life ("15m").
	TokenTTL string `json:"token_ttl"`
	// TokenMaxTTL is its maximum. Default TokenTTL.
	TokenMaxTTL string `json:"token_max_ttl,omitempty"`
	// MaxNames bounds the names of one grant; zero is unbounded. At 1 the
	// grant is keyed by that name, one grant per secret, and its token
	// carries no default policy.
	MaxNames int `json:"max_names,omitempty"`
	// Expires, when set, is how long the store keeps the grant's policy.
	Expires string `json:"expires,omitempty"`
}

// PerName reports whether each secret name is its own grant.
func (r Reader) PerName() bool { return r.MaxNames == 1 }

// Validate reports why the declaration cannot describe a reader.
func (r Reader) Validate() error {
	var errs []error
	switch {
	case !purposeForm.MatchString(r.Purpose):
		errs = append(errs, fmt.Errorf("reader purpose %q is not a lowercase label", r.Purpose))
	case r.Purpose == PurposeCopy || r.Purpose == PurposeDestroy:
		errs = append(errs, fmt.Errorf("reader purpose %q is reserved", r.Purpose))
	}
	if !subjectForm.MatchString(r.Subject) {
		errs = append(errs, fmt.Errorf("reader %q: subject %q is not system:serviceaccount:<namespace>:<name>", r.Purpose, r.Subject))
	}
	if r.MaxNames < 0 {
		errs = append(errs, fmt.Errorf("reader %q: max_names is negative", r.Purpose))
	}
	for _, d := range []struct {
		what, v  string
		required bool
	}{{"token_ttl", r.TokenTTL, true}, {"token_max_ttl", r.TokenMaxTTL, false}, {"expires", r.Expires, false}} {
		if d.v == "" && !d.required {
			continue
		}
		if err := checkDuration(d.v); err != nil {
			errs = append(errs, fmt.Errorf("reader %q: %s: %w", r.Purpose, d.what, err))
		}
	}
	return errors.Join(errs...)
}

// ReadRequest lets a declared reader read exact names of one env.
type ReadRequest struct {
	Org   string   `json:"org"`
	Env   string   `json:"env"`
	Names []string `json:"names"`
}

// Grant derives the reader's policy and role.
func (r ReadRequest) Grant(l Layout, reader Reader) (Grant, error) {
	if err := reader.Validate(); err != nil {
		return Grant{}, err
	}
	scope := Scope{Mount: l.KVMount, Org: r.Org, Env: r.Env}
	if err := scope.Validate(); err != nil {
		return Grant{}, err
	}
	if err := checkSecretNames(r.Names); err != nil {
		return Grant{}, err
	}
	names := dedupe(r.Names)
	if reader.MaxNames > 0 && len(names) > reader.MaxNames {
		return Grant{}, fmt.Errorf("reader %q takes at most %d name(s), got %d", reader.Purpose, reader.MaxNames, len(names))
	}
	secret := ""
	if reader.PerName() {
		secret = names[0]
	}
	policy := Policy{Name: ReadGrantName(reader.Purpose, r.Org, r.Env, secret), TTL: reader.Expires}
	for _, n := range names {
		policy.Rules = append(policy.Rules, Rule{Path: scope.SecretPath(n), Capabilities: []string{"read"}})
	}
	policy.sort()
	maxTTL := reader.TokenMaxTTL
	if maxTTL == "" {
		maxTTL = reader.TokenTTL
	}
	return l.loginGrant(policy, reader.Subject, reader.TokenTTL, maxTTL, reader.PerName())
}

// CopyRequest copies the current secrets of one org's envs into another's.
type CopyRequest struct {
	// ID names the copy. It is the request's path, not body.
	ID      string `json:"-"`
	FromOrg string `json:"from_org"`
	ToOrg   string `json:"to_org"`
	// Envs maps each source env of FromOrg to its target env in ToOrg.
	Envs map[string]string `json:"envs"`
}

// Grant derives the copy's fixed five-rule-per-pair policy: list and read the
// source, list the target, mark and write it, and never read a target value.
//
// The orgs must differ, so no path is both a source and a target; every env id
// must be a canonical UUID; and no two sources may share a target.
func (r CopyRequest) Grant(l Layout, subject, expires string) (Grant, error) {
	switch {
	case r.ID == "":
		return Grant{}, errors.New("a copy needs an id")
	case r.FromOrg == r.ToOrg:
		return Grant{}, errors.New("a copy within one org is refused: a source would also be a target")
	case len(r.Envs) == 0:
		return Grant{}, errors.New("a copy needs at least one environment pair")
	}
	sources := make([]string, 0, len(r.Envs))
	for src := range r.Envs {
		sources = append(sources, src)
	}
	slices.Sort(sources)
	kv := Scope{Mount: l.KVMount}.kv()
	targets := map[string]bool{}
	policy := Policy{Name: CopyGrantName(r.ID), TTL: expires}
	for _, src := range sources {
		dst := r.Envs[src]
		if targets[dst] {
			return Grant{}, fmt.Errorf("two environments map to target %q", dst)
		}
		targets[dst] = true
		for _, side := range []Scope{{Mount: l.KVMount, Org: r.FromOrg, Env: src}, {Mount: l.KVMount, Org: r.ToOrg, Env: dst}} {
			if !uuidForm.MatchString(side.Env) {
				return Grant{}, fmt.Errorf("%q is not an environment id (a lowercase UUID)", side.Env)
			}
			if err := side.Validate(); err != nil {
				return Grant{}, err
			}
		}
		from := DefaultRoot + "/" + r.FromOrg + "/" + src
		to := DefaultRoot + "/" + r.ToOrg + "/" + dst
		policy.Rules = append(policy.Rules,
			Rule{Path: kv + "/metadata/" + from, Capabilities: []string{"list"}},
			Rule{Path: kv + "/data/" + from + "/*", Capabilities: []string{"read"}},
			Rule{Path: kv + "/metadata/" + to, Capabilities: []string{"list"}},
			Rule{Path: kv + "/metadata/" + to + "/*", Capabilities: []string{"create", "read", "update", "delete"}},
			Rule{Path: kv + "/data/" + to + "/*", Capabilities: []string{"create", "update"}},
		)
	}
	policy.sort()
	return l.loginGrant(policy, subject, CopyTokenTTL, CopyTokenMaxTTL, true)
}

// DestroyRequest permanently removes one env's secrets.
type DestroyRequest struct {
	Org string `json:"org"`
	Env string `json:"env"`
}

// Grant derives list and metadata-delete on that one env's directory, and no
// read of any value. The env id must be a canonical UUID.
func (r DestroyRequest) Grant(l Layout, subject, expires string) (Grant, error) {
	if !uuidForm.MatchString(r.Env) {
		return Grant{}, fmt.Errorf("%q is not an environment id (a lowercase UUID)", r.Env)
	}
	scope := Scope{Mount: l.KVMount, Org: r.Org, Env: r.Env}
	if err := scope.Validate(); err != nil {
		return Grant{}, err
	}
	dir := scope.kv() + "/metadata/" + DefaultRoot + "/" + r.Org + "/" + r.Env
	policy := Policy{Name: DestroyGrantName(r.Org, r.Env), TTL: expires, Rules: []Rule{
		{Path: dir, Capabilities: []string{"list"}},
		{Path: dir + "/*", Capabilities: []string{"delete"}},
	}}
	return l.loginGrant(policy, subject, DestroyTokenTTL, DestroyTokenMaxTTL, true)
}

// loginGrant pairs a policy with its role on the reader mount.
func (l Layout) loginGrant(policy Policy, subject, ttl, maxTTL string, noDefault bool) (Grant, error) {
	if !strings.HasPrefix(l.ReaderMount, MountPrefix) || !clusterIDForm.MatchString(l.ReaderMount) || l.ReaderAudience == "" {
		return Grant{}, fmt.Errorf("the layout needs a jwt-<cluster> reader mount and its audience, got %q", l.ReaderMount)
	}
	if !subjectForm.MatchString(subject) {
		return Grant{}, fmt.Errorf("subject %q is not system:serviceaccount:<namespace>:<name>", subject)
	}
	if policy.TTL != "" {
		if err := checkDuration(policy.TTL); err != nil {
			return Grant{}, fmt.Errorf("expires: %w", err)
		}
	}
	data := map[string]any{
		"role_type":       "jwt",
		"user_claim":      "sub",
		"bound_audiences": []string{l.ReaderAudience},
		"bound_subject":   subject,
		"token_policies":  []string{policy.Name},
		"token_ttl":       ttl,
		"token_max_ttl":   maxTTL,
	}
	if noDefault {
		data["token_no_default_policy"] = true
	}
	return Grant{Policy: policy, RolePath: "auth/" + l.ReaderMount + "/role/" + policy.Name, RoleData: data}, nil
}

// ReadGrantName is the name of a declared reader's policy and role:
// env-<purpose>-<32 hex> over (org, env, purpose), and over the secret name too
// for a per-name reader (secret is "" otherwise). A writer's client and the
// reader that logs in both build it here.
func ReadGrantName(purpose, org, env, secret string) string {
	parts := []string{org, env, purpose}
	if secret != "" {
		parts = append(parts, secret)
	}
	return "env-" + purpose + "-" + longHash(parts...)
}

// CopyGrantName is the name of one copy's policy and role.
func CopyGrantName(id string) string { return "env-" + PurposeCopy + "-" + longHash(id, PurposeCopy) }

// DestroyGrantName is the name of one env's destroy policy and role.
func DestroyGrantName(org, env string) string {
	return ReadGrantName(PurposeDestroy, org, env, "")
}

func longHash(parts ...string) string {
	sum := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	return hex.EncodeToString(sum[:])[:32]
}

func checkSecretNames(names []string) error {
	if len(names) == 0 {
		return errors.New("no names: delete the grant instead of granting nothing")
	}
	for _, n := range names {
		if len(n) > MaxNameLen || !ValidName(n) {
			return fmt.Errorf("%q is not a valid secret name", n)
		}
	}
	return nil
}

func checkDuration(v string) error {
	d, err := time.ParseDuration(v)
	if err != nil || d < time.Second {
		return fmt.Errorf("%q is not a duration of at least 1s", v)
	}
	return nil
}
