// Copyright (c) 2026 Reliant Labs
package forge

import (
	"testing"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/genproto/googleapis/rpc/errdetails"

	"github.com/reliant-labs/forge/pkg/svcerr"

	"github.com/reliant-labs/reliant/internal/daemonerr"
	"github.com/reliant-labs/reliant/internal/errreason"
	"github.com/reliant-labs/reliant/internal/toolexec"
)

// classified is what the client of a forge rpc receives for a daemon's report.
func classified(t *testing.T, daemonText string) *connect.Error {
	t.Helper()
	dispatched := daemonerr.Error("daemon command forge.topology", toolexec.DaemonReportedFailure("forge.topology", daemonText))
	return svcerr.ToConnect(classifyForgeCommandFailure(remapForgeDispatchError("forge.topology", dispatched), "daemon-1"))
}

func machineForgeInfo(t *testing.T, ce *connect.Error) map[string]string {
	t.Helper()
	for _, d := range ce.Details() {
		v, err := d.Value()
		require.NoError(t, err)
		if info, ok := v.(*errdetails.ErrorInfo); ok && info.GetReason() == machineForgeTooOldInfoReason {
			assert.Equal(t, machineForgeTooOldInfoDomain, info.GetDomain())
			return info.GetMetadata()
		}
	}
	return nil
}

// The failure a new user's 1.9.0 daemon reported for a project pinning a newer
// forge: forge's own words, which the UI now shows, stamped so the UI can tell
// "update Reliant" from "the daemon did not answer".
func TestForgeSkewIsMachineForgeTooOld(t *testing.T) {
	texts := map[string]string{
		"forge 1.0.x":       "forge command failed: exit 1: this forge is v1.0.17, but /Users/hannah/My App/forge.yaml wants forge_version v1.29.1, and that forge could not be obtained: exec: \"go\": executable file not found in $PATH",
		"current forge":     "forge command failed: exit 1: this forge is v1.0.17, but /work/app/forge.yaml wants v1.29.1, and that forge could not be obtained:\n  go install: exit 1",
		"delegate fallback": "forge command failed: exit 1: forge: this forge is v1.0.17, but the project wants v1.29.1, which could not be obtained (offline)",
	}
	for name, text := range texts {
		t.Run(name, func(t *testing.T) {
			ce := classified(t, text)
			assert.Equal(t, connect.CodeFailedPrecondition, ce.Code())
			assert.Equal(t, errreason.MachineForgeTooOld, ce.Meta().Get(svcerr.ReasonHeader))
			assert.Contains(t, ce.Message(), "this forge is v1.0.17", "the machine's words are the message")
			assert.Equal(t, map[string]string{
				"machine_forge_version": "v1.0.17",
				"project_forge_version": "v1.29.1",
				"daemon_id":             "daemon-1",
			}, machineForgeInfo(t, ce))
		})
	}
}

func TestOtherForgeFailuresAreForgeCommandFailed(t *testing.T) {
	ce := classified(t, "forge command failed: exit 1: deploy/kcl/dev/main.k:3: undefined name 'forge'")
	assert.Equal(t, connect.CodeFailedPrecondition, ce.Code())
	assert.Equal(t, errreason.ForgeCommandFailed, ce.Meta().Get(svcerr.ReasonHeader))
	assert.Nil(t, machineForgeInfo(t, ce))

	// Not a forge failure: left alone.
	timedOut := svcerr.ToConnect(classifyForgeCommandFailure(remapForgeDispatchError("forge.topology",
		daemonerr.Error("daemon command forge.topology", toolexec.DaemonReportedFailure("forge.topology", "forge command timed out: run forge: context deadline exceeded"))), "d"))
	assert.Equal(t, connect.CodeDeadlineExceeded, timedOut.Code())
	assert.Empty(t, timedOut.Meta().Get(svcerr.ReasonHeader))
	assert.Nil(t, classifyForgeCommandFailure(nil, "d"))
}
