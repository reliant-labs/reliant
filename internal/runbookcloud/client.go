// Package runbookcloud reads and writes a project's hosted runbook pages: the
// half of its runbooks members and agents write live on the control plane,
// without a pull request (docs/proposals/runbooks.md, sections 4, 8 and 9).
// The other half, repo pages under docs/runbooks/, is pkg/runbook's.
//
// It calls the control plane's controlplane.v1.RunbooksService by procedure
// name over Connect's JSON binding, with the request and reply shapes declared
// here, as every hosted forge command does (forge vendors none of the control
// plane's protos; see internal/cloud's Client). A page travels as its file:
// markdown with YAML frontmatter, the exact document a repo page holds, so a
// hosted page exports to the repo unchanged.
//
// Trust, authorship and sources are fields of a revision, never frontmatter:
// a revision is unreviewed until a member holding runbooks:review reviews it,
// and the review pins its content hash.
//
//forge:exclude-contract: a typed client over an injected Caller (*cloud.Client in the CLI, runbookcloudtest's fake server in tests); Caller is the seam every call goes through, so a Service over Client would be a second seam over the same calls
package runbookcloud

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/reliant-labs/forge/pkg/runbook"
)

// Control-plane procedures (control-plane proto/services/runbooks/v1).
const (
	ProcListPages      = "controlplane.v1.RunbooksService/ListPages"
	ProcGetPage        = "controlplane.v1.RunbooksService/GetPage"
	ProcListRevisions  = "controlplane.v1.RunbooksService/ListRevisions"
	ProcPutPage        = "controlplane.v1.RunbooksService/PutPage"
	ProcReviewRevision = "controlplane.v1.RunbooksService/ReviewRevision"
	ProcRevertPage     = "controlplane.v1.RunbooksService/RevertPage"
	ProcArchivePage    = "controlplane.v1.RunbooksService/ArchivePage"
	ProcResolvePages   = "controlplane.v1.RunbooksService/ResolvePages"
	ProcListLog        = "controlplane.v1.RunbooksService/ListLog"
)

// Bounds on the list walks: the control plane's own page-size maximums, and
// how many pages a walk reads before it stops and says so.
const (
	listPageSize     = 500
	revisionPageSize = 200
	logPageSize      = 500
	maxWalkPages     = 20
)

// Caller is what the client needs from a control-plane client. *cloud.Client
// satisfies it; tests substitute a fake server behind one.
type Caller interface {
	Call(ctx context.Context, procedure string, req, out any) error
}

// Client is one project's hosted runbook store.
type Client struct {
	Caller Caller
	// OrgID is the organization the pages belong to; the control plane
	// verifies the caller against it.
	OrgID string
	// ProjectID is the forge project's name (deploy_environments.project);
	// "" is the organization's project-less store.
	ProjectID string
}

// Trust is a hosted revision's trust state.
type Trust string

const (
	// TrustUnreviewed means no person has reviewed this content; verify before
	// acting on it.
	TrustUnreviewed Trust = "unreviewed"
	// TrustReviewed means a member holding runbooks:review reviewed exactly this
	// content.
	TrustReviewed Trust = "reviewed"
)

// Author kinds.
const (
	AuthorMember = "member"
	AuthorAgent  = "agent"
)

// Author is who wrote a revision.
type Author struct {
	// Kind is AuthorMember or AuthorAgent.
	Kind       string `json:"kind"`
	UserID     string `json:"user_id,omitempty"`
	Email      string `json:"email,omitempty"`
	AgentRunID string `json:"agent_run_id,omitempty"`
	TokenID    string `json:"token_id,omitempty"`
}

// Sources are what a revision was written from: the evidence a reader checks
// it against.
type Sources struct {
	IssueIDs []string `json:"issue_ids,omitempty"`
	TraceIDs []string `json:"trace_ids,omitempty"`
	PRURLs   []string `json:"pr_urls,omitempty"`
	ChatIDs  []string `json:"chat_ids,omitempty"`
}

// Empty reports whether s names nothing.
func (s Sources) Empty() bool {
	return len(s.IssueIDs)+len(s.TraceIDs)+len(s.PRURLs)+len(s.ChatIDs) == 0
}

// Review is a revision's review.
type Review struct {
	ReviewerUserID string    `json:"reviewer_user_id,omitempty"`
	ReviewerEmail  string    `json:"reviewer_email,omitempty"`
	ReviewedAt     time.Time `json:"reviewed_at"`
	ContentHash    string    `json:"content_hash"`
}

// Revision is one revision of a hosted page.
type Revision struct {
	ID     string `json:"id"`
	PageID string `json:"page_id,omitempty"`
	// Number is 1 for a page's first revision, then 2, 3, ...
	Number int `json:"number"`
	// Content is the page document; set by GetPage and ResolvePages, and by
	// ListRevisions with content.
	Content     string  `json:"content,omitempty"`
	ContentHash string  `json:"content_hash"`
	Author      Author  `json:"author"`
	Sources     Sources `json:"sources"`
	Message     string  `json:"message,omitempty"`
	// RevertedFrom is set on a revision RevertPage wrote: the revision it
	// restored.
	RevertedFrom string    `json:"reverted_from,omitempty"`
	Trust        Trust     `json:"trust"`
	Review       *Review   `json:"review,omitempty"`
	CreatedAt    time.Time `json:"created_at"`
}

// Page is a hosted page: its identity, the parsed frontmatter of its current
// revision, and that revision.
type Page struct {
	ID          string        `json:"id"`
	Name        string        `json:"name"`
	Description string        `json:"description"`
	Kind        runbook.Kind  `json:"kind"`
	Binds       runbook.Binds `json:"binds"`
	Links       []string      `json:"links"`
	Revision    Revision      `json:"revision"`
	CreatedAt   time.Time     `json:"created_at"`
	UpdatedAt   time.Time     `json:"updated_at"`
	ArchivedAt  *time.Time    `json:"archived_at,omitempty"`
	ArchiveNote string        `json:"archive_note,omitempty"`
}

// Trust is the trust state of the page's current revision.
func (p Page) Trust() Trust { return p.Revision.Trust }

// RunbookPage is p as a pkg/runbook page of the hosted store, its body read
// from the revision's content when the call carried it.
func (p Page) RunbookPage() runbook.Page {
	rp := runbook.Page{
		Name: p.Name, Description: p.Description, Kind: p.Kind, Binds: p.Binds, Links: p.Links,
		Store: runbook.StoreHosted,
	}
	if p.Revision.Content != "" {
		if parsed, err := runbook.Parse([]byte(p.Revision.Content)); err == nil {
			rp.Body = parsed.Body
		}
	}
	return rp
}

// Warning is something a write allowed but the writer should know.
type Warning struct {
	// Code is stable: "shadows_repo_page".
	Code    string `json:"code"`
	Message string `json:"message"`
}

// LogEntry is one line of a project's runbook log.
type LogEntry struct {
	ID string    `json:"id"`
	At time.Time `json:"at"`
	// Op is create, edit, review, revert or archive; later slices add more.
	Op        string   `json:"op"`
	Subject   string   `json:"subject,omitempty"`
	PageNames []string `json:"page_names"`
	Actor     Author   `json:"actor"`
	// Line is the entry in the log's fixed form:
	// "[2026-12-07T14:02Z] edit | issue 4f2a91 | alerts/error-rate".
	Line string `json:"line"`
}

// Resolved is one page a resolve matched.
type Resolved struct {
	Page Page `json:"page"`
	// Matched names the query keys the page binds: "alert", "service",
	// "issue".
	Matched []string `json:"matched"`
}

// ListOptions narrows ListPages.
type ListOptions struct {
	// Kind, when set, keeps pages of that kind.
	Kind runbook.Kind
}

// ListPages is the project's hosted index: every live page, without content,
// ordered by name.
func (c Client) ListPages(ctx context.Context, o ListOptions) ([]Page, error) {
	var pages []Page
	token := ""
	for walked := 0; ; walked++ {
		if walked == maxWalkPages {
			return nil, fmt.Errorf("the project has more than %d hosted runbook pages; forge reads at most that many", maxWalkPages*listPageSize)
		}
		in := wireListPagesRequest{OrgID: c.OrgID, ProjectID: c.ProjectID, PageSize: listPageSize, PageToken: token}
		if o.Kind != "" {
			k := kindWire(o.Kind)
			in.Kind = &k
		}
		var out struct {
			Pages         []wirePage `json:"pages"`
			NextPageToken string     `json:"nextPageToken"`
		}
		if err := c.call(ctx, ProcListPages, in, &out); err != nil {
			return nil, err
		}
		for _, w := range out.Pages {
			pages = append(pages, w.page())
		}
		if out.NextPageToken == "" {
			return pages, nil
		}
		token = out.NextPageToken
	}
}

// GetPage is one page with its current revision's content, or with the
// revision revisionID names.
func (c Client) GetPage(ctx context.Context, name, revisionID string) (Page, error) {
	in := struct {
		OrgID      string `json:"orgId"`
		ProjectID  string `json:"projectId,omitempty"`
		Name       string `json:"name"`
		RevisionID string `json:"revisionId,omitempty"`
	}{c.OrgID, c.ProjectID, name, revisionID}
	var out struct {
		Page wirePage `json:"page"`
	}
	if err := c.call(ctx, ProcGetPage, in, &out); err != nil {
		return Page{}, err
	}
	return out.Page.page(), nil
}

// ListRevisions is a page's history, newest first.
func (c Client) ListRevisions(ctx context.Context, name string, withContent bool) ([]Revision, error) {
	var revs []Revision
	token := ""
	for walked := 0; ; walked++ {
		if walked == maxWalkPages {
			return revs, nil // the newest maxWalkPages*revisionPageSize
		}
		in := struct {
			OrgID          string `json:"orgId"`
			ProjectID      string `json:"projectId,omitempty"`
			Name           string `json:"name"`
			IncludeContent bool   `json:"includeContent,omitempty"`
			PageSize       int    `json:"pageSize"`
			PageToken      string `json:"pageToken,omitempty"`
		}{c.OrgID, c.ProjectID, name, withContent, revisionPageSize, token}
		var out struct {
			Revisions     []wireRevision `json:"revisions"`
			NextPageToken string         `json:"nextPageToken"`
		}
		if err := c.call(ctx, ProcListRevisions, in, &out); err != nil {
			return nil, err
		}
		for _, w := range out.Revisions {
			revs = append(revs, w.revision())
		}
		if out.NextPageToken == "" {
			return revs, nil
		}
		token = out.NextPageToken
	}
}

// PutRequest is one write of a page.
type PutRequest struct {
	// Content is the page document: frontmatter, then the body.
	Content string
	// BaseRevisionID is the revision the caller edited; empty creates the
	// page. A stale one is refused (runbook_revision_conflict).
	BaseRevisionID string
	// Message says why, for the history.
	Message string
	Sources Sources
	// AgentRunID names the agent run writing it, when an agent is.
	AgentRunID string
}

// PutPage creates a page or writes a new, unreviewed revision of it.
func (c Client) PutPage(ctx context.Context, r PutRequest) (Page, []Warning, error) {
	in := struct {
		OrgID          string       `json:"orgId"`
		ProjectID      string       `json:"projectId,omitempty"`
		Content        string       `json:"content"`
		BaseRevisionID string       `json:"baseRevisionId,omitempty"`
		Message        string       `json:"message,omitempty"`
		Sources        *wireSources `json:"sources,omitempty"`
		AgentRunID     string       `json:"agentRunId,omitempty"`
	}{c.OrgID, c.ProjectID, r.Content, r.BaseRevisionID, r.Message, sourcesWire(r.Sources), r.AgentRunID}
	var out struct {
		Page     wirePage  `json:"page"`
		Warnings []Warning `json:"warnings"`
	}
	if err := c.call(ctx, ProcPutPage, in, &out); err != nil {
		return Page{}, nil, err
	}
	return out.Page.page(), out.Warnings, nil
}

// ReviewRevision marks a revision reviewed by the calling person, pinning
// contentHash: the hash of the content the reviewer read.
func (c Client) ReviewRevision(ctx context.Context, revisionID, contentHash string) (Page, Revision, error) {
	in := struct {
		OrgID       string `json:"orgId"`
		RevisionID  string `json:"revisionId"`
		ContentHash string `json:"contentHash"`
	}{c.OrgID, revisionID, contentHash}
	var out struct {
		Page     wirePage     `json:"page"`
		Revision wireRevision `json:"revision"`
	}
	if err := c.call(ctx, ProcReviewRevision, in, &out); err != nil {
		return Page{}, Revision{}, err
	}
	return out.Page.page(), out.Revision.revision(), nil
}

// RevertPage makes revisionID's content current again, as a new revision on
// top of baseRevisionID (the page's current revision as the caller saw it).
func (c Client) RevertPage(ctx context.Context, name, revisionID, baseRevisionID, message string) (Page, error) {
	in := struct {
		OrgID          string `json:"orgId"`
		ProjectID      string `json:"projectId,omitempty"`
		Name           string `json:"name"`
		RevisionID     string `json:"revisionId"`
		BaseRevisionID string `json:"baseRevisionId"`
		Message        string `json:"message,omitempty"`
	}{c.OrgID, c.ProjectID, name, revisionID, baseRevisionID, message}
	var out struct {
		Page wirePage `json:"page"`
	}
	if err := c.call(ctx, ProcRevertPage, in, &out); err != nil {
		return Page{}, err
	}
	return out.Page.page(), nil
}

// ArchivePage hides a page and frees its name; its revisions are kept. note
// says why, or where the page went ("promoted to docs/runbooks/x.md").
func (c Client) ArchivePage(ctx context.Context, name, note string) (Page, error) {
	in := struct {
		OrgID     string `json:"orgId"`
		ProjectID string `json:"projectId,omitempty"`
		Name      string `json:"name"`
		Note      string `json:"note,omitempty"`
	}{c.OrgID, c.ProjectID, name, note}
	var out struct {
		Page wirePage `json:"page"`
	}
	if err := c.call(ctx, ProcArchivePage, in, &out); err != nil {
		return Page{}, err
	}
	return out.Page.page(), nil
}

// ResolvePages is the binding query over the hosted store: the live pages
// bound to q's alert, service or issue, narrowed by its env, each with its
// content. q.Issue is sent as both an issue id and a fingerprint: a page may
// bind either.
func (c Client) ResolvePages(ctx context.Context, q runbook.Query) ([]Resolved, error) {
	in := struct {
		OrgID            string `json:"orgId"`
		ProjectID        string `json:"projectId,omitempty"`
		Alert            string `json:"alert,omitempty"`
		Service          string `json:"service,omitempty"`
		Issue            string `json:"issue,omitempty"`
		IssueFingerprint string `json:"issueFingerprint,omitempty"`
		Env              string `json:"env,omitempty"`
	}{c.OrgID, c.ProjectID, strings.TrimSpace(q.Alert), strings.TrimSpace(q.Service), strings.TrimSpace(q.Issue), strings.TrimSpace(q.Issue), strings.TrimSpace(q.Env)}
	var out struct {
		Pages []struct {
			Page    wirePage `json:"page"`
			Matched []string `json:"matched"`
		} `json:"pages"`
	}
	if err := c.call(ctx, ProcResolvePages, in, &out); err != nil {
		return nil, err
	}
	res := make([]Resolved, 0, len(out.Pages))
	for _, r := range out.Pages {
		res = append(res, Resolved{Page: r.Page.page(), Matched: nonNil(r.Matched)})
	}
	return res, nil
}

// ListLog returns the newest limit entries of the project's runbook log,
// newest first; pageName, when set, keeps those naming that page.
func (c Client) ListLog(ctx context.Context, pageName string, limit int) ([]LogEntry, error) {
	if limit < 1 {
		return nil, errors.New("the log limit must be at least 1")
	}
	var entries []LogEntry
	token := ""
	for walked := 0; walked < maxWalkPages && len(entries) < limit; walked++ {
		size := min(limit-len(entries), logPageSize)
		in := struct {
			OrgID     string `json:"orgId"`
			ProjectID string `json:"projectId,omitempty"`
			PageName  string `json:"pageName,omitempty"`
			PageSize  int    `json:"pageSize"`
			PageToken string `json:"pageToken,omitempty"`
		}{c.OrgID, c.ProjectID, pageName, size, token}
		var out struct {
			Entries       []wireLogEntry `json:"entries"`
			NextPageToken string         `json:"nextPageToken"`
		}
		if err := c.call(ctx, ProcListLog, in, &out); err != nil {
			return nil, err
		}
		for _, w := range out.Entries {
			entries = append(entries, w.entry())
		}
		if out.NextPageToken == "" {
			break
		}
		token = out.NextPageToken
	}
	if len(entries) > limit {
		entries = entries[:limit]
	}
	return entries, nil
}

func (c Client) call(ctx context.Context, procedure string, req, out any) error {
	if c.Caller == nil {
		return errors.New("no control-plane client for hosted runbooks")
	}
	return c.Caller.Call(ctx, procedure, req, out)
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}
