package runbookcloud

// The protojson shapes of the RunbooksService messages forge reads and sends:
// camelCase field names, enums by their value names, timestamps as RFC 3339.
// A field a newer control plane adds is ignored; an enum value forge does not
// know reads as the zero value.

import (
	"time"

	"github.com/reliant-labs/forge/pkg/runbook"
)

type wireListPagesRequest struct {
	OrgID     string  `json:"orgId"`
	ProjectID string  `json:"projectId,omitempty"`
	Kind      *string `json:"kind,omitempty"`
	PageSize  int     `json:"pageSize"`
	PageToken string  `json:"pageToken,omitempty"`
}

type wireBinds struct {
	Alerts   []string `json:"alerts"`
	Services []string `json:"services"`
	Issues   []string `json:"issues"`
	Envs     []string `json:"envs"`
}

type wireAuthor struct {
	Kind       string `json:"kind"`
	UserID     string `json:"userId"`
	Email      string `json:"email"`
	AgentRunID string `json:"agentRunId"`
	TokenID    string `json:"tokenId"`
}

type wireSources struct {
	IssueIDs []string `json:"issueIds,omitempty"`
	TraceIDs []string `json:"traceIds,omitempty"`
	PRURLs   []string `json:"prUrls,omitempty"`
	ChatIDs  []string `json:"chatIds,omitempty"`
}

type wireReview struct {
	ReviewerUserID string    `json:"reviewerUserId"`
	ReviewerEmail  string    `json:"reviewerEmail"`
	ReviewedAt     time.Time `json:"reviewedAt"`
	ContentHash    string    `json:"contentHash"`
}

type wireRevision struct {
	ID                     string      `json:"id"`
	PageID                 string      `json:"pageId"`
	Number                 int         `json:"number"`
	Content                string      `json:"content"`
	ContentHash            string      `json:"contentHash"`
	Author                 wireAuthor  `json:"author"`
	Sources                wireSources `json:"sources"`
	Message                string      `json:"message"`
	RevertedFromRevisionID string      `json:"revertedFromRevisionId"`
	Trust                  string      `json:"trust"`
	Review                 *wireReview `json:"review"`
	CreatedAt              time.Time   `json:"createdAt"`
}

type wirePage struct {
	ID          string       `json:"id"`
	OrgID       string       `json:"orgId"`
	ProjectID   string       `json:"projectId"`
	Name        string       `json:"name"`
	Description string       `json:"description"`
	Kind        string       `json:"kind"`
	Binds       wireBinds    `json:"binds"`
	Links       []string     `json:"links"`
	Revision    wireRevision `json:"revision"`
	CreatedAt   time.Time    `json:"createdAt"`
	UpdatedAt   time.Time    `json:"updatedAt"`
	ArchivedAt  *time.Time   `json:"archivedAt"`
	ArchiveNote string       `json:"archiveNote"`
}

type wireLogEntry struct {
	ID        string     `json:"id"`
	At        time.Time  `json:"at"`
	Op        string     `json:"op"`
	Subject   string     `json:"subject"`
	PageNames []string   `json:"pageNames"`
	Actor     wireAuthor `json:"actor"`
	Line      string     `json:"line"`
}

var (
	wireKinds = map[runbook.Kind]string{
		runbook.KindAlert:      "RUNBOOK_KIND_ALERT",
		runbook.KindService:    "RUNBOOK_KIND_SERVICE",
		runbook.KindDependency: "RUNBOOK_KIND_DEPENDENCY",
		runbook.KindPage:       "RUNBOOK_KIND_PAGE",
	}
	wireTrusts = map[string]Trust{
		"RUNBOOK_TRUST_UNREVIEWED": TrustUnreviewed,
		"RUNBOOK_TRUST_REVIEWED":   TrustReviewed,
	}
	wireAuthorKinds = map[string]string{
		"RUNBOOK_AUTHOR_KIND_MEMBER": AuthorMember,
		"RUNBOOK_AUTHOR_KIND_AGENT":  AuthorAgent,
	}
)

func kindWire(k runbook.Kind) string { return wireKinds[k] }

func kindOf(w string) runbook.Kind {
	for k, v := range wireKinds {
		if v == w {
			return k
		}
	}
	return runbook.KindPage
}

func (w wireAuthor) author() Author {
	return Author{Kind: wireAuthorKinds[w.Kind], UserID: w.UserID, Email: w.Email, AgentRunID: w.AgentRunID, TokenID: w.TokenID}
}

func (w wireSources) sources() Sources {
	return Sources(w)
}

func sourcesWire(s Sources) *wireSources {
	if s.Empty() {
		return nil
	}
	w := wireSources(s)
	return &w
}

func (w wireRevision) revision() Revision {
	r := Revision{
		ID: w.ID, PageID: w.PageID, Number: w.Number, Content: w.Content, ContentHash: w.ContentHash,
		Author: w.Author.author(), Sources: w.Sources.sources(), Message: w.Message,
		RevertedFrom: w.RevertedFromRevisionID, Trust: wireTrusts[w.Trust], CreatedAt: w.CreatedAt.UTC(),
	}
	if r.Trust == "" {
		// A revision with no trust state forge can read is not vouched for.
		r.Trust = TrustUnreviewed
	}
	if w.Review != nil && r.Trust == TrustReviewed {
		r.Review = &Review{
			ReviewerUserID: w.Review.ReviewerUserID, ReviewerEmail: w.Review.ReviewerEmail,
			ReviewedAt: w.Review.ReviewedAt.UTC(), ContentHash: w.Review.ContentHash,
		}
	}
	return r
}

func (w wirePage) page() Page {
	p := Page{
		ID: w.ID, Name: w.Name, Description: w.Description, Kind: kindOf(w.Kind),
		Binds: runbook.Binds{Alerts: w.Binds.Alerts, Services: w.Binds.Services, Issues: w.Binds.Issues, Envs: w.Binds.Envs},
		Links: nonNil(w.Links), Revision: w.Revision.revision(),
		CreatedAt: w.CreatedAt.UTC(), UpdatedAt: w.UpdatedAt.UTC(), ArchiveNote: w.ArchiveNote,
	}
	if w.ArchivedAt != nil && !w.ArchivedAt.IsZero() {
		at := w.ArchivedAt.UTC()
		p.ArchivedAt = &at
	}
	return p
}

func (w wireLogEntry) entry() LogEntry {
	return LogEntry{ID: w.ID, At: w.At.UTC(), Op: w.Op, Subject: w.Subject, PageNames: nonNil(w.PageNames), Actor: w.Actor.author(), Line: w.Line}
}
