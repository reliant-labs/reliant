// Copyright (c) 2026 Reliant Labs
package forge

import (
	"regexp"
	"strings"

	"connectrpc.com/connect"
	"google.golang.org/genproto/googleapis/rpc/errdetails"

	"github.com/reliant-labs/forge/pkg/svcerr"

	"github.com/reliant-labs/reliant/internal/errreason"
)

// A forge command the machine ran and forge refused (forgeErrCommandFailedMarker)
// is the machine's answer, not an outage: the UI shows the machine's own
// words, so it must be able to tell that failure from "the daemon did not
// answer" without reading prose. remapForgeDispatchError already gives it
// FailedPrecondition; this stamps the reason the web branches on.
//
// One cause is named apart, because its remedy is not in the project: the
// machine's forge is older than forge.yaml's forge_version pin, and the
// pinned forge could not be fetched (a machine without Go, say). Forge says
// so in a sentence of its own, which has had three shapes across its
// releases:
//
//	this forge is v1.0.17, but /p/forge.yaml wants forge_version v1.29.1, and that forge could not be obtained: …
//	this forge is v1.0.17, but /p/forge.yaml wants v1.29.1, and that forge could not be obtained: …
//	forge: this forge is v1.0.17, but the project wants v1.29.1, which could not be obtained (…)
//
// Updating Reliant on that machine fixes it: a newer reliant carries a newer
// forge, and fetches a pinned one without a Go toolchain.

// The ErrorInfo a MachineForgeTooOld refusal carries.
const (
	machineForgeTooOldInfoReason = "MACHINE_FORGE_TOO_OLD"
	machineForgeTooOldInfoDomain = "reliantlabs.io"
)

// forgeSkewRe reads the two versions out of forge's skew sentence.
var forgeSkewRe = regexp.MustCompile(`this forge is (v?[0-9][0-9A-Za-z.+-]*?),? but (?:[^\n]*?forge\.yaml|the project) wants (?:forge_version )?(v?[0-9][0-9A-Za-z.+-]*?)[,.]?(?:\s|$)`)

// forgeSkew is the machine's and the project's forge versions when text is
// forge's "this forge is older than the pin and the pin could not be
// obtained" failure.
func forgeSkew(text string) (machine, project string, ok bool) {
	if !strings.Contains(text, "could not be obtained") {
		return "", "", false
	}
	m := forgeSkewRe.FindStringSubmatch(text)
	if m == nil {
		return "", "", false
	}
	return m[1], m[2], true
}

// classifyForgeCommandFailure stamps a remapped forge dispatch failure with
// the reason the UI reads: ForgeCommandFailed, or MachineForgeTooOld with
// the versions and the machine. Any other error is returned unchanged. The
// message is never touched: it is the machine's account, and the client
// shows it.
func classifyForgeCommandFailure(err error, daemonID string) error {
	if err == nil || svcerr.Code(err) != connect.CodeFailedPrecondition {
		return err
	}
	text := forgeDaemonText(err)
	if !strings.Contains(text, forgeErrCommandFailedMarker) {
		return err
	}
	machine, project, skew := forgeSkew(text)
	if !skew {
		return svcerr.WithReason(err, errreason.ForgeCommandFailed)
	}
	return svcerr.WithDetail(svcerr.WithReason(err, errreason.MachineForgeTooOld), &errdetails.ErrorInfo{
		Reason: machineForgeTooOldInfoReason,
		Domain: machineForgeTooOldInfoDomain,
		Metadata: map[string]string{
			"machine_forge_version": machine,
			"project_forge_version": project,
			"daemon_id":             daemonID,
		},
	})
}
