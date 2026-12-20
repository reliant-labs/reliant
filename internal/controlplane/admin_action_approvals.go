package controlplane

import (
	"context"
	"fmt"
	"strings"
	"time"

	"connectrpc.com/connect"

	adminactionsv1 "github.com/reliant-labs/reliant/gen/controlplane/services/admin_actions/v1"
)

// adminApprovalsPageSize is how many approvals one ListAdminActionApprovals
// page asks for (the server's max is 200).
const adminApprovalsPageSize = 200

// adminApprovalsMaxPages bounds the pages one read follows (200 000
// approvals), so a server handing out ever-new cursors cannot hold the Inbox.
// Reaching it is an error, as a repeated cursor is: the Inbox never shows a
// silently truncated list as the whole.
const adminApprovalsMaxPages = 1000

func (c *client) ListPendingAdminActionApprovals(ctx context.Context, jwt, orgID string, now time.Time) ([]AdminActionApproval, error) {
	var out []AdminActionApproval
	cursor := ""
	seen := map[string]bool{}
	for page := 0; ; page++ {
		if page >= adminApprovalsMaxPages {
			return nil, fmt.Errorf("ListAdminActionApprovals: more than %d pages", adminApprovalsMaxPages)
		}
		if seen[cursor] {
			return nil, fmt.Errorf("ListAdminActionApprovals: cursor %q repeated", cursor)
		}
		seen[cursor] = true
		req := connect.NewRequest(&adminactionsv1.ListAdminActionApprovalsRequest{OrgId: orgID, PageSize: adminApprovalsPageSize, Cursor: cursor})
		attachAuthorization(req, "Bearer "+strings.TrimSpace(jwt))
		resp, err := c.adminActions.ListAdminActionApprovals(ctx, req)
		if err != nil {
			return nil, err
		}
		out = append(out, pendingAdminActionApprovals(orgID, resp.Msg.GetApprovals(), now)...)
		// A page may be short while more follow: the cursor alone says.
		cursor = resp.Msg.GetNextCursor()
		if cursor == "" {
			return out, nil
		}
	}
}

// pendingAdminActionApprovals maps the approvals still open at now: the
// server lists only pending ones within their expiry, and against clock skew
// an expired one is dropped here too.
func pendingAdminActionApprovals(orgID string, in []*adminactionsv1.PendingAdminActionApproval, now time.Time) []AdminActionApproval {
	out := make([]AdminActionApproval, 0, len(in))
	for _, a := range in {
		var expires, created time.Time
		if a.GetExpiresAt() != nil {
			expires = a.GetExpiresAt().AsTime()
			if !expires.After(now) {
				continue
			}
		}
		if a.GetCreatedAt() != nil {
			created = a.GetCreatedAt().AsTime()
		}
		out = append(out, AdminActionApproval{
			ApprovalID: a.GetApprovalId(), RunID: a.GetRunId(), OrgID: orgID,
			EnvironmentID: a.GetEnvironmentId(), EnvironmentName: a.GetEnvironmentName(),
			Procedure: a.GetProcedure(), Label: a.GetLabel(),
			RequesterKind: a.GetRequester().GetKind(), RequesterID: a.GetRequester().GetId(), RequesterName: a.GetRequester().GetName(),
			ReasonPresent: a.GetReasonPresent(), RequesterCounts: a.GetRequesterCounts(),
			ApprovalsReceived: a.GetApprovalsReceived(), ApprovalsNeeded: a.GetApprovalsRequired(),
			BatchID: a.GetBatchId(), RunCount: a.GetRunCount(), DryRun: a.GetDryRun(),
			Via: a.GetVia(), ActAsUserID: a.GetActAsUserId(), Workload: a.GetWorkload(), ReleaseID: a.GetReleaseId(),
			CreatedAt: created, ExpiresAt: expires,
		})
	}
	return out
}
