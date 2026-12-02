// Copyright (c) 2025 Reliant Labs
package interceptors

import (
	"slices"
	"strings"

	"github.com/reliant-labs/forge/pkg/svcerr"

	"github.com/reliant-labs/reliant/gen/reliant/engine/v1/enginev1connect"
	"github.com/reliant-labs/reliant/gen/reliant/v1/reliantv1connect"
	"github.com/reliant-labs/reliant/internal/auth"
)

// serviceAccountProcedures are the ONLY procedures a service account may
// call: an org's app principal, a service-account user with no login whose
// key is an `rlat_` access token (dev-docs/design/reliant-engine.md §4.1, D2;
<<<<<<< HEAD
// auth.IsServiceAccount). It is the run, trigger and inbox procedures (and
// Reliant Engine's, reliant.engine.v1 EngineRunService) whose
// procedureScopes scope is one a service-account key can hold (runs:start,
// runs:read, runs:control, triggers:fire, triggers:manage, inbox:read,
// inbox:manage), Reliant Engine's end-user management, and Engine's usage read
// (billing:read).
//
// billing:read on an app key reaches ONLY EngineUsageService's GetUsage and
// ExportUsage (owner decision 2026-12-01): the scope that already gates the
// org's spend is reused rather than a new public scope name, and this
// per-procedure list is the real gate. Every other rpc billing:read could
// reach (OrgUsageService, control-plane's billing) stays refused here, and
// engineusage.Authorize admits a service account on the key scope alone.
=======
// auth.IsServiceAccount). It is the run, trigger and inbox procedures whose
// procedureScopes scope is one a service-account key can hold (runs:start,
// runs:read, runs:control, triggers:fire, triggers:manage, inbox:read,
// inbox:manage), and Reliant Engine's end-user management.
>>>>>>> origin/main
//
// It is deny-by-default: a service account calling any other procedure is
// refused with person_required whatever scopes its key holds, so every new
// rpc is human-only for service accounts until someone adds it here
// deliberately. The decisions of a person are never here: no
// ApprovalService rpc (D4: an app key never decides an approval), no
// QuestionService.ResolveQuestion, and nothing that mints a token, changes
// an org or deletes an account. TestServiceAccountReachesOnlyItsAllowlist
// drives every reliant.v1 rpc through the interceptor as a service account.
var serviceAccountProcedures = map[string]bool{
	reliantv1connect.RunServiceStartRunProcedure:           true,
	reliantv1connect.RunServiceGetRunProcedure:             true,
	reliantv1connect.RunServiceListRunsProcedure:           true,
	reliantv1connect.RunServiceLastRunPerWorkflowProcedure: true,
	reliantv1connect.RunServiceSignalRunProcedure:          true,
	reliantv1connect.RunServicePauseRunProcedure:           true,
	reliantv1connect.RunServiceResumeRunProcedure:          true,
	reliantv1connect.RunServiceCancelRunProcedure:          true,
	reliantv1connect.RunServiceInterruptRunProcedure:       true,

	reliantv1connect.TriggerServiceFireTriggerProcedure:        true,
	reliantv1connect.TriggerServiceCreateTriggerProcedure:      true,
	reliantv1connect.TriggerServiceUpdateTriggerProcedure:      true,
	reliantv1connect.TriggerServiceDeleteTriggerProcedure:      true,
	reliantv1connect.TriggerServiceSetTriggerEnabledProcedure:  true,
	reliantv1connect.TriggerServiceRotateWebhookTokenProcedure: true,
	reliantv1connect.TriggerServiceEnableWorkflowProcedure:     true,
	reliantv1connect.TriggerServiceDisableWorkflowProcedure:    true,

	reliantv1connect.InboxServiceListInboxProcedure:        true,
	reliantv1connect.InboxServiceDismissInboxItemProcedure: true,
	reliantv1connect.InboxServiceRestoreInboxItemProcedure: true,

	// Reliant Engine's end-user management (reliant.engine.v1): the app
	// key's alone. Its handler also refuses every caller but an unbound
	// service-account key (app_key_required), and an end-user session never
	// gets this far (endUserProcedures).
	enginev1connect.EngineEndUserServiceUpsertEndUserProcedure:      true,
	enginev1connect.EngineEndUserServiceGetEndUserProcedure:         true,
	enginev1connect.EngineEndUserServiceListEndUsersProcedure:       true,
	enginev1connect.EngineEndUserServiceDeleteEndUserProcedure:      true,
	enginev1connect.EngineEndUserServiceCreateSessionTokenProcedure: true,
<<<<<<< HEAD
	// Reliant Engine's runs (reliant.engine.v1): the app principal is who
	// Engine serves. CancelRun is the app's; deciding an approval never is.
	enginev1connect.EngineRunServiceStartRunProcedure:        true,
	enginev1connect.EngineRunServiceGetRunProcedure:          true,
	enginev1connect.EngineRunServiceListRunsProcedure:        true,
	enginev1connect.EngineRunServiceCancelRunProcedure:       true,
	enginev1connect.EngineRunServiceStreamRunEventsProcedure: true,
	// Reliant Engine's human in the loop: the app key lists what its runs
	// wait on. Deciding and answering are never the app key's (D4): they are
	// an end-user session's alone (endUserOnlyProcedures), admitted by its own
	// allowlist (requireServiceAccountProcedure).
	enginev1connect.EngineApprovalServiceListPendingProcedure: true,
	// Its published workflow catalog: the app publishes what it runs.
	enginev1connect.EngineWorkflowServicePublishWorkflowProcedure:          true,
	enginev1connect.EngineWorkflowServiceListWorkflowsProcedure:            true,
	enginev1connect.EngineWorkflowServiceGetWorkflowProcedure:              true,
	enginev1connect.EngineWorkflowServiceValidateWorkflowProcedure:         true,
	enginev1connect.EngineWorkflowServiceDeprecateWorkflowVersionProcedure: true,
	enginev1connect.EngineWorkflowServicePromoteWorkflowVersionProcedure:   true,
	// Webhooks out (EngineWebhookEndpointService): the app registers its
	// own org's endpoints, rotates their secrets and reads their delivery
	// log (dev-docs/design/webhooks-out.md).
	enginev1connect.EngineWebhookEndpointServiceCreateWebhookEndpointProcedure:       true,
	enginev1connect.EngineWebhookEndpointServiceListWebhookEndpointsProcedure:        true,
	enginev1connect.EngineWebhookEndpointServiceGetWebhookEndpointProcedure:          true,
	enginev1connect.EngineWebhookEndpointServiceUpdateWebhookEndpointProcedure:       true,
	enginev1connect.EngineWebhookEndpointServiceDeleteWebhookEndpointProcedure:       true,
	enginev1connect.EngineWebhookEndpointServiceRotateWebhookEndpointSecretProcedure: true,
	enginev1connect.EngineWebhookEndpointServiceListWebhookDeliveriesProcedure:       true,
	enginev1connect.EngineWebhookEndpointServiceRedeliverWebhookDeliveryProcedure:    true,
	// Engine's usage read (billing:read; see above).
	enginev1connect.EngineUsageServiceGetUsageProcedure:    true,
	enginev1connect.EngineUsageServiceExportUsageProcedure: true,
=======
>>>>>>> origin/main
}

// requireServiceAccountProcedure refuses a service account a procedure outside
// serviceAccountProcedures: PermissionDenied with reason person_required.
// Every other caller passes.
<<<<<<< HEAD
//
// An end-user session token is a service account's credential too. What its
// own allowlist admitted (endUserProcedures, asked first) it reaches here,
// which is how it reaches the procedures only an end user may call
// (endUserOnlyProcedures), never the app key's.
=======
>>>>>>> origin/main
func requireServiceAccountProcedure(procedure string, verified *auth.Verified) error {
	if !verified.IsServiceAccount() || serviceAccountProcedures[procedure] {
		return nil
	}
<<<<<<< HEAD
	if _, bound := verified.EndUserID(); bound && endUserProcedures[procedure] {
		return nil
	}
=======
>>>>>>> origin/main
	return svcerr.WithReason(svcerr.PermissionDenied(
		"only a person can call "+strings.TrimPrefix(procedure, "/")+"; service accounts may call only "+
			allowedServiceAccountProcedures()),
		auth.ReasonPersonRequired)
}

// allowedServiceAccountProcedures names serviceAccountProcedures for the
// refusal, sorted.
func allowedServiceAccountProcedures() string {
	names := make([]string, 0, len(serviceAccountProcedures))
	for p := range serviceAccountProcedures {
<<<<<<< HEAD
		names = append(names, strings.TrimPrefix(strings.TrimPrefix(p, "/reliant.v1."), "/reliant."))
=======
		names = append(names, strings.TrimPrefix(strings.TrimPrefix(p, "/reliant.v1."), "/"))
>>>>>>> origin/main
	}
	slices.Sort(names)
	return strings.Join(names, ", ")
}
