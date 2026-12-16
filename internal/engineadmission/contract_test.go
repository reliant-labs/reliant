package engineadmission_test

import (
	"context"
	"errors"
	"testing"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/controlplane"
	"github.com/reliant-labs/reliant/internal/engineadmission"
)

func admitWith(t *testing.T, a controlplane.EngineAdmission, err error) (engineadmission.Service, *engineadmission.MockAdmitter) {
	t.Helper()
	cp := &engineadmission.MockAdmitter{AdmitEngineRunFunc: func(context.Context, string) (controlplane.EngineAdmission, error) {
		return a, err
	}}
	svc, nerr := engineadmission.New(engineadmission.Deps{ControlPlane: cp})
	require.NoError(t, nerr)
	return svc, cp
}

// wire is err as a handler returns it: svcerr.Wrap(ServiceError(err)).
func wire(err error) *connect.Error {
	var ce *connect.Error
	if errors.As(svcerr.Wrap(engineadmission.ServiceError(err)), &ce) {
		return ce
	}
	return nil
}

func TestAdmit_AdmitsAFundedOrg(t *testing.T) {
	svc, cp := admitWith(t, controlplane.EngineAdmission{Admitted: true, BalanceUSDNanos: 9000, NodeExecutionRateUSDNanos: 2000}, nil)
	require.NoError(t, svc.Admit(context.Background(), "org-a"))
	require.Len(t, cp.AdmitEngineRunCalls(), 1)
	assert.Equal(t, "org-a", cp.AdmitEngineRunCalls()[0].OrgID, "the run's org is the one asked about")
}

// Each refusal is a typed *Refusal and reaches the wire with its reason.
func TestAdmit_RefusalsAreTyped(t *testing.T) {
	for _, tc := range []struct {
		name      string
		answer    controlplane.EngineAdmission
		reason    engineadmission.Reason
		code      connect.Code
		retryable bool
	}{
		{"no rate", controlplane.EngineAdmission{Reason: controlplane.EngineAdmissionRateNotConfigured},
			engineadmission.ReasonRateNotConfigured, connect.CodeFailedPrecondition, false},
		{"empty wallet", controlplane.EngineAdmission{Reason: controlplane.EngineAdmissionWalletInsufficient, BalanceUSDNanos: 10, NodeExecutionRateUSDNanos: 2000},
			engineadmission.ReasonWalletInsufficient, connect.CodeFailedPrecondition, false},
		{"a reason this build does not know", controlplane.EngineAdmission{Reason: controlplane.EngineAdmissionReasonUnknown},
			engineadmission.ReasonRefused, connect.CodeFailedPrecondition, false},
		{"a refusal with no reason", controlplane.EngineAdmission{},
			engineadmission.ReasonRefused, connect.CodeFailedPrecondition, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc, _ := admitWith(t, tc.answer, nil)
			err := svc.Admit(context.Background(), "org-a")
			var r *engineadmission.Refusal
			require.ErrorAs(t, err, &r)
			assert.Equal(t, tc.reason, r.Reason)
			assert.Equal(t, tc.retryable, r.Retryable())
			assert.Equal(t, tc.answer.BalanceUSDNanos, r.BalanceUSDNanos)
			assert.Equal(t, tc.answer.NodeExecutionRateUSDNanos, r.NodeExecutionRateUSDNanos)

			ce := wire(err)
			require.NotNil(t, ce)
			assert.Equal(t, tc.code, ce.Code())
			assert.Equal(t, string(tc.reason), ce.Meta().Get(svcerr.ReasonHeader))
		})
	}
	svc, _ := admitWith(t, controlplane.EngineAdmission{Reason: controlplane.EngineAdmissionWalletInsufficient}, nil)
	assert.True(t, svcerr.IsInsufficientBalance(engineadmission.ServiceError(svc.Admit(context.Background(), "org-a"))),
		"an empty wallet is svcerr's insufficient balance")
}

// A control plane that cannot be asked refuses the run, retryably: a paid
// run is never admitted on an outage, a missing service or a missing
// identity. The cause stays server-side.
func TestAdmit_FailsClosed(t *testing.T) {
	for name, cause := range map[string]error{
		"unreachable":          errors.New("dial tcp: connection refused"),
		"no service/no signer": controlplane.ErrEngineUsageUnsupported,
		"a refusal":            &controlplane.ProjectOrgMoveError{Code: "internal", Message: "boom"},
	} {
		t.Run(name, func(t *testing.T) {
			svc, _ := admitWith(t, controlplane.EngineAdmission{Admitted: true}, cause)
			err := svc.Admit(context.Background(), "org-a")
			var r *engineadmission.Refusal
			require.ErrorAs(t, err, &r)
			assert.Equal(t, engineadmission.ReasonUnavailable, r.Reason)
			assert.True(t, r.Retryable())
			assert.ErrorIs(t, err, cause)

			ce := wire(err)
			require.NotNil(t, ce)
			assert.Equal(t, connect.CodeUnavailable, ce.Code())
			assert.Equal(t, string(engineadmission.ReasonUnavailable), ce.Meta().Get(svcerr.ReasonHeader))
			assert.NotContains(t, ce.Message(), cause.Error(), "the cause is not sent")
		})
	}
}

// Only a deployment with no control plane admits without asking: it meters
// nothing. An Engine run with no org is refused before anything is asked.
func TestAdmit_NoControlPlaneAndNoOrg(t *testing.T) {
	selfHosted, err := engineadmission.New(engineadmission.Deps{})
	require.NoError(t, err)
	require.NoError(t, selfHosted.Admit(context.Background(), "org-a"))

	svc, cp := admitWith(t, controlplane.EngineAdmission{Admitted: true}, nil)
	err = svc.Admit(context.Background(), "")
	var r *engineadmission.Refusal
	require.ErrorAs(t, err, &r)
	assert.Equal(t, engineadmission.ReasonRefused, r.Reason)
	assert.Empty(t, cp.AdmitEngineRunCalls())
}

// ServiceError leaves an error that is not a refusal alone.
func TestServiceError_PassesOtherErrors(t *testing.T) {
	other := svcerr.PermissionDenied("no")
	assert.Equal(t, other, engineadmission.ServiceError(other))
	assert.NoError(t, engineadmission.ServiceError(nil))
}
