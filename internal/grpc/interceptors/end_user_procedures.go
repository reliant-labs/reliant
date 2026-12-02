// Copyright (c) 2026 Reliant Labs
package interceptors

import (
	"strings"

	"github.com/reliant-labs/forge/pkg/svcerr"

	"github.com/reliant-labs/reliant/internal/auth"
)

// endUserProcedures are the ONLY procedures an END-USER SESSION TOKEN may
// call: a Reliant Engine app's service-account token bound to one of its end
// users (dev-docs/design/reliant-engine.md §4.2, D3; auth.EndUserID), what a
// browser, an embedded component or a mobile app holds.
//
// It is deny-by-default and asked BEFORE serviceAccountProcedures: an
// end-user session is a service account's credential too, and the service
// account's allowlist admits reliant.v1 RunService.GetRun and ListRuns, which
// read the service account's runs without regard to end user. So an end-user
// session reaches nothing until a procedure is listed here, deliberately,
// once its handler reads only that end user's rows (internal/authz decides
// each row against the binding; END USERS in its package doc).
//
// It is empty today. No reliant.v1 procedure belongs here, ever: an end
// user never reaches Reliant's product API. No EngineEndUserService
// procedure either: managing end users and minting session tokens is the app
// key's alone (app_key_required). Engine's run reads (stream 1) and
// Decide/Answer (stream 6) join as they land, one line each, e.g.
// `enginev1connect.EngineRunServiceGetRunProcedure: true, // one run of the
// bound end user`.
//
// TestEndUserSessionReachesOnlyItsAllowlist drives every rpc through the
// interceptor with an end-user session token.
var endUserProcedures = map[string]bool{}

// requireEndUserProcedure refuses an end-user session token a procedure
// outside endUserProcedures: PermissionDenied with reason
// end_user_session_not_allowed. Every other caller passes.
func requireEndUserProcedure(procedure string, verified *auth.Verified) error {
	if _, bound := verified.EndUserID(); !bound || endUserProcedures[procedure] {
		return nil
	}
	return svcerr.WithReason(svcerr.PermissionDenied(
		"an end-user session token cannot call "+strings.TrimPrefix(procedure, "/")),
		auth.ReasonEndUserSessionNotAllowed)
}
