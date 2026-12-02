// Copyright (c) 2026 Reliant Labs
package interceptors

import (
	"strings"

	"github.com/reliant-labs/forge/pkg/svcerr"

	"github.com/reliant-labs/reliant/gen/reliant/engine/v1/enginev1connect"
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
// No reliant.v1 procedure belongs here, ever: an end user never reaches
// Reliant's product API. No EngineEndUserService procedure either: managing
// end users and minting session tokens is the app key's alone
// (app_key_required). Never EngineRunService's StartRun or CancelRun (D4):
// only the app starts or stops a run.
//
// TestEndUserSessionReachesOnlyItsAllowlist drives every rpc through the
// interceptor with an end-user session token.
var endUserProcedures = map[string]bool{
	// Engine's run reads, narrowed to the bound end user's runs: GetRun and
	// StreamRunEvents through the run's chat (authz, runlog), ListRuns by
	// pinning its filter (engine_run).
	enginev1connect.EngineRunServiceGetRunProcedure:          true,
	enginev1connect.EngineRunServiceListRunsProcedure:        true,
	enginev1connect.EngineRunServiceStreamRunEventsProcedure: true,
	// What the end user's runs wait on, and the end user's answers
	// (engine_approval): pinned to the bound end user, and decided through
	// the run's chat.
	enginev1connect.EngineApprovalServiceListPendingProcedure: true,
	enginev1connect.EngineApprovalServiceDecideProcedure:      true,
	enginev1connect.EngineApprovalServiceAnswerProcedure:      true,
}

// endUserOnlyProcedures are the procedures ONLY an end-user session token may
// call: deciding an approval and answering a question through Engine (D4).
// The app key (the same service account, unbound) is refused here, before
// its handler refuses it again (auth.RequireEndUserDecider): an automated
// credential never approves its own run. So is every other access token.
var endUserOnlyProcedures = map[string]bool{
	enginev1connect.EngineApprovalServiceDecideProcedure: true,
	enginev1connect.EngineApprovalServiceAnswerProcedure: true,
}

// requireEndUserProcedure refuses an end-user session token a procedure
// outside endUserProcedures: PermissionDenied with reason
// end_user_session_not_allowed. Every other caller passes.
//
// It also refuses every other access token a procedure in
// endUserOnlyProcedures: PermissionDenied with reason
// end_user_session_required.
func requireEndUserProcedure(procedure string, verified *auth.Verified) error {
	_, bound := verified.EndUserID()
	if !bound && endUserOnlyProcedures[procedure] {
		return svcerr.WithReason(svcerr.PermissionDenied(
			"only an end-user session token can call "+strings.TrimPrefix(procedure, "/")+"; the app key never can"),
			auth.ReasonEndUserSessionRequired)
	}
	if !bound || endUserProcedures[procedure] {
		return nil
	}
	return svcerr.WithReason(svcerr.PermissionDenied(
		"an end-user session token cannot call "+strings.TrimPrefix(procedure, "/")),
		auth.ReasonEndUserSessionNotAllowed)
}
