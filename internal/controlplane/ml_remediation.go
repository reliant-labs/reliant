package controlplane

import (
	"context"
	"strings"
	"time"

	"connectrpc.com/connect"

	mlremediationv1 "github.com/reliant-labs/reliant/gen/controlplane/services/ml_remediation/v1"
)

func (c *client) ListPendingMlRemediations(ctx context.Context, jwt, orgID string, now time.Time) ([]MlRemediation, error) {
	req := connect.NewRequest(&mlremediationv1.ListMlRemediationsRequest{OrgId: orgID})
	attachAuthorization(req, "Bearer "+strings.TrimSpace(jwt))
	resp, err := c.mlRemediations.ListMlRemediations(ctx, req)
	if err != nil {
		return nil, err
	}
	return pendingMlRemediations(orgID, resp.Msg.GetRemediations(), now), nil
}

// pendingMlRemediations maps the actions that wait for a decision: PROPOSED
// (the server reads one past its expiry as EXPIRED) and, against clock skew,
// not past its expiry here either.
func pendingMlRemediations(orgID string, in []*mlremediationv1.MlRemediation, now time.Time) []MlRemediation {
	out := make([]MlRemediation, 0, len(in))
	for _, r := range in {
		if r.GetState() != mlremediationv1.MlRemediationState_ML_REMEDIATION_STATE_PROPOSED {
			continue
		}
		var expires time.Time
		if r.GetExpiresAt() != nil {
			expires = r.GetExpiresAt().AsTime()
			if !expires.After(now) {
				continue
			}
		}
		var created time.Time
		if r.GetCreatedAt() != nil {
			created = r.GetCreatedAt().AsTime()
		}
		out = append(out, MlRemediation{
			ID: r.GetId(), OrgID: orgID, ClusterID: r.GetClusterId(), Env: r.GetEnv(),
			Rule: r.GetRule(), Action: r.GetAction(), State: "proposed", Mode: r.GetMode(),
			SubjectKind: r.GetSubject().GetKind(), SubjectName: r.GetSubject().GetName(),
			SubjectNamespace: r.GetSubject().GetNamespace(),
			RunName:          r.GetRun().GetName(), RunNamespace: r.GetRun().GetNamespace(),
			FindingID: r.GetFindingId(), Reason: r.GetReason(),
			CreatedAt: created, ExpiresAt: expires,
		})
	}
	return out
}
