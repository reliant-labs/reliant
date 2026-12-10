package hosteduse

import (
	"context"
	"encoding/hex"
	"errors"
	"path"
	"regexp"
	"strings"
	"time"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/workflow/workflowref"
)

// Redeem atomically consumes an exact, unexpired ticket and returns only trusted
// metadata. Authentication belongs to the internal transport before this call.
// Denials are deliberately indistinguishable; digest/grant mismatches do not
// consume the ticket. The DB rechecks current active run ownership at consume.
func Redeem(ctx context.Context, store Store, req RedeemRequest) (*Metadata, error) {
	digest, err := hex.DecodeString(req.RequestSHA256)
	if err != nil || len(digest) != 32 || strings.ToLower(req.RequestSHA256) != req.RequestSHA256 || req.TicketID == "" || len(req.TicketID) > 256 || len(req.GrantID) > 256 {
		return nil, errors.New("hosted HTTP ticket denied")
	}
	if err = ctx.Err(); err != nil {
		return nil, errors.New("hosted HTTP ticket denied")
	}
	t, err := store.RedeemHostedHTTPActionTicket(ctx, req.TicketID, req.GrantID, req.RequestSHA256)
	if err != nil {
		return nil, errors.New("hosted HTTP ticket redemption unavailable")
	}
	if t == nil || !t.ExpiresAt.After(time.Now()) {
		return nil, errors.New("hosted HTTP ticket denied")
	}
	m := &Metadata{OwnerUserID: t.OwnerUserID, ProjectID: t.ProjectID, WorkflowID: t.WorkflowID, WorkflowName: t.WorkflowName, NodeID: t.NodeID, RunID: t.WorkflowID, ExpiresAt: t.ExpiresAt}
	if t.GrantID != "" {
		return m, nil
	}
	// A secret-resolve ticket: the controller matches the secret's access
	// entry against the definition the run is running, so it is told which,
	// from the run's own record. A run that recorded none, or one recorded
	// before shadowing was, cannot be matched to the entry it was allowed
	// under, and the ticket is denied (it is already spent).
	p, err := store.GetRunDefinitionProvenance(ctx, t.WorkflowID)
	if err != nil {
		return nil, errors.New("hosted HTTP ticket redemption unavailable")
	}
	if !runIdentity(m, p) {
		return nil, errors.New("hosted HTTP ticket denied")
	}
	return m, nil
}

// runIdentity adds the run's definition identity to m, and reports false when
// the run has none to give (no recorded source, or one recorded before the
// shadow marks existed).
func runIdentity(m *Metadata, p *core.RunDefinitionProvenance) bool {
	if p == nil || !p.Recorded || !p.ShadowKnown {
		return false
	}
	// Only a project file standing in for an account workflow is a shadow: an
	// account root that passed over a project file is what an entry allowed to
	// the name expects.
	children := p.ShadowedChildren
	shadowed := children || (p.Source == string(workflowref.SourceProject) && p.Shadowed != "")
	m.Shadowed, m.ChildrenShadowed = &shadowed, &children
	// Without a root the controller can name, only an entry that binds no
	// source can match, and only while nothing is shadowed.
	switch p.Source {
	case string(workflowref.SourceUser):
		if p.DraftID == "" || !validRootRef(p.DraftID) {
			return true
		}
		m.RootSource, m.RootRef = RootSourceAccount, p.DraftID
	case string(workflowref.SourceProject):
		ref := projectRootRef(p.Path)
		if ref == "" {
			return true
		}
		m.RootSource, m.RootRef, m.RootPath = RootSourceProject, ref, ref
	default:
		return true
	}
	if closureDigestForm.MatchString(p.ClosureDigest) {
		m.ClosureDigest = p.ClosureDigest
	}
	return true
}

// The values of Metadata.RootSource.
const (
	RootSourceAccount = "account"
	RootSourceProject = "project"
)

// maxRootRefLen bounds RootRef: a draft id or a repo-relative path.
const maxRootRefLen = 1024

var closureDigestForm = regexp.MustCompile(`^wfc1:[0-9a-f]{64}$`)

func validRootRef(s string) bool {
	return s != "" && len(s) <= maxRootRefLen && !strings.ContainsFunc(s, func(r rune) bool { return r < ' ' || r == 0x7f })
}

// projectRootRef is a project workflow's path as the controller reads it:
// cleaned, relative, with no parent step and no backslash. "" for a path that
// is not.
func projectRootRef(p string) string {
	if p == "" || strings.Contains(p, "\\") || !validRootRef(p) {
		return ""
	}
	c := path.Clean(p)
	if c == "." || c == ".." || strings.HasPrefix(c, "/") || strings.HasPrefix(c, "../") || strings.Contains(c, "/../") || strings.HasSuffix(c, "/..") {
		return ""
	}
	return c
}
