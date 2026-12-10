// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"golang.org/x/net/publicsuffix"

	"github.com/reliant-labs/reliant/internal/store"
)

// FirstPartySources is the org's own domains and repos: where a SOURCED
// claim's evidence must be. A person or an agent sets them, and the record
// says which; revision 0 is none set.
type FirstPartySources struct {
	OrgID string
	// Domains are bare lower-cased hosts ("example.com"); each covers its
	// subdomains.
	Domains []string
	// Repos are "host/owner/" or "host/owner/repo/" prefixes on github.com,
	// gitlab.com or bitbucket.org, lower-cased.
	Repos []string
	// ProductNames are the org's own product names ("Acme", "Acme Cloud"):
	// claim checks treat a quantity in a sentence naming anything else as
	// someone else's.
	ProductNames []string
	Revision     int32
	// UpdatedBy is the person, or the person an agent acted for.
	UpdatedBy string
	// UpdatedByKind is who wrote the latest revision; "" when none is set.
	UpdatedByKind WrittenBy
	// UpdatedChatID is the agent's chat, when an agent wrote it from one.
	UpdatedChatID string
	// ConfirmedByPerson marks an agent's revision that changed lists a
	// person set, after the person said yes in the agent's chat.
	ConfirmedByPerson bool
	UpdatedAt         time.Time
}

// Empty reports whether the org has named no first-party domain or repo:
// nothing can be SOURCED. Product names alone are no evidence.
func (f FirstPartySources) Empty() bool { return len(f.Domains) == 0 && len(f.Repos) == 0 }

// UpdateFirstPartySourcesInput is the input to
// Service.UpdateFirstPartySources: the lists replace the stored ones.
type UpdateFirstPartySourcesInput struct {
	// ExpectedRevision is the revision read; 0 when the org has none yet.
	ExpectedRevision int32
	Domains          []string
	Repos            []string
	ProductNames     []string
	// ConfirmedByPerson is an agent's: the person said yes, in the agent's
	// chat, to changing lists a person set. Only an agent with a chat may
	// send it (the save_gtm_first_party_sources tool).
	ConfirmedByPerson bool
}

// The first-party lists, as PersonWrittenError names them.
const (
	FieldDomains      PositioningField = "domains"
	FieldRepos        PositioningField = "repos"
	FieldProductNames PositioningField = "product_names"
)

// MaxFirstPartySources caps each of the domain and repo lists.
const MaxFirstPartySources = 50

// MaxProductNames caps the product names, and maxProductNameLen each one.
const (
	MaxProductNames   = 20
	maxProductNameLen = 100
)

// GetFirstPartySources returns the org's own domains and repos; revision 0,
// with empty lists, when none are set.
func (s *service) GetFirstPartySources(ctx context.Context, actor Actor) (FirstPartySources, error) {
	if err := s.admit(ctx, actor); err != nil {
		return FirstPartySources{}, err
	}
	return s.firstPartySources(ctx, actor.OrgID)
}

func (s *service) firstPartySources(ctx context.Context, orgID string) (FirstPartySources, error) {
	row, err := s.store.GetFirstPartySources(ctx, orgID)
	if errors.Is(err, ErrNotFound) {
		return FirstPartySources{OrgID: orgID, Domains: []string{}, Repos: []string{}, ProductNames: []string{}}, nil
	}
	if err != nil {
		return FirstPartySources{}, err
	}
	return firstPartySourcesFromRow(row), nil
}

// UpdateFirstPartySources replaces the org's own domains and repos,
// recording who wrote them. A person and an agent alike may: they decide
// what a SOURCED fact's evidence may rest on, so the record says whether an
// agent set them (and in which chat), and a person sees that on Positioning
// & facts and can change or clear them. An agent sets lists that are empty
// or that an agent set; changing a non-empty list a person set needs that
// person's yes in the agent's chat (ConfirmedByPerson), as the positioning
// does.
func (s *service) UpdateFirstPartySources(ctx context.Context, actor Actor, in UpdateFirstPartySourcesInput) (FirstPartySources, error) {
	if err := s.admit(ctx, actor); err != nil {
		return FirstPartySources{}, err
	}
	if in.ConfirmedByPerson && (actor.Person() || actor.ChatID == "") {
		return FirstPartySources{}, invalid("confirmed_by_person", "only the agent tool, in a chat the person attends, can say the person said yes; no person is present behind an access token")
	}
	if in.ExpectedRevision < 0 {
		return FirstPartySources{}, invalid("expected_revision", "0 or more")
	}
	domains, err := normalizeList("domains", in.Domains, normalizeDomain)
	if err != nil {
		return FirstPartySources{}, err
	}
	repos, err := normalizeList("repos", in.Repos, normalizeRepo)
	if err != nil {
		return FirstPartySources{}, err
	}
	names, err := normalizeProductNames(in.ProductNames)
	if err != nil {
		return FirstPartySources{}, err
	}
	org := actor.OrgID
	row := &store.GtmFirstPartySource{
		OrgID: org, Domains: domains, Repos: repos, ProductNames: names,
		UpdatedBy: actor.UserID, UpdatedByKind: string(actor.writtenBy()), UpdatedAt: s.now(),
	}
	if !actor.Person() {
		row.UpdatedChatID = actor.ChatID
	}
	current := func() (int32, error) {
		cur, err := s.store.GetFirstPartySources(ctx, org)
		if errors.Is(err, ErrNotFound) {
			return 0, nil
		}
		if err != nil {
			return 0, err
		}
		return cur.Revision, nil
	}
	var out FirstPartySources
	err = s.store.InTx(ctx, func(ctx context.Context) error {
		fields, err := s.personSetLists(ctx, org, in.ExpectedRevision, row)
		if err != nil {
			return err
		}
		if !actor.Person() {
			if len(fields) > 0 && !in.ConfirmedByPerson {
				return &PersonWrittenError{Fields: fields}
			}
			// The yes is recorded only where it was needed.
			row.ConfirmedByPerson = len(fields) > 0
		}
		if in.ExpectedRevision == 0 {
			row.Revision = 1
			err = s.store.CreateFirstPartySources(ctx, row)
		} else {
			err = s.store.UpdateFirstPartySources(ctx, row, in.ExpectedRevision)
		}
		if err != nil {
			return s.writeErr(err, org, in.ExpectedRevision, current)
		}
		out, err = s.firstPartySources(ctx, org)
		return err
	})
	return out, err
}

// personSetLists carries forward each unchanged list's ownership for agent
// saves and returns the non-empty person-owned lists being changed. A stale
// revision is a conflict before any ownership information is returned.
func (s *service) personSetLists(ctx context.Context, org string, expectedRevision int32, next *store.GtmFirstPartySource) ([]PositioningField, error) {
	next.DomainsWrittenBy = next.UpdatedByKind
	next.ReposWrittenBy = next.UpdatedByKind
	next.ProductNamesWrittenBy = next.UpdatedByKind
	cur, err := s.store.GetFirstPartySources(ctx, org)
	switch {
	case errors.Is(err, ErrNotFound):
		if expectedRevision != 0 {
			return nil, conflict(org, expectedRevision, 0)
		}
		return nil, nil
	case err != nil:
		return nil, err
	case cur.Revision != expectedRevision:
		return nil, conflict(org, expectedRevision, cur.Revision)
	}
	var fields []PositioningField
	for _, l := range []struct {
		field     PositioningField
		cur, next []string
		owner     string
		nextOwner *string
	}{
		{FieldDomains, cur.Domains, next.Domains, cur.DomainsWrittenBy, &next.DomainsWrittenBy},
		{FieldRepos, cur.Repos, next.Repos, cur.ReposWrittenBy, &next.ReposWrittenBy},
		{FieldProductNames, cur.ProductNames, next.ProductNames, cur.ProductNamesWrittenBy, &next.ProductNamesWrittenBy},
	} {
		owner := l.owner
		if WrittenBy(owner) != WrittenByAgent {
			owner = string(WrittenByPerson) // Unknown authorship fails closed.
		}
		if slices.Equal(l.cur, l.next) {
			if WrittenBy(next.UpdatedByKind) == WrittenByAgent {
				*l.nextOwner = owner
			}
		} else if len(l.cur) > 0 && WrittenBy(owner) == WrittenByPerson {
			fields = append(fields, l.field)
		}
	}
	return fields, nil
}

// normalizeList normalizes each entry with norm, drops duplicates and
// empties, and caps the list.
func normalizeList(field string, in []string, norm func(string) (string, error)) ([]string, error) {
	out := []string{}
	for _, v := range in {
		if strings.TrimSpace(v) == "" {
			continue
		}
		n, err := norm(v)
		if err != nil {
			return nil, invalid(field, fmt.Sprintf("%q: %s", clip(v, 100), err))
		}
		if !slices.Contains(out, n) {
			out = append(out, n)
		}
	}
	if len(out) > MaxFirstPartySources {
		return nil, invalid(field, fmt.Sprintf("at most %d", MaxFirstPartySources))
	}
	return out, nil
}

// normalizeProductNames is the product names as stored: spacing collapsed,
// each with a letter and at most maxProductNameLen long, each once ignoring
// case (the first spelling kept), at most MaxProductNames.
func normalizeProductNames(in []string) ([]string, error) {
	out := []string{}
	for _, v := range in {
		n := strings.Join(strings.Fields(v), " ")
		switch {
		case n == "":
			continue
		case utf8.RuneCountInString(n) > maxProductNameLen:
			return nil, invalid("product_names", fmt.Sprintf("%q: at most %d characters", clip(n, 40), maxProductNameLen))
		case !strings.ContainsFunc(n, unicode.IsLetter):
			return nil, invalid("product_names", fmt.Sprintf("%q: a name, with a letter in it", n))
		case slices.ContainsFunc(out, func(o string) bool { return strings.EqualFold(o, n) }):
			continue
		}
		out = append(out, n)
	}
	if len(out) > MaxProductNames {
		return nil, invalid("product_names", fmt.Sprintf("at most %d", MaxProductNames))
	}
	return out, nil
}

var (
	reHostname = regexp.MustCompile(`^(?:[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z][a-z0-9-]{1,62}$`)
	reRepoPart = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,99}$`)
	// reSHA is a full commit SHA, lower-case as the hosts write it.
	reSHA = regexp.MustCompile(`^[0-9a-f]{40}$`)
	// Line fragments: GitHub's L10 / L10-L20, GitLab's L10 / L10-20,
	// Bitbucket's lines-10 / lines-10:20.
	reGitHubLines    = regexp.MustCompile(`^L\d+(?:-L\d+)?$`)
	reGitLabLines    = regexp.MustCompile(`^L\d+(?:-\d+)?$`)
	reBitbucketLines = regexp.MustCompile(`^lines-\d+(?::\d+)?$`)
)

// repoHosts are the hosts a first-party repo may be on.
var repoHosts = []string{"github.com", "gitlab.com", "bitbucket.org"}

// stripScheme drops a leading http(s):// and trailing slashes, lower-cased.
func stripScheme(v string) string {
	v = strings.ToLower(strings.TrimSpace(v))
	v = strings.TrimPrefix(strings.TrimPrefix(v, "https://"), "http://")
	return strings.TrimRight(v, "/")
}

// normalizeDomain is a first-party domain as stored: a bare lower-cased
// host, not an IP address and not a code host (repos are listed apart).
func normalizeDomain(v string) (string, error) {
	d := strings.TrimSuffix(stripScheme(v), ".")
	switch {
	case strings.ContainsAny(d, "/@:?#*"):
		return "", errors.New("a bare host, like example.com")
	case net.ParseIP(d) != nil:
		return "", errors.New("an IP address is not a domain")
	case len(d) > 253 || !reHostname.MatchString(d):
		return "", errors.New("not a host name")
	case codeHost(d):
		return "", errors.New("a code host is not a first-party domain; list the repo under repos")
	}
	// A public suffix (com, co.uk, github.io, vercel.app) is many orgs'
	// domain, never one's: a subdomain of it can be.
	if ps, _ := publicsuffix.PublicSuffix(d); ps == d {
		return "", errors.New("a public suffix, like co.uk or github.io, is not one org's domain; list your own name under it")
	}
	return d, nil
}

// normalizeRepo is a first-party repo as stored: "host/owner/" or
// "host/owner/repo/" (GitLab: any group depth) on a known code host,
// lower-cased, with a trailing slash so "acme" never matches "acme-evil".
func normalizeRepo(v string) (string, error) {
	parts := strings.Split(stripScheme(v), "/")
	host := parts[0]
	if !slices.Contains(repoHosts, host) {
		return "", errors.New("a repo on github.com, gitlab.com or bitbucket.org, like github.com/acme/ or github.com/acme/app")
	}
	path := parts[1:]
	maxDepth := 2
	if host == "gitlab.com" {
		maxDepth = 5
	}
	if len(path) == 0 || len(path) > maxDepth {
		return "", errors.New("an owner, or an owner and a repo, like github.com/acme/ or github.com/acme/app")
	}
	for _, p := range path {
		if !reRepoPart.MatchString(p) || p == "." || p == ".." || p == "-" {
			return "", errors.New("not a repo path")
		}
	}
	return host + "/" + strings.Join(path, "/") + "/", nil
}

// codeHost reports whether host serves repos, gists or raw repo files:
// GitHub, any GitLab, Bitbucket and their gist and raw hosts.
func codeHost(host string) bool {
	for _, h := range []string{"github.com", "githubusercontent.com", "bitbucket.org"} {
		if host == h || strings.HasSuffix(host, "."+h) {
			return true
		}
	}
	return gitLabHost(host)
}

// gitLabHost reports whether host is GitLab's or a self-hosted GitLab
// ("gitlab.example.com", "code.gitlab.example.com").
func gitLabHost(host string) bool {
	first, _, _ := strings.Cut(host, ".")
	return host == "gitlab.com" || strings.HasSuffix(host, ".gitlab.com") || first == "gitlab" || strings.Contains(host, ".gitlab.")
}

// cleanPath reports whether u's path, decoded, is what it says: no "." or
// ".." segment (url.Parse decodes %2e), no encoded slash or backslash that
// would move a segment boundary, and path.Clean of it is itself (one
// trailing slash allowed). A link that walks out of a listed repo or domain
// path ("…/blob/<sha>/../../../evil/…") is not first-party evidence.
func cleanPath(u *url.URL) bool {
	raw := strings.ToLower(u.EscapedPath())
	if strings.Contains(raw, "%2f") || strings.Contains(raw, "%5c") || strings.Contains(u.Path, `\`) {
		return false
	}
	p := u.Path
	if p == "" {
		return true
	}
	for _, seg := range strings.Split(p, "/") {
		if seg == "." || seg == ".." {
			return false
		}
	}
	trimmed := p
	if len(p) > 1 {
		trimmed = strings.TrimSuffix(p, "/")
	}
	return path.Clean(trimmed) == trimmed
}

// repoPermalink is the repo a commit-pinned blob permalink with a line
// range points into ("github.com/acme/app/"), or false for any other link
// on a code host: a branch, a tag, blame, a wiki, a gist, a raw file.
func repoPermalink(host string, u *url.URL) (string, bool) {
	if u.RawQuery != "" {
		return "", false
	}
	segs := strings.Split(strings.Trim(u.Path, "/"), "/")
	repo := func(n int) string { return host + "/" + strings.ToLower(strings.Join(segs[:n], "/")) + "/" }
	switch {
	case host == "github.com" || host == "www.github.com":
		// owner/repo/blob/<sha>/path#L10-L20
		if len(segs) >= 5 && segs[2] == "blob" && reSHA.MatchString(segs[3]) && reGitHubLines.MatchString(u.Fragment) {
			return "github.com/" + strings.ToLower(segs[0]+"/"+segs[1]) + "/", true
		}
	case host == "bitbucket.org":
		// owner/repo/src/<sha>/path#lines-10:20
		if len(segs) >= 5 && segs[2] == "src" && reSHA.MatchString(segs[3]) && reBitbucketLines.MatchString(u.Fragment) {
			return repo(2), true
		}
	case gitLabHost(host):
		// group[/subgroup…]/project/-/blob/<sha>/path#L10-20
		i := slices.Index(segs, "-")
		if i >= 2 && len(segs) >= i+4 && segs[i+1] == "blob" && reSHA.MatchString(segs[i+2]) && reGitLabLines.MatchString(u.Fragment) {
			return repo(i), true
		}
	}
	return "", false
}

// checkSourcedEvidence is checkSourced against orgID's first-party sources,
// read only for a SOURCED row.
func (s *service) checkSourcedEvidence(ctx context.Context, orgID string, row *store.GtmClaim) error {
	if ClaimStatus(row.Status) != ClaimSourced {
		return nil
	}
	src, err := s.firstPartySources(ctx, orgID)
	if err != nil {
		return err
	}
	return checkSourced(row, src)
}

// checkSourced is a SOURCED claim's evidence rule, for anyone who sets or
// keeps it: first-party evidence of a known kind, with the words quoted
// from it, at an https URL on the org's own sources (src). A docs, product
// or pricing page is on one of its domains; code is a permalink pinned to a
// full commit SHA, with a line range, under one of its repos. Any other link
// on a code host (a branch, blame, a wiki, a gist) is refused whatever its
// kind. With no sources set, nothing is SOURCED.
func checkSourced(row *store.GtmClaim, src FirstPartySources) error {
	if ClaimStatus(row.Status) != ClaimSourced {
		return nil
	}
	kind := ClaimSourceKind(row.SourceKind)
	switch {
	case row.SourceURL == "":
		return invalid("source_url", "a sourced claim needs its evidence URL")
	case !slices.Contains(sourcedKinds, kind):
		return invalid("source_kind", "a sourced claim needs CODE, DOCS, PRICING_CATALOG or PRODUCT_PAGE evidence")
	case strings.TrimSpace(row.Excerpt) == "":
		return invalid("excerpt", "a sourced claim needs the words quoted from its evidence")
	case src.Empty():
		return ErrNoFirstPartySources
	}
	u, err := url.Parse(row.SourceURL)
	if err != nil || !strings.EqualFold(u.Scheme, "https") || u.Opaque != "" {
		return invalid("source_url", "a sourced claim's evidence URL must be https")
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	switch {
	case u.User != nil:
		return invalid("source_url", "evidence URL must not carry a user name or password")
	case host == "" || u.Port() != "":
		return invalid("source_url", "evidence URL must name a host, and no port")
	case net.ParseIP(host) != nil:
		return invalid("source_url", "evidence URL must be on a first-party domain, not an IP address")
	case !cleanPath(u):
		return invalid("source_url", "evidence URL's path must be plain: no . or .. segments (encoded or not), encoded slashes, backslashes or doubled slashes")
	}
	if codeHost(host) {
		repo, ok := repoPermalink(host, u)
		switch {
		case !ok:
			return invalid("source_url", "a link into a repo must be a permalink pinned to a full commit SHA, with a line range (…/blob/<40-hex sha>/path#L10-L20); a branch, blame, wiki or gist link is not evidence")
		case kind != ClaimSourceCode:
			return invalid("source_kind", "a repo permalink is CODE evidence")
		case !slices.ContainsFunc(src.Repos, func(r string) bool { return strings.HasPrefix(repo, r) }):
			return invalid("source_url", "the repo is not one of your first-party repos (Positioning & facts)")
		}
		return nil
	}
	switch {
	case kind == ClaimSourceCode:
		return invalid("source_url", "CODE evidence must be a commit-pinned permalink into one of your first-party repos")
	case !slices.ContainsFunc(src.Domains, func(d string) bool { return host == d || strings.HasSuffix(host, "."+d) }):
		return invalid("source_url", "the page is not on one of your first-party domains (Positioning & facts)")
	}
	return nil
}

func firstPartySourcesFromRow(r *store.GtmFirstPartySource) FirstPartySources {
	return FirstPartySources{
		OrgID:             r.OrgID,
		Domains:           append([]string{}, r.Domains...),
		Repos:             append([]string{}, r.Repos...),
		ProductNames:      append([]string{}, r.ProductNames...),
		Revision:          r.Revision,
		UpdatedBy:         r.UpdatedBy,
		UpdatedByKind:     WrittenBy(r.UpdatedByKind),
		UpdatedChatID:     r.UpdatedChatID,
		ConfirmedByPerson: r.ConfirmedByPerson,
		UpdatedAt:         r.UpdatedAt,
	}
}
