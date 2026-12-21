// Package runbookcloudtest is a fake control plane serving the
// RunbooksService procedures forge calls, over Connect's JSON binding, for
// tests of internal/runbookcloud and of `forge runbook`. It keeps pages,
// revisions and the log in memory, and refuses the way the real service does
// (the Connect code plus the x-forge-error-reason header), so a test drives
// the real *cloud.Client end to end.
//
//forge:exclude-contract: test support, an in-memory fake of the control plane's RunbooksService that tests stand up; it is the substitute, not something to substitute
package runbookcloudtest

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/reliant-labs/forge/internal/cloud"
	"github.com/reliant-labs/forge/internal/runbookcloud"
	"github.com/reliant-labs/forge/pkg/runbook"
)

// Org and Project are the identity Client binds.
const (
	Org     = "org-1"
	Project = "shop"
)

// Refusal is an error every call answers with, instead of serving it.
type Refusal struct {
	Status  int
	Code    string
	Reason  string
	Message string
}

// CLILoginRefused is how a control plane that has not decided the runbooks
// scopes answers a CLI login (control-plane internal/auth
// cli_login_scopes.go).
func CLILoginRefused() *Refusal {
	return &Refusal{Status: http.StatusForbidden, Code: "permission_denied", Reason: runbookcloud.ReasonCLILoginNotAllowed,
		Message: "a CLI login cannot call this procedure: its runbooks scope is not in this server's forge yet; sign in to the web app to do it"}
}

// Server is the fake control plane.
type Server struct {
	*httptest.Server

	mu       sync.Mutex
	pages    map[string]*page
	log      []map[string]any
	refuse   *Refusal
	requests map[string][]map[string]any
	seq      int
	now      time.Time
}

type page struct {
	id       string
	revs     []map[string]any // oldest first
	archived bool
	// archivedAt and note are set by ArchivePage.
	archivedAt, note string
}

// New starts a fake control plane, closed when t ends.
func New(t testing.TB) *Server {
	t.Helper()
	s := &Server{pages: map[string]*page{}, requests: map[string][]map[string]any{}, now: time.Date(2026, 12, 7, 14, 2, 0, 0, time.UTC)}
	s.Server = httptest.NewServer(http.HandlerFunc(s.serve))
	t.Cleanup(s.Close)
	return s
}

// Client is a hosted runbook client of this server, calling it through a real
// *cloud.Client with a --token credential.
func (s *Server) Client() runbookcloud.Client {
	cc := cloud.NewClient(cloud.Endpoint{URL: s.URL}, cloud.Credential{Token: "rlat_testtoken", Source: cloud.SourceFlag, From: "--token"})
	return runbookcloud.Client{Caller: cc, OrgID: Org, ProjectID: Project}
}

// Refuse makes every later call answer r (nil serves again).
func (s *Server) Refuse(r *Refusal) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.refuse = r
}

// Requests are the bodies procedure (its method name, "PutPage") was called
// with, oldest first.
func (s *Server) Requests(method string) []map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.requests[method]
}

// Seed writes a page as a member would, returning its revision id.
func (s *Server) Seed(t testing.TB, content string) string {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	out, ref := s.put(map[string]any{"content": content, "message": "seed"})
	if ref != nil {
		t.Fatalf("seed: %s", ref.Message)
	}
	return out["page"].(map[string]any)["revision"].(map[string]any)["id"].(string)
}

// Hash is the content hash the server gives content.
func Hash(content string) string {
	sum := sha256.Sum256([]byte(content))
	return "sha256:" + hex.EncodeToString(sum[:])
}

func (s *Server) serve(w http.ResponseWriter, r *http.Request) {
	method := r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]
	var in map[string]any
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeRefusal(w, &Refusal{Status: http.StatusBadRequest, Code: "invalid_argument", Message: err.Error()})
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.requests[method] = append(s.requests[method], in)
	if s.refuse != nil {
		writeRefusal(w, s.refuse)
		return
	}
	if org, _ := in["orgId"].(string); org != Org {
		writeRefusal(w, &Refusal{Status: http.StatusNotFound, Code: "not_found", Message: "no such organization"})
		return
	}
	var (
		out map[string]any
		ref *Refusal
	)
	switch method {
	case "ListPages":
		out = s.listPages(in)
	case "GetPage":
		out, ref = s.getPage(in)
	case "ListRevisions":
		out, ref = s.listRevisions(in)
	case "PutPage":
		out, ref = s.put(in)
	case "ReviewRevision":
		out, ref = s.review(in)
	case "RevertPage":
		out, ref = s.revert(in)
	case "ArchivePage":
		out, ref = s.archive(in)
	case "ResolvePages":
		out = s.resolve(in)
	case "ListLog":
		out = s.listLog(in)
	default:
		writeRefusal(w, &Refusal{Status: http.StatusNotFound})
		return
	}
	if ref != nil {
		writeRefusal(w, ref)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(out)
}

func writeRefusal(w http.ResponseWriter, r *Refusal) {
	if r.Reason != "" {
		w.Header().Set(cloud.ReasonHeader, r.Reason)
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(r.Status)
	if r.Code == "" {
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]string{"code": r.Code, "message": r.Message})
}

func notFound(what string) *Refusal {
	return &Refusal{Status: http.StatusNotFound, Code: "not_found", Message: what}
}

func str(in map[string]any, key string) string {
	v, _ := in[key].(string)
	return v
}

// pageJSON is the RunbookPage message of p at its current revision, with
// content when withContent.
func (s *Server) pageJSON(name string, p *page, withContent bool) map[string]any {
	cur := p.revs[len(p.revs)-1]
	parsed, _ := runbook.Parse([]byte(cur["content"].(string)))
	rev := map[string]any{}
	for k, v := range cur {
		if k != "content" || withContent {
			rev[k] = v
		}
	}
	return map[string]any{
		"id": p.id, "orgId": Org, "projectId": Project, "name": name, "description": parsed.Description,
		"kind":  "RUNBOOK_KIND_" + strings.ToUpper(string(parsed.Kind)),
		"binds": map[string]any{"alerts": parsed.Binds.Alerts, "services": parsed.Binds.Services, "issues": parsed.Binds.Issues, "envs": parsed.Binds.Envs},
		"links": parsed.Links, "revision": rev,
		"createdAt": p.revs[0]["createdAt"], "updatedAt": cur["createdAt"],
	}
}

func (s *Server) names() []string {
	var names []string
	for n, p := range s.pages {
		if !p.archived {
			names = append(names, n)
		}
	}
	sort.Strings(names)
	return names
}

func (s *Server) listPages(in map[string]any) map[string]any {
	var pages []map[string]any
	for _, n := range s.names() {
		pj := s.pageJSON(n, s.pages[n], false)
		if k := str(in, "kind"); k != "" && pj["kind"] != k {
			continue
		}
		pages = append(pages, pj)
	}
	return map[string]any{"pages": pages}
}

func (s *Server) live(name string) (*page, *Refusal) {
	p, ok := s.pages[name]
	if !ok || p.archived {
		return nil, notFound("runbook page " + name)
	}
	return p, nil
}

func (s *Server) getPage(in map[string]any) (map[string]any, *Refusal) {
	p, ref := s.live(str(in, "name"))
	if ref != nil {
		return nil, ref
	}
	pj := s.pageJSON(str(in, "name"), p, true)
	if id := str(in, "revisionId"); id != "" {
		i := slices.IndexFunc(p.revs, func(r map[string]any) bool { return r["id"] == id })
		if i < 0 {
			return nil, notFound("runbook revision " + id)
		}
		pj["revision"] = p.revs[i]
	}
	return map[string]any{"page": pj}, nil
}

func (s *Server) listRevisions(in map[string]any) (map[string]any, *Refusal) {
	p, ref := s.live(str(in, "name"))
	if ref != nil {
		return nil, ref
	}
	var revs []map[string]any
	for i := len(p.revs) - 1; i >= 0; i-- {
		r := map[string]any{}
		for k, v := range p.revs[i] {
			if k != "content" || in["includeContent"] == true {
				r[k] = v
			}
		}
		revs = append(revs, r)
	}
	return map[string]any{"revisions": revs}, nil
}

var secretRe = regexp.MustCompile(`AKIA[0-9A-Z]{16}|-----BEGIN [A-Z ]*PRIVATE KEY-----`)

func (s *Server) newRevision(p *page, content, message string, sources any, revertedFrom map[string]any) map[string]any {
	s.seq++
	s.now = s.now.Add(time.Minute)
	rev := map[string]any{
		"id": fmt.Sprintf("rev-%d", s.seq), "pageId": p.id, "number": len(p.revs) + 1, "content": content,
		"contentHash": Hash(content), "author": map[string]any{"kind": "RUNBOOK_AUTHOR_KIND_MEMBER", "userId": "u-1", "email": "ada@example.com"},
		"message": message, "trust": "RUNBOOK_TRUST_UNREVIEWED", "createdAt": s.now.Format(time.RFC3339),
	}
	if sources != nil {
		rev["sources"] = sources
	}
	if revertedFrom != nil {
		rev["revertedFromRevisionId"] = revertedFrom["id"]
		if revertedFrom["trust"] == "RUNBOOK_TRUST_REVIEWED" {
			rev["trust"], rev["review"] = revertedFrom["trust"], revertedFrom["review"]
		}
	}
	p.revs = append(p.revs, rev)
	return rev
}

func (s *Server) appendLog(op, subject, name string) {
	s.seq++
	line := fmt.Sprintf("[%s] %s | %s | %s", s.now.Format("2006-01-02T15:04Z"), op, subject, name)
	s.log = append(s.log, map[string]any{
		"id": fmt.Sprintf("log-%d", s.seq), "at": s.now.Format(time.RFC3339), "op": op, "subject": subject,
		"pageNames": []string{name}, "actor": map[string]any{"kind": "RUNBOOK_AUTHOR_KIND_MEMBER", "email": "ada@example.com"}, "line": line,
	})
}

func (s *Server) put(in map[string]any) (map[string]any, *Refusal) {
	content := str(in, "content")
	for i, line := range strings.Split(content, "\n") {
		if secretRe.MatchString(line) {
			return nil, &Refusal{Status: http.StatusBadRequest, Code: "invalid_argument", Reason: runbookcloud.ReasonSecret,
				Message: fmt.Sprintf("line %d looks like a credential (aws-access-key): runbooks never hold secrets", i+1)}
		}
	}
	parsed, err := runbook.Parse([]byte(content))
	if err != nil {
		return nil, &Refusal{Status: http.StatusBadRequest, Code: "invalid_argument", Reason: runbookcloud.ReasonInvalidPage, Message: err.Error()}
	}
	base := str(in, "baseRevisionId")
	p, exists := s.pages[parsed.Name]
	op := "edit"
	switch {
	case base == "" && exists && !p.archived:
		return nil, &Refusal{Status: http.StatusConflict, Code: "already_exists", Message: "a runbook page with this name already exists in this project; edit it (base_revision_id) instead"}
	case base == "":
		s.seq++
		p = &page{id: fmt.Sprintf("page-%d", s.seq)}
		s.pages[parsed.Name] = p
		op = "create"
	case !exists || p.archived:
		return nil, notFound("runbook page " + parsed.Name)
	case p.revs[len(p.revs)-1]["id"] != base:
		return nil, &Refusal{Status: http.StatusConflict, Code: "aborted", Reason: runbookcloud.ReasonRevisionConflict,
			Message: "the page changed since you read it: it is now at revision " + p.revs[len(p.revs)-1]["id"].(string) + "; re-read it and apply your edit again"}
	}
	s.newRevision(p, content, str(in, "message"), in["sources"], nil)
	s.appendLog(op, "ada@example.com", parsed.Name)
	return map[string]any{"page": s.pageJSON(parsed.Name, p, true)}, nil
}

func (s *Server) findRevision(id string) (string, *page, map[string]any) {
	for n, p := range s.pages {
		for _, r := range p.revs {
			if r["id"] == id {
				return n, p, r
			}
		}
	}
	return "", nil, nil
}

func (s *Server) review(in map[string]any) (map[string]any, *Refusal) {
	name, p, rev := s.findRevision(str(in, "revisionId"))
	if rev == nil {
		return nil, notFound("runbook revision " + str(in, "revisionId"))
	}
	if rev["contentHash"] != str(in, "contentHash") {
		return nil, &Refusal{Status: http.StatusConflict, Code: "aborted", Reason: runbookcloud.ReasonHashMismatch,
			Message: "content_hash is not this revision's: review the content you read, by its own hash"}
	}
	if rev["trust"] != "RUNBOOK_TRUST_REVIEWED" {
		rev["trust"] = "RUNBOOK_TRUST_REVIEWED"
		rev["review"] = map[string]any{"reviewerUserId": "u-1", "reviewerEmail": "ada@example.com", "reviewedAt": s.now.Format(time.RFC3339), "contentHash": rev["contentHash"]}
		s.appendLog("review", "revision "+rev["id"].(string), name)
	}
	return map[string]any{"page": s.pageJSON(name, p, false), "revision": rev}, nil
}

func (s *Server) revert(in map[string]any) (map[string]any, *Refusal) {
	name := str(in, "name")
	p, ref := s.live(name)
	if ref != nil {
		return nil, ref
	}
	_, owner, target := s.findRevision(str(in, "revisionId"))
	if target == nil || owner != p {
		return nil, notFound("runbook revision " + str(in, "revisionId"))
	}
	if cur := p.revs[len(p.revs)-1]["id"]; cur != str(in, "baseRevisionId") {
		return nil, &Refusal{Status: http.StatusConflict, Code: "aborted", Reason: runbookcloud.ReasonRevisionConflict,
			Message: "the page changed since you read it: it is now at revision " + cur.(string) + "; re-read it and apply your edit again"}
	}
	s.newRevision(p, target["content"].(string), str(in, "message"), nil, target)
	s.appendLog("revert", "revision "+target["id"].(string), name)
	return map[string]any{"page": s.pageJSON(name, p, true)}, nil
}

func (s *Server) archive(in map[string]any) (map[string]any, *Refusal) {
	name := str(in, "name")
	p, ref := s.live(name)
	if ref != nil {
		return nil, ref
	}
	s.now = s.now.Add(time.Minute)
	p.archived, p.archivedAt, p.note = true, s.now.Format(time.RFC3339), str(in, "note")
	s.appendLog("archive", p.note, name)
	pj := s.pageJSON(name, p, false)
	pj["archivedAt"], pj["archiveNote"] = p.archivedAt, p.note
	return map[string]any{"page": pj}, nil
}

// Archived reports whether the page name was archived, and its note.
func (s *Server) Archived(name string) (bool, string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, ok := s.pages[name]
	if !ok {
		return false, ""
	}
	return p.archived, p.note
}

// Review marks the page's current revision reviewed, as a member holding
// runbooks:review would, returning the revision id.
func (s *Server) Review(t testing.TB, name string) string {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	p, ref := s.live(name)
	if ref != nil {
		t.Fatalf("review: %s", ref.Message)
	}
	rev := p.revs[len(p.revs)-1]
	if _, ref := s.review(map[string]any{"revisionId": rev["id"], "contentHash": rev["contentHash"]}); ref != nil {
		t.Fatalf("review: %s", ref.Message)
	}
	return rev["id"].(string)
}

func (s *Server) resolve(in map[string]any) map[string]any {
	q := runbook.Query{Alert: str(in, "alert"), Service: str(in, "service"), Issue: str(in, "issue"), Env: str(in, "env")}
	var pages []runbook.Page
	for _, n := range s.names() {
		p, _ := runbook.Parse([]byte(s.pages[n].revs[len(s.pages[n].revs)-1]["content"].(string)))
		pages = append(pages, p)
	}
	var out []map[string]any
	for _, m := range runbook.Resolve(pages, q) {
		out = append(out, map[string]any{"page": s.pageJSON(m.Page.Name, s.pages[m.Page.Name], true), "matched": m.On})
	}
	return map[string]any{"pages": out}
}

func (s *Server) listLog(in map[string]any) map[string]any {
	var entries []map[string]any
	for i := len(s.log) - 1; i >= 0; i-- {
		e := s.log[i]
		if name := str(in, "pageName"); name != "" && !slices.Contains(e["pageNames"].([]string), name) {
			continue
		}
		entries = append(entries, e)
	}
	return map[string]any{"entries": entries}
}
