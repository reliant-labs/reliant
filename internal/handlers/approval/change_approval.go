package approval

import (
	"encoding/json"
	"strings"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
)

// A Forge Change approval (Approval.change_approval) is a manage_change card
// that widens a change in an environment needing a person's approval. The
// Reliant app approves it with the control plane's grant in hand: the grant
// a person's own browser session obtained from ChangesService.
// GrantChangeApproval. Its id is recorded on the approval and handed to the
// agent's call, which may widen the change only with one; the control plane
// checks the grant itself. An approval without one still resumes the run.

// singleChangeGrant is an Approve's grant as decision.changeGrants.
func singleChangeGrant(requestID, grantID string) map[string]string {
	if strings.TrimSpace(grantID) == "" {
		return nil
	}
	return map[string]string{requestID: grantID}
}

// changeGrant is the grant d records for a: only an approval of a Forge
// Change card takes one.
func (d decision) changeGrant(a *db.Approval) string {
	if !d.approved || a == nil || a.ChangeApproval() == nil {
		return ""
	}
	return strings.TrimSpace(d.changeGrants[a.ID])
}

// withChangeApprovalGrant is a's metadata with the grant it was approved
// with.
func withChangeApprovalGrant(a *db.Approval, grantID string) (*string, error) {
	return withMetadata(a, core.ApprovalMetadataChangeApprovalGrant, grantID)
}

// withMetadata is a's metadata with key set to value.
func withMetadata(a *db.Approval, key, value string) (*string, error) {
	meta := map[string]any{}
	if a.Metadata != nil && *a.Metadata != "" {
		if err := json.Unmarshal([]byte(*a.Metadata), &meta); err != nil {
			return nil, err
		}
	}
	meta[key] = value
	b, err := json.Marshal(meta)
	if err != nil {
		return nil, err
	}
	out := string(b)
	return &out, nil
}

// changeApprovalToProto is a Forge Change card as the API shows it.
func changeApprovalToProto(c *core.ChangeApprovalCard) *reliantv1.ChangeApprovalCard {
	return &reliantv1.ChangeApprovalCard{
		ChangeId:         c.ChangeID,
		Action:           c.Action,
		ExpectedRevision: c.ExpectedRevision,
		PercentBp:        c.PercentBP,
		Variant:          c.Variant,
		Everyone:         c.Everyone,
		Project:          c.Project,
		Environment:      c.Environment,
	}
}
