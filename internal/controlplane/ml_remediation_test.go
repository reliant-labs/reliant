package controlplane

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/types/known/timestamppb"

	mlremediationv1 "github.com/reliant-labs/reliant/gen/controlplane/services/ml_remediation/v1"
)

// Only actions waiting for a decision are pending: PROPOSED and, against
// clock skew, not past their expiry here either.
func TestPendingMlRemediations(t *testing.T) {
	now := time.Date(2026, 11, 20, 8, 10, 0, 0, time.UTC)
	proposed := mlremediationv1.MlRemediationState_ML_REMEDIATION_STATE_PROPOSED
	in := []*mlremediationv1.MlRemediation{
		{Id: "live", ClusterId: "gpu-east", Rule: "gpu_error", Action: "cordon_node", State: proposed, Mode: "recommend",
			Subject:   &mlremediationv1.MlRemediationSubject{Kind: "Node", Name: "gpu-node-7"},
			Run:       &mlremediationv1.MlRemediationRun{Name: "llama-ft", Namespace: "research"},
			FindingId: "f-1", CreatedAt: timestamppb.New(now.Add(-10 * time.Minute)), ExpiresAt: timestamppb.New(now.Add(20 * time.Minute))},
		{Id: "stale", State: proposed, ExpiresAt: timestamppb.New(now.Add(-time.Second))},
		{Id: "expired", State: mlremediationv1.MlRemediationState_ML_REMEDIATION_STATE_EXPIRED},
		{Id: "approved", State: mlremediationv1.MlRemediationState_ML_REMEDIATION_STATE_APPROVED, ExpiresAt: timestamppb.New(now.Add(time.Hour))},
	}
	got := pendingMlRemediations("acme", in, now)
	require.Len(t, got, 1)
	a := got[0]
	assert.Equal(t, "live", a.ID)
	assert.Equal(t, "acme", a.OrgID)
	assert.Equal(t, "proposed", a.State)
	assert.Equal(t, "gpu-node-7", a.SubjectName)
	assert.Equal(t, "llama-ft", a.RunName)
	assert.Equal(t, now.Add(20*time.Minute), a.ExpiresAt)
}
