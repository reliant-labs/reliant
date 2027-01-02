// Copyright (c) 2025 Reliant Labs
package interceptors

import (
	fat "github.com/reliant-labs/forge/pkg/accesstoken"

	"github.com/reliant-labs/reliant/gen/reliant/engine/v1/enginev1connect"
	"github.com/reliant-labs/reliant/gen/reliant/v1/reliantv1connect"
	"github.com/reliant-labs/reliant/internal/auth"
)

// procedureScopes is THE table of what an access token must hold to call each
// procedure: one row per authenticated rpc the API serves, naming the one
// scope the call exercises. The narrow rows are forge's documented mapping
// (pkg/accesstoken/runs_triggers.go, inbox.go); every other rpc needs
// reliant:api. admitProcedure reads it once per request, before any handler.
//
// It binds ONLY access tokens (`rlat_`): the CLI login, API tokens, daemon
// and service-account keys, whose scopes are the ones recorded when the
// token was granted. A browser session, the self-host shared key and an
// OAuth client token carry no principal and never consult it, and
// reliant:api permits every scope here (Set.Permits) but the explicit ones,
// so a token minted before these scopes existed behaves exactly as it did.
//
// It is TOTAL (reliant#1831). TestEveryProcedureHasAScopeRow fails the build
// on a reliant rpc with no row, so a new rpc ships with its scope decided
// here, next to its neighbours', rather than inherited by omission. A public
// rpc (auth_required: false) has no row: it is never authenticated.
//
// A procedure with no row needs reliant:api: that is a plain-HTTP route
// authenticated through AuthenticateHTTP ("http:/path"), and the default
// every rpc without a narrow scope has always had. It is fail-closed for a
// narrow token, which reaches nothing it was not explicitly granted,
// including the trigger reads that have no narrow scope yet (GetTrigger,
// ListTriggers, ListTriggerEvents, GetLaunchEvent, ResolveTriggerSenders,
// ListReplayEvents, PreviewReplay, PreviewTriggerMatches) and DraftAutomation.
//
// Choosing a row for a new rpc: reliant:api, unless a narrow scope forge
// defines covers exactly what the call does. A narrow row widens what every
// token holding that scope reaches (TestScopeForProcedureMatchesTable pins the
// narrow rows), so it is a decision, not a convenience.
//
// The inbox slice (forge pkg/accesstoken/inbox.go) is mapped the same way:
// ListInbox (which is also the counts call, limit 0) needs inbox:read,
// Dismiss and Restore need inbox:manage, ResolveQuestion needs
// questions:answer (and its handler refuses a machine-bound credential,
// auth.RequireNotMachineBound: a person's own token answers, an agent's run
// never does). Approve, Deny, BatchApprove and BatchDeny need
// approvals:decide (owner decision 2026-11-06), EXPLICITLY: reliant:api does not
// satisfy them here (explicitScopeProcedures), though Set.Permits implies it
// elsewhere. This is only the first gate: the approval handler refuses every
// access token, approvals:decide included (auth.RequireApprovalDecider; owner
// decision 2026-11-19: only a person's browser session decides an approval). CleanupStorage and ForgetStorageWorktree
// (they manage a machine) need reliant:api.
//
// Engine's usage read (EngineUsageService GetUsage and ExportUsage) needs
// billing:read, the scope that gates the org's spend; engineusage.Authorize
// checks it again with the org grant (or, for a service account, alone).
var procedureScopes = map[string]fat.Scope{
	reliantv1connect.RunServiceStartRunProcedure:           fat.ScopeRunsStart,
	reliantv1connect.RunServiceGetRunProcedure:             fat.ScopeRunsRead,
	reliantv1connect.RunServiceListRunsProcedure:           fat.ScopeRunsRead,
	reliantv1connect.RunServiceLastRunPerWorkflowProcedure: fat.ScopeRunsRead,
	reliantv1connect.RunServiceSignalRunProcedure:          fat.ScopeRunsControl,
	reliantv1connect.RunServicePauseRunProcedure:           fat.ScopeRunsControl,
	reliantv1connect.RunServiceResumeRunProcedure:          fat.ScopeRunsControl,
	reliantv1connect.RunServiceCancelRunProcedure:          fat.ScopeRunsControl,
	reliantv1connect.RunServiceInterruptRunProcedure:       fat.ScopeRunsControl,

	reliantv1connect.TriggerServiceFireTriggerProcedure: fat.ScopeTriggersFire,

	reliantv1connect.TriggerServiceCreateTriggerProcedure:      fat.ScopeTriggersManage,
	reliantv1connect.TriggerServiceUpdateTriggerProcedure:      fat.ScopeTriggersManage,
	reliantv1connect.TriggerServiceDeleteTriggerProcedure:      fat.ScopeTriggersManage,
	reliantv1connect.TriggerServiceSetTriggerEnabledProcedure:  fat.ScopeTriggersManage,
	reliantv1connect.TriggerServiceRotateWebhookTokenProcedure: fat.ScopeTriggersManage,
	reliantv1connect.TriggerServiceEnableWorkflowProcedure:     fat.ScopeTriggersManage,
	reliantv1connect.TriggerServiceDisableWorkflowProcedure:    fat.ScopeTriggersManage,

	reliantv1connect.InboxServiceListInboxProcedure:          fat.ScopeInboxRead,
	reliantv1connect.InboxServiceDismissInboxItemProcedure:   fat.ScopeInboxManage,
	reliantv1connect.InboxServiceRestoreInboxItemProcedure:   fat.ScopeInboxManage,
	reliantv1connect.QuestionServiceResolveQuestionProcedure: fat.ScopeQuestionsAnswer,

	reliantv1connect.ApprovalServiceApproveProcedure:      fat.ScopeApprovalsDecide,
	reliantv1connect.ApprovalServiceDenyProcedure:         fat.ScopeApprovalsDecide,
	reliantv1connect.ApprovalServiceBatchApproveProcedure: fat.ScopeApprovalsDecide,
	reliantv1connect.ApprovalServiceBatchDenyProcedure:    fat.ScopeApprovalsDecide,

	// Reliant Engine (reliant.engine.v1) runs need the same scopes as
	// reliant.v1's: an app's key holds runs:start, runs:read, runs:control.
	enginev1connect.EngineRunServiceStartRunProcedure:        fat.ScopeRunsStart,
	enginev1connect.EngineRunServiceGetRunProcedure:          fat.ScopeRunsRead,
	enginev1connect.EngineRunServiceListRunsProcedure:        fat.ScopeRunsRead,
	enginev1connect.EngineRunServiceStreamRunEventsProcedure: fat.ScopeRunsRead,
	enginev1connect.EngineRunServiceCancelRunProcedure:       fat.ScopeRunsControl,

	// Reliant Engine's end users (reliant.engine.v1 EngineEndUserService):
	// managing them and minting their session tokens is starting runs for
	// them; reading them is reading runs. No new scope (engine design §4.2).
	enginev1connect.EngineEndUserServiceUpsertEndUserProcedure:      fat.ScopeRunsStart,
	enginev1connect.EngineEndUserServiceDeleteEndUserProcedure:      fat.ScopeRunsStart,
	enginev1connect.EngineEndUserServiceCreateSessionTokenProcedure: fat.ScopeRunsStart,
	enginev1connect.EngineEndUserServiceGetEndUserProcedure:         fat.ScopeRunsRead,
	enginev1connect.EngineEndUserServiceListEndUsersProcedure:       fat.ScopeRunsRead,

	// Reliant Engine's human in the loop: listing what runs wait on is
	// reading runs; an end user's session token holds approvals:decide and
	// questions:answer, granted explicitly (explicitScopeProcedures).
	enginev1connect.EngineApprovalServiceListPendingProcedure: fat.ScopeRunsRead,
	enginev1connect.EngineApprovalServiceDecideProcedure:      fat.ScopeApprovalsDecide,
	enginev1connect.EngineApprovalServiceAnswerProcedure:      fat.ScopeQuestionsAnswer,

	// Its published workflow catalog: reading what the app may run is
	// runs:read; publishing, deprecating and promoting change what its runs
	// and automations execute, which is triggers:manage (there is no
	// narrower workflow scope yet).
	enginev1connect.EngineWorkflowServiceListWorkflowsProcedure:            fat.ScopeRunsRead,
	enginev1connect.EngineWorkflowServiceGetWorkflowProcedure:              fat.ScopeRunsRead,
	enginev1connect.EngineWorkflowServiceValidateWorkflowProcedure:         fat.ScopeRunsRead,
	enginev1connect.EngineWorkflowServicePublishWorkflowProcedure:          fat.ScopeTriggersManage,
	enginev1connect.EngineWorkflowServiceDeprecateWorkflowVersionProcedure: fat.ScopeTriggersManage,
	enginev1connect.EngineWorkflowServicePromoteWorkflowVersionProcedure:   fat.ScopeTriggersManage,

	// Engine's webhook endpoints are subscriptions to the org's run events:
	// managing them is triggers:manage (as a trigger's webhook token is),
	// and their delivery log, which names runs and events, is runs:read.
	enginev1connect.EngineWebhookEndpointServiceCreateWebhookEndpointProcedure:       fat.ScopeTriggersManage,
	enginev1connect.EngineWebhookEndpointServiceListWebhookEndpointsProcedure:        fat.ScopeTriggersManage,
	enginev1connect.EngineWebhookEndpointServiceGetWebhookEndpointProcedure:          fat.ScopeTriggersManage,
	enginev1connect.EngineWebhookEndpointServiceUpdateWebhookEndpointProcedure:       fat.ScopeTriggersManage,
	enginev1connect.EngineWebhookEndpointServiceDeleteWebhookEndpointProcedure:       fat.ScopeTriggersManage,
	enginev1connect.EngineWebhookEndpointServiceRotateWebhookEndpointSecretProcedure: fat.ScopeTriggersManage,
	enginev1connect.EngineWebhookEndpointServiceListWebhookDeliveriesProcedure:       fat.ScopeRunsRead,
	enginev1connect.EngineWebhookEndpointServiceRedeliverWebhookDeliveryProcedure:    fat.ScopeTriggersManage,
	enginev1connect.EngineUsageServiceGetUsageProcedure:                              fat.ScopeBillingRead,
	enginev1connect.EngineUsageServiceExportUsageProcedure:                           fat.ScopeBillingRead,

	// ── Everything else: reliant:api. ──────────────────────────────────
	// Grouped by service, sorted. A new rpc gets its row here (or above, with
	// a narrow scope forge defines for it).
	// reliant.v1.AccountService
	reliantv1connect.AccountServiceDeleteAccountProcedure:          fat.ScopeReliantAPI,
	reliantv1connect.AccountServicePreviewAccountDeletionProcedure: fat.ScopeReliantAPI,

	// reliant.v1.ApprovalService
	reliantv1connect.ApprovalServiceListApprovalsByChatProcedure: fat.ScopeReliantAPI,

	// reliant.v1.AttachmentService
	reliantv1connect.AttachmentServiceCreateFileReferenceProcedure: fat.ScopeReliantAPI,
	reliantv1connect.AttachmentServiceDeleteAttachmentProcedure:    fat.ScopeReliantAPI,
	reliantv1connect.AttachmentServiceGetAttachmentProcedure:       fat.ScopeReliantAPI,
	reliantv1connect.AttachmentServiceUploadAttachmentProcedure:    fat.ScopeReliantAPI,

	// reliant.v1.AutomationTakeoverService
	reliantv1connect.AutomationTakeoverServiceAcceptTriggerOfferProcedure:      fat.ScopeReliantAPI,
	reliantv1connect.AutomationTakeoverServiceAdoptTriggerProcedure:            fat.ScopeReliantAPI,
	reliantv1connect.AutomationTakeoverServiceListOrphanedAutomationsProcedure: fat.ScopeReliantAPI,
	reliantv1connect.AutomationTakeoverServiceListTriggerOffersProcedure:       fat.ScopeReliantAPI,
	reliantv1connect.AutomationTakeoverServiceRevokeTriggerOfferProcedure:      fat.ScopeReliantAPI,

	// reliant.v1.BackgroundService
	reliantv1connect.BackgroundServiceGetProcessOutputProcedure:    fat.ScopeReliantAPI,
	reliantv1connect.BackgroundServiceKillProcessProcedure:         fat.ScopeReliantAPI,
	reliantv1connect.BackgroundServiceListProcessesProcedure:       fat.ScopeReliantAPI,
	reliantv1connect.BackgroundServiceStreamProcessOutputProcedure: fat.ScopeReliantAPI,

	// reliant.v1.CatalogService
	reliantv1connect.CatalogServiceGetCELCompletionsProcedure:       fat.ScopeReliantAPI,
	reliantv1connect.CatalogServiceGetCatalogEntryProcedure:         fat.ScopeReliantAPI,
	reliantv1connect.CatalogServiceListAvailableModelsProcedure:     fat.ScopeReliantAPI,
	reliantv1connect.CatalogServiceListCatalogIntegrationsProcedure: fat.ScopeReliantAPI,
	reliantv1connect.CatalogServiceListInputOptionsProcedure:        fat.ScopeReliantAPI,
	reliantv1connect.CatalogServiceListModelsProcedure:              fat.ScopeReliantAPI,
	reliantv1connect.CatalogServiceListModelsByProviderProcedure:    fat.ScopeReliantAPI,
	reliantv1connect.CatalogServiceListNodesProcedure:               fat.ScopeReliantAPI,
	reliantv1connect.CatalogServiceListToolsProcedure:               fat.ScopeReliantAPI,
	reliantv1connect.CatalogServiceSearchCatalogProcedure:           fat.ScopeReliantAPI,

	// reliant.v1.ChangeAttributionService
	reliantv1connect.ChangeAttributionServiceListChangeContributionsProcedure: fat.ScopeReliantAPI,

	// reliant.v1.ChatService
	reliantv1connect.ChatServiceAdoptChatProcedure:                 fat.ScopeReliantAPI,
	reliantv1connect.ChatServiceAppendVoiceTranscriptProcedure:     fat.ScopeReliantAPI,
	reliantv1connect.ChatServiceAttachProjectToChatProcedure:       fat.ScopeReliantAPI,
	reliantv1connect.ChatServiceBranchChatProcedure:                fat.ScopeReliantAPI,
	reliantv1connect.ChatServiceCancelQueuedAgentMessageProcedure:  fat.ScopeReliantAPI,
	reliantv1connect.ChatServiceCompactChatProcedure:               fat.ScopeReliantAPI,
	reliantv1connect.ChatServiceContinueChatInProjectProcedure:     fat.ScopeReliantAPI,
	reliantv1connect.ChatServiceDeleteChatProcedure:                fat.ScopeReliantAPI,
	reliantv1connect.ChatServiceDetachProjectFromChatProcedure:     fat.ScopeReliantAPI,
	reliantv1connect.ChatServiceDismissChatProcedure:               fat.ScopeReliantAPI,
	reliantv1connect.ChatServiceGetChatProcedure:                   fat.ScopeReliantAPI,
	reliantv1connect.ChatServiceGetChatUpdatesProcedure:            fat.ScopeReliantAPI,
	reliantv1connect.ChatServiceGetContentBlockBodiesProcedure:     fat.ScopeReliantAPI,
	reliantv1connect.ChatServiceGetThreadWorkflowInputsProcedure:   fat.ScopeReliantAPI,
	reliantv1connect.ChatServiceGetNewChatMachineProcedure:         fat.ScopeReliantAPI,
	reliantv1connect.ChatServiceGetToolResultProcedure:             fat.ScopeReliantAPI,
	reliantv1connect.ChatServiceGetWorkflowExecutionsProcedure:     fat.ScopeReliantAPI,
	reliantv1connect.ChatServiceGetWorkflowNodeExecutionsProcedure: fat.ScopeReliantAPI,
	reliantv1connect.ChatServiceInterruptThreadProcedure:           fat.ScopeReliantAPI,
	reliantv1connect.ChatServiceListArchivedChatsProcedure:         fat.ScopeReliantAPI,
	reliantv1connect.ChatServiceListBranchesProcedure:              fat.ScopeReliantAPI,
	reliantv1connect.ChatServiceListChatPlansProcedure:             fat.ScopeReliantAPI,
	reliantv1connect.ChatServiceListChatPullRequestsProcedure:      fat.ScopeReliantAPI,
	reliantv1connect.ChatServiceListChatProjectsProcedure:          fat.ScopeReliantAPI,
	reliantv1connect.ChatServiceListChatsProcedure:                 fat.ScopeReliantAPI,
	reliantv1connect.ChatServiceListMessagesProcedure:              fat.ScopeReliantAPI,
	reliantv1connect.ChatServiceListQueuedAgentMessagesProcedure:   fat.ScopeReliantAPI,
	reliantv1connect.ChatServiceListStepExecutionsProcedure:        fat.ScopeReliantAPI,
	reliantv1connect.ChatServiceMarkUnreadChatProcedure:            fat.ScopeReliantAPI,
	reliantv1connect.ChatServiceMoveChatToProjectProcedure:         fat.ScopeReliantAPI,
	reliantv1connect.ChatServicePauseChatProcedure:                 fat.ScopeReliantAPI,
	reliantv1connect.ChatServiceResumeChatProcedure:                fat.ScopeReliantAPI,
	reliantv1connect.ChatServiceRetryUsageLimitWaitProcedure:       fat.ScopeReliantAPI,
	reliantv1connect.ChatServiceRunNowProcedure:                    fat.ScopeReliantAPI,
	reliantv1connect.ChatServiceSearchChatsProcedure:               fat.ScopeReliantAPI,
	reliantv1connect.ChatServiceSendAgentMessageProcedure:          fat.ScopeReliantAPI,
	reliantv1connect.ChatServiceSendMessageProcedure:               fat.ScopeReliantAPI,
	reliantv1connect.ChatServiceSetChatDaemonProcedure:             fat.ScopeReliantAPI,
	reliantv1connect.ChatServiceStartChatProcedure:                 fat.ScopeReliantAPI,
	reliantv1connect.ChatServiceTerminateChatProcedure:             fat.ScopeReliantAPI,
	reliantv1connect.ChatServiceUnadoptChatProcedure:               fat.ScopeReliantAPI,
	reliantv1connect.ChatServiceUpdateChatProcedure:                fat.ScopeReliantAPI,
	reliantv1connect.ChatServiceUpdateChatProviderPolicyProcedure:  fat.ScopeReliantAPI,
	reliantv1connect.ChatServiceUpdateChatStateProcedure:           fat.ScopeReliantAPI,
	reliantv1connect.ChatServiceUpdateWorkflowParamsProcedure:      fat.ScopeReliantAPI,

	// reliant.v1.ChatTraceService
	reliantv1connect.ChatTraceServiceGetChatTraceProcedure: fat.ScopeReliantAPI,

	// reliant.v1.ConnectionService
	reliantv1connect.ConnectionServiceCompleteOAuthProcedure:                fat.ScopeReliantAPI,
	reliantv1connect.ConnectionServiceCreateApiKeyConnectionProcedure:       fat.ScopeReliantAPI,
	reliantv1connect.ConnectionServiceCreateReliantTokenConnectionProcedure: fat.ScopeReliantAPI,
	reliantv1connect.ConnectionServiceDecideConnectionGrantRequestProcedure: fat.ScopeReliantAPI,
	reliantv1connect.ConnectionServiceDeleteConnectionProcedure:             fat.ScopeReliantAPI,
	reliantv1connect.ConnectionServiceGetConnectionProcedure:                fat.ScopeReliantAPI,
	reliantv1connect.ConnectionServiceGrantConnectionProcedure:              fat.ScopeReliantAPI,
	reliantv1connect.ConnectionServiceListConnectionEventsProcedure:         fat.ScopeReliantAPI,
	reliantv1connect.ConnectionServiceListConnectionGrantRequestsProcedure:  fat.ScopeReliantAPI,
	reliantv1connect.ConnectionServiceListConnectionGrantsProcedure:         fat.ScopeReliantAPI,
	reliantv1connect.ConnectionServiceListConnectionsProcedure:              fat.ScopeReliantAPI,
	reliantv1connect.ConnectionServiceListIntegrationsProcedure:             fat.ScopeReliantAPI,
	reliantv1connect.ConnectionServicePreviewWorkflowDigestProcedure:        fat.ScopeReliantAPI,
	reliantv1connect.ConnectionServiceRenameConnectionProcedure:             fat.ScopeReliantAPI,
	reliantv1connect.ConnectionServiceRequestConnectionGrantProcedure:       fat.ScopeReliantAPI,
	reliantv1connect.ConnectionServiceRevokeConnectionGrantProcedure:        fat.ScopeReliantAPI,
	reliantv1connect.ConnectionServiceSetAttendedAgentAccessProcedure:       fat.ScopeReliantAPI,
	reliantv1connect.ConnectionServiceSetDefaultConnectionProcedure:         fat.ScopeReliantAPI,
	reliantv1connect.ConnectionServiceStartOAuthProcedure:                   fat.ScopeReliantAPI,
	reliantv1connect.ConnectionServiceTestConnectionProcedure:               fat.ScopeReliantAPI,

	// reliant.v1.ConnectorService
	reliantv1connect.ConnectorServiceAuthorizeClientProcedure:           fat.ScopeReliantAPI,
	reliantv1connect.ConnectorServiceCreateConnectorProcedure:           fat.ScopeReliantAPI,
	reliantv1connect.ConnectorServiceListAuthorizedClientsProcedure:     fat.ScopeReliantAPI,
	reliantv1connect.ConnectorServiceListAvailableToolsProcedure:        fat.ScopeReliantAPI,
	reliantv1connect.ConnectorServiceListConnectorActivityProcedure:     fat.ScopeReliantAPI,
	reliantv1connect.ConnectorServiceListConnectorsProcedure:            fat.ScopeReliantAPI,
	reliantv1connect.ConnectorServiceRevokeClientAuthorizationProcedure: fat.ScopeReliantAPI,
	reliantv1connect.ConnectorServiceRevokeConnectorProcedure:           fat.ScopeReliantAPI,

	// reliant.v1.CoverageSourceService
	reliantv1connect.CoverageSourceServiceGetCoverageSourceProcedure: fat.ScopeReliantAPI,

	// reliant.v1.DaemonRegistryService
	reliantv1connect.DaemonRegistryServiceClearMachineCachesProcedure:     fat.ScopeReliantAPI,
	reliantv1connect.DaemonRegistryServiceDeleteMachinePoolProcedure:      fat.ScopeReliantAPI,
	reliantv1connect.DaemonRegistryServiceGetDaemonProcedure:              fat.ScopeReliantAPI,
	reliantv1connect.DaemonRegistryServiceGetMachineDrivesProcedure:       fat.ScopeReliantAPI,
	reliantv1connect.DaemonRegistryServiceGetMachineHistoryProcedure:      fat.ScopeReliantAPI,
	reliantv1connect.DaemonRegistryServiceListDaemonsProcedure:            fat.ScopeReliantAPI,
	reliantv1connect.DaemonRegistryServiceListMachinePoolsProcedure:       fat.ScopeReliantAPI,
	reliantv1connect.DaemonRegistryServicePutMachinePoolProcedure:         fat.ScopeReliantAPI,
	reliantv1connect.DaemonRegistryServiceRefreshLocalModelsProcedure:     fat.ScopeReliantAPI,
	reliantv1connect.DaemonRegistryServiceRenameMachineProcedure:          fat.ScopeReliantAPI,
	reliantv1connect.DaemonRegistryServiceResolveDaemonProcedure:          fat.ScopeReliantAPI,
	reliantv1connect.DaemonRegistryServiceResumeDaemonProcedure:           fat.ScopeReliantAPI,
	reliantv1connect.DaemonRegistryServiceSetDefaultDaemonProcedure:       fat.ScopeReliantAPI,
	reliantv1connect.DaemonRegistryServiceSetLocalModelEndpointsProcedure: fat.ScopeReliantAPI,
	reliantv1connect.DaemonRegistryServiceSetMachineDriveSudoProcedure:    fat.ScopeReliantAPI,
	reliantv1connect.DaemonRegistryServiceSetMachineLabelsProcedure:       fat.ScopeReliantAPI,

	// reliant.v1.DaemonService
	reliantv1connect.DaemonServiceCloseOAuthHelperProcedure: fat.ScopeReliantAPI,
	reliantv1connect.DaemonServiceOpenOAuthHelperProcedure:  fat.ScopeReliantAPI,
	reliantv1connect.DaemonServiceStartOAuthFlowProcedure:   fat.ScopeReliantAPI,

	// reliant.v1.FileSystemService
	reliantv1connect.FileSystemServiceAbortFileUploadProcedure:        fat.ScopeReliantAPI,
	reliantv1connect.FileSystemServiceBeginFileUploadProcedure:        fat.ScopeReliantAPI,
	reliantv1connect.FileSystemServiceCommitFileUploadProcedure:       fat.ScopeReliantAPI,
	reliantv1connect.FileSystemServiceCopyFileProcedure:               fat.ScopeReliantAPI,
	reliantv1connect.FileSystemServiceCreateDirectoryProcedure:        fat.ScopeReliantAPI,
	reliantv1connect.FileSystemServiceCreateFileOrFolderProcedure:     fat.ScopeReliantAPI,
	reliantv1connect.FileSystemServiceDeleteFileOrFolderProcedure:     fat.ScopeReliantAPI,
	reliantv1connect.FileSystemServiceDownloadFileProcedure:           fat.ScopeReliantAPI,
	reliantv1connect.FileSystemServiceGetFileContentProcedure:         fat.ScopeReliantAPI,
	reliantv1connect.FileSystemServiceGetFileMetadataProcedure:        fat.ScopeReliantAPI,
	reliantv1connect.FileSystemServiceGetFilePreviewProcedure:         fat.ScopeReliantAPI,
	reliantv1connect.FileSystemServiceGetFilePreviewInfoProcedure:     fat.ScopeReliantAPI,
	reliantv1connect.FileSystemServiceGetFileTreeProcedure:            fat.ScopeReliantAPI,
	reliantv1connect.FileSystemServiceGetFileUploadStatusProcedure:    fat.ScopeReliantAPI,
	reliantv1connect.FileSystemServiceGetFolderArchiveStatusProcedure: fat.ScopeReliantAPI,
	reliantv1connect.FileSystemServiceListDirectoryProcedure:          fat.ScopeReliantAPI,
	reliantv1connect.FileSystemServiceListMachineDirectoryProcedure:   fat.ScopeReliantAPI,
	reliantv1connect.FileSystemServiceListFilePathsProcedure:          fat.ScopeReliantAPI,
	reliantv1connect.FileSystemServicePrepareFolderArchiveProcedure:   fat.ScopeReliantAPI,
	reliantv1connect.FileSystemServiceReadFileRangeProcedure:          fat.ScopeReliantAPI,
	reliantv1connect.FileSystemServiceReleaseFolderArchiveProcedure:   fat.ScopeReliantAPI,
	reliantv1connect.FileSystemServiceReplaceInFilesProcedure:         fat.ScopeReliantAPI,
	reliantv1connect.FileSystemServiceSaveFileContentProcedure:        fat.ScopeReliantAPI,
	reliantv1connect.FileSystemServiceSearchFilesProcedure:            fat.ScopeReliantAPI,
	reliantv1connect.FileSystemServiceUploadFileChunkProcedure:        fat.ScopeReliantAPI,

	// reliant.v1.ForgeService
	reliantv1connect.ForgeServiceApplyPromoteProcedure:    fat.ScopeReliantAPI,
	reliantv1connect.ForgeServiceGetDeployStatusProcedure: fat.ScopeReliantAPI,
	reliantv1connect.ForgeServiceGetEnvShapeProcedure:     fat.ScopeReliantAPI,
	reliantv1connect.ForgeServiceGetEnvStatusProcedure:    fat.ScopeReliantAPI,
	reliantv1connect.ForgeServiceGetTopologyProcedure:     fat.ScopeReliantAPI,
	reliantv1connect.ForgeServiceListSecretsProcedure:     fat.ScopeReliantAPI,
	reliantv1connect.ForgeServicePlanDeployProcedure:      fat.ScopeReliantAPI,
	reliantv1connect.ForgeServicePlanPromoteProcedure:     fat.ScopeReliantAPI,
	reliantv1connect.ForgeServiceStartDeployProcedure:     fat.ScopeReliantAPI,
	reliantv1connect.ForgeServiceStartDeployPlanProcedure: fat.ScopeReliantAPI,
	reliantv1connect.ForgeServiceVerifyEnvProcedure:       fat.ScopeReliantAPI,

	// reliant.v1.GtmService
	reliantv1connect.GtmServiceAckCrmSyncProcedure:                 fat.ScopeReliantAPI,
	reliantv1connect.GtmServiceActivateAdProcedure:                 fat.ScopeReliantAPI,
	reliantv1connect.GtmServiceActivateShareLinkProcedure:          fat.ScopeReliantAPI,
	reliantv1connect.GtmServiceAddCampaignStepProcedure:            fat.ScopeReliantAPI,
	reliantv1connect.GtmServiceAddContactsToCampaignProcedure:      fat.ScopeReliantAPI,
	reliantv1connect.GtmServiceAddEventContactsProcedure:           fat.ScopeReliantAPI,
	reliantv1connect.GtmServiceAddSuppressionProcedure:             fat.ScopeReliantAPI,
	reliantv1connect.GtmServiceApplyCampaignTemplateProcedure:      fat.ScopeReliantAPI,
	reliantv1connect.GtmServiceCheckClaimsProcedure:                fat.ScopeReliantAPI,
	reliantv1connect.GtmServiceConfirmAssetUploadProcedure:         fat.ScopeReliantAPI,
	reliantv1connect.GtmServiceCreateAdPausedProcedure:             fat.ScopeReliantAPI,
	reliantv1connect.GtmServiceCreateAngleProcedure:                fat.ScopeReliantAPI,
	reliantv1connect.GtmServiceCreateAssetUploadProcedure:          fat.ScopeReliantAPI,
	reliantv1connect.GtmServiceCreateAutoRuleProcedure:             fat.ScopeReliantAPI,
	reliantv1connect.GtmServiceCreateCampaignProcedure:             fat.ScopeReliantAPI,
	reliantv1connect.GtmServiceCreateChannelProcedure:              fat.ScopeReliantAPI,
	reliantv1connect.GtmServiceCreateIdeaProcedure:                 fat.ScopeReliantAPI,
	reliantv1connect.GtmServiceCreateItemProcedure:                 fat.ScopeReliantAPI,
	reliantv1connect.GtmServiceCreateShareLinkProcedure:            fat.ScopeReliantAPI,
	reliantv1connect.GtmServiceCreateSignalProcedure:               fat.ScopeReliantAPI,
	reliantv1connect.GtmServiceCreateStrategyProcedure:             fat.ScopeReliantAPI,
	reliantv1connect.GtmServiceDeleteAssetProcedure:                fat.ScopeReliantAPI,
	reliantv1connect.GtmServiceDeleteAutoRuleProcedure:             fat.ScopeReliantAPI,
	reliantv1connect.GtmServiceDeleteContactProcedure:              fat.ScopeReliantAPI,
	reliantv1connect.GtmServiceDeleteEventProcedure:                fat.ScopeReliantAPI,
	reliantv1connect.GtmServiceDeleteEventSourceProcedure:          fat.ScopeReliantAPI,
	reliantv1connect.GtmServiceDeleteSignalMonitorProcedure:        fat.ScopeReliantAPI,
	reliantv1connect.GtmServiceDismissItemResponseProcedure:        fat.ScopeReliantAPI,
	reliantv1connect.GtmServiceGetAngleProcedure:                   fat.ScopeReliantAPI,
	reliantv1connect.GtmServiceGetApprovalSettingsProcedure:        fat.ScopeReliantAPI,
	reliantv1connect.GtmServiceGetAssetDownloadProcedure:           fat.ScopeReliantAPI,
	reliantv1connect.GtmServiceGetAssetProcedure:                   fat.ScopeReliantAPI,
	reliantv1connect.GtmServiceGetCampaignAttributionProcedure:     fat.ScopeReliantAPI,
	reliantv1connect.GtmServiceGetCampaignDefaultAngleProcedure:    fat.ScopeReliantAPI,
	reliantv1connect.GtmServiceGetCampaignProcedure:                fat.ScopeReliantAPI,
	reliantv1connect.GtmServiceGetChannelProcedure:                 fat.ScopeReliantAPI,
	reliantv1connect.GtmServiceGetDraftingBriefProcedure:           fat.ScopeReliantAPI,
	reliantv1connect.GtmServiceGetEventProcedure:                   fat.ScopeReliantAPI,
	reliantv1connect.GtmServiceGetFirstPartySourcesProcedure:       fat.ScopeReliantAPI,
	reliantv1connect.GtmServiceGetGtmAccessProcedure:               fat.ScopeReliantAPI,
	reliantv1connect.GtmServiceGetGtmAttentionProcedure:            fat.ScopeReliantAPI,
	reliantv1connect.GtmServiceGetGtmBlogProcedure:                 fat.ScopeReliantAPI,
	reliantv1connect.GtmServiceGetGtmOrgEnablementProcedure:        fat.ScopeReliantAPI,
	reliantv1connect.GtmServiceGetGtmSettingsProcedure:             fat.ScopeReliantAPI,
	reliantv1connect.GtmServiceGetIdeaProcedure:                    fat.ScopeReliantAPI,
	reliantv1connect.GtmServiceGetItemProcedure:                    fat.ScopeReliantAPI,
	reliantv1connect.GtmServiceGetItemThreadProcedure:              fat.ScopeReliantAPI,
	reliantv1connect.GtmServiceGetPositioningProcedure:             fat.ScopeReliantAPI,
	reliantv1connect.GtmServiceGetSignalProcedure:                  fat.ScopeReliantAPI,
	reliantv1connect.GtmServiceGetStrategyLibraryEntryProcedure:    fat.ScopeReliantAPI,
	reliantv1connect.GtmServiceGetStrategyProcedure:                fat.ScopeReliantAPI,
	reliantv1connect.GtmServiceGetStyleGuidesProcedure:             fat.ScopeReliantAPI,
	reliantv1connect.GtmServiceGetWorkflowTemplateProcedure:        fat.ScopeReliantAPI,
	reliantv1connect.GtmServiceImportContactsCSVProcedure:          fat.ScopeReliantAPI,
	reliantv1connect.GtmServiceLinkCampaignWorkflowProcedure:       fat.ScopeReliantAPI,
	reliantv1connect.GtmServiceListAccountsProcedure:               fat.ScopeReliantAPI,
	reliantv1connect.GtmServiceListAdsProcedure:                    fat.ScopeReliantAPI,
	reliantv1connect.GtmServiceListAnglesProcedure:                 fat.ScopeReliantAPI,
	reliantv1connect.GtmServiceListAssetsProcedure:                 fat.ScopeReliantAPI,
	reliantv1connect.GtmServiceListAutoActionsProcedure:            fat.ScopeReliantAPI,
	reliantv1connect.GtmServiceListCampaignStepsProcedure:          fat.ScopeReliantAPI,
	reliantv1connect.GtmServiceListCampaignTemplatesProcedure:      fat.ScopeReliantAPI,
	reliantv1connect.GtmServiceListCampaignWorkflowsProcedure:      fat.ScopeReliantAPI,
	reliantv1connect.GtmServiceListCampaignsProcedure:              fat.ScopeReliantAPI,
	reliantv1connect.GtmServiceListChannelsProcedure:               fat.ScopeReliantAPI,
	reliantv1connect.GtmServiceListClaimsProcedure:                 fat.ScopeReliantAPI,
	reliantv1connect.GtmServiceListContactsProcedure:               fat.ScopeReliantAPI,
	reliantv1connect.GtmServiceListCrmConnectorsProcedure:          fat.ScopeReliantAPI,
	reliantv1connect.GtmServiceListCrmOutboxProcedure:              fat.ScopeReliantAPI,
	reliantv1connect.GtmServiceListEventSourcesProcedure:           fat.ScopeReliantAPI,
	reliantv1connect.GtmServiceListEventsProcedure:                 fat.ScopeReliantAPI,
	reliantv1connect.GtmServiceListGmailSendAsProcedure:            fat.ScopeReliantAPI,
	reliantv1connect.GtmServiceListGtmWorkflowsProcedure:           fat.ScopeReliantAPI,
	reliantv1connect.GtmServiceListIdeasProcedure:                  fat.ScopeReliantAPI,
	reliantv1connect.GtmServiceListItemsProcedure:                  fat.ScopeReliantAPI,
	reliantv1connect.GtmServiceListMetricSnapshotsProcedure:        fat.ScopeReliantAPI,
	reliantv1connect.GtmServiceListPositioningRevisionsProcedure:   fat.ScopeReliantAPI,
	reliantv1connect.GtmServiceListShareLinksProcedure:             fat.ScopeReliantAPI,
	reliantv1connect.GtmServiceListShareViewsProcedure:             fat.ScopeReliantAPI,
	reliantv1connect.GtmServiceListSignalMonitorsProcedure:         fat.ScopeReliantAPI,
	reliantv1connect.GtmServiceListSignalsProcedure:                fat.ScopeReliantAPI,
	reliantv1connect.GtmServiceListStrategiesProcedure:             fat.ScopeReliantAPI,
	reliantv1connect.GtmServiceListStrategyLibraryProcedure:        fat.ScopeReliantAPI,
	reliantv1connect.GtmServiceListSuppressionsProcedure:           fat.ScopeReliantAPI,
	reliantv1connect.GtmServiceListWorkflowTemplatesProcedure:      fat.ScopeReliantAPI,
	reliantv1connect.GtmServiceMarkItemEmailSentProcedure:          fat.ScopeReliantAPI,
	reliantv1connect.GtmServicePauseAdProcedure:                    fat.ScopeReliantAPI,
	reliantv1connect.GtmServicePublishItemToBlogProcedure:          fat.ScopeReliantAPI,
	reliantv1connect.GtmServiceRecordItemPublicationProcedure:      fat.ScopeReliantAPI,
	reliantv1connect.GtmServiceRemoveEventContactProcedure:         fat.ScopeReliantAPI,
	reliantv1connect.GtmServiceRemoveSuppressionProcedure:          fat.ScopeReliantAPI,
	reliantv1connect.GtmServiceRenderDeckProcedure:                 fat.ScopeReliantAPI,
	reliantv1connect.GtmServiceReorderCampaignStepsProcedure:       fat.ScopeReliantAPI,
	reliantv1connect.GtmServiceResetWorkAttemptProcedure:           fat.ScopeReliantAPI,
	reliantv1connect.GtmServiceResolveItemSendProcedure:            fat.ScopeReliantAPI,
	reliantv1connect.GtmServiceRestorePositioningRevisionProcedure: fat.ScopeReliantAPI,
	reliantv1connect.GtmServiceRetryCrmSyncProcedure:               fat.ScopeReliantAPI,
	reliantv1connect.GtmServiceRevokeShareLinkProcedure:            fat.ScopeReliantAPI,
	reliantv1connect.GtmServiceSaveAdDraftProcedure:                fat.ScopeReliantAPI,
	reliantv1connect.GtmServiceSaveGtmBlogProcedure:                fat.ScopeReliantAPI,
	reliantv1connect.GtmServiceSetAdCapsProcedure:                  fat.ScopeReliantAPI,
	reliantv1connect.GtmServiceSetAutoRulesPausedProcedure:         fat.ScopeReliantAPI,
	reliantv1connect.GtmServiceSetAutoSendCapsProcedure:            fat.ScopeReliantAPI,
	reliantv1connect.GtmServiceSetCampaignContactStatusProcedure:   fat.ScopeReliantAPI,
	reliantv1connect.GtmServiceSetCampaignDefaultAngleProcedure:    fat.ScopeReliantAPI,
	reliantv1connect.GtmServiceSetEventStatusProcedure:             fat.ScopeReliantAPI,
	reliantv1connect.GtmServiceSetGtmOrgEnabledProcedure:           fat.ScopeReliantAPI,
	reliantv1connect.GtmServiceSetIdeaStatusProcedure:              fat.ScopeReliantAPI,
	reliantv1connect.GtmServiceTestCrmConnectorProcedure:           fat.ScopeReliantAPI,
	reliantv1connect.GtmServiceUnlinkCampaignWorkflowProcedure:     fat.ScopeReliantAPI,
	reliantv1connect.GtmServiceUnpublishItemFromBlogProcedure:      fat.ScopeReliantAPI,
	reliantv1connect.GtmServiceUpdateAngleProcedure:                fat.ScopeReliantAPI,
	reliantv1connect.GtmServiceUpdateAutoRuleProcedure:             fat.ScopeReliantAPI,
	reliantv1connect.GtmServiceUpdateCampaignProcedure:             fat.ScopeReliantAPI,
	reliantv1connect.GtmServiceUpdateCampaignStepProcedure:         fat.ScopeReliantAPI,
	reliantv1connect.GtmServiceUpdateChannelProcedure:              fat.ScopeReliantAPI,
	reliantv1connect.GtmServiceUpdateFirstPartySourcesProcedure:    fat.ScopeReliantAPI,
	reliantv1connect.GtmServiceUpdateGtmEventPreferencesProcedure:  fat.ScopeReliantAPI,
	reliantv1connect.GtmServiceUpdateGtmSettingsProcedure:          fat.ScopeReliantAPI,
	reliantv1connect.GtmServiceUpdateIdeaProcedure:                 fat.ScopeReliantAPI,
	reliantv1connect.GtmServiceUpdateItemProcedure:                 fat.ScopeReliantAPI,
	reliantv1connect.GtmServiceUpdatePositioningProcedure:          fat.ScopeReliantAPI,
	reliantv1connect.GtmServiceUpdateShareLinkProcedure:            fat.ScopeReliantAPI,
	reliantv1connect.GtmServiceUpdateSignalProcedure:               fat.ScopeReliantAPI,
	reliantv1connect.GtmServiceUpdateStrategyProcedure:             fat.ScopeReliantAPI,
	reliantv1connect.GtmServiceUpdateStyleGuideProcedure:           fat.ScopeReliantAPI,
	reliantv1connect.GtmServiceUpsertAccountProcedure:              fat.ScopeReliantAPI,
	reliantv1connect.GtmServiceUpsertCampaignTemplateProcedure:     fat.ScopeReliantAPI,
	reliantv1connect.GtmServiceUpsertClaimProcedure:                fat.ScopeReliantAPI,
	reliantv1connect.GtmServiceUpsertContactProcedure:              fat.ScopeReliantAPI,
	reliantv1connect.GtmServiceUpsertCrmConnectorProcedure:         fat.ScopeReliantAPI,
	reliantv1connect.GtmServiceUpsertEventProcedure:                fat.ScopeReliantAPI,
	reliantv1connect.GtmServiceUpsertEventSourceProcedure:          fat.ScopeReliantAPI,
	reliantv1connect.GtmServiceUpsertMetricSnapshotProcedure:       fat.ScopeReliantAPI,
	reliantv1connect.GtmServiceUpsertSignalMonitorProcedure:        fat.ScopeReliantAPI,
	reliantv1connect.GtmServiceUpsertWorkflowTemplateProcedure:     fat.ScopeReliantAPI,
	reliantv1connect.GtmServiceUseLibraryStrategyProcedure:         fat.ScopeReliantAPI,

	// reliant.v1.InboxService
	reliantv1connect.InboxServiceCleanupStorageProcedure:           fat.ScopeReliantAPI,
	reliantv1connect.InboxServiceForgetStorageWorktreeProcedure:    fat.ScopeReliantAPI,
	reliantv1connect.InboxServiceKeepMarkedWorktreeProcedure:       fat.ScopeReliantAPI,
	reliantv1connect.InboxServiceReclaimMarkedWorktreeNowProcedure: fat.ScopeReliantAPI,

	// reliant.v1.MCPService
	reliantv1connect.MCPServiceGetServerProcedure:          fat.ScopeReliantAPI,
	reliantv1connect.MCPServiceGetServerToolsProcedure:     fat.ScopeReliantAPI,
	reliantv1connect.MCPServiceInstallServerProcedure:      fat.ScopeReliantAPI,
	reliantv1connect.MCPServiceListRecommendedProcedure:    fat.ScopeReliantAPI,
	reliantv1connect.MCPServiceListServersProcedure:        fat.ScopeReliantAPI,
	reliantv1connect.MCPServiceMoveServerScopeProcedure:    fat.ScopeReliantAPI,
	reliantv1connect.MCPServiceRestartServerProcedure:      fat.ScopeReliantAPI,
	reliantv1connect.MCPServiceSetServerEnabledProcedure:   fat.ScopeReliantAPI,
	reliantv1connect.MCPServiceUninstallServerProcedure:    fat.ScopeReliantAPI,
	reliantv1connect.MCPServiceUpdateServerConfigProcedure: fat.ScopeReliantAPI,

	// reliant.v1.LightToolService: reads of the caller's own chat, with the
	// connections and grants the caller already has; scoped as the chat's rpcs.
	reliantv1connect.LightToolServiceListLightToolsProcedure: fat.ScopeReliantAPI,
	reliantv1connect.LightToolServiceRunLightToolProcedure:   fat.ScopeReliantAPI,

	// reliant.v1.NotificationService: how the caller is told of their Inbox
	// outside the app. A person's only (auth.RequirePerson in the handler),
	// whatever the token's scopes.
	reliantv1connect.NotificationServiceGetNotificationSettingsProcedure:    fat.ScopeReliantAPI,
	reliantv1connect.NotificationServiceUpdateNotificationSettingsProcedure: fat.ScopeReliantAPI,
	reliantv1connect.NotificationServiceSendTestNotificationProcedure:       fat.ScopeReliantAPI,

	// reliant.v1.PushService: where the caller's own notifications are sent. A
	// person's only (auth.RequirePerson in the handler), whatever the token's
	// scopes.
	reliantv1connect.PushServiceListPushDevicesProcedure:    fat.ScopeReliantAPI,
	reliantv1connect.PushServiceRegisterPushDeviceProcedure: fat.ScopeReliantAPI,
	reliantv1connect.PushServiceRemovePushDeviceProcedure:   fat.ScopeReliantAPI,
	reliantv1connect.PushServiceSendTestPushProcedure:       fat.ScopeReliantAPI,

	// reliant.v1.MemoryService: the caller's own memory, as the Memory page
	// reads it. Approving and review decisions are a person's
	// (auth.RequirePerson in the handler), whatever the token's scopes.
	reliantv1connect.MemoryServiceListMemoriesProcedure:            fat.ScopeReliantAPI,
	reliantv1connect.MemoryServiceListReviewCandidatesProcedure:    fat.ScopeReliantAPI,
	reliantv1connect.MemoryServiceMarkReviewShownProcedure:         fat.ScopeReliantAPI,
	reliantv1connect.MemoryServiceRecallProcedure:                  fat.ScopeReliantAPI,
	reliantv1connect.MemoryServiceRememberProcedure:                fat.ScopeReliantAPI,
	reliantv1connect.MemoryServiceResolveReviewProcedure:           fat.ScopeReliantAPI,
	reliantv1connect.MemoryServiceReviseProcedure:                  fat.ScopeReliantAPI,
	reliantv1connect.MemoryServiceGetMemoryProcedure:               fat.ScopeReliantAPI,
	reliantv1connect.MemoryServiceDeleteMemoryProcedure:            fat.ScopeReliantAPI,
	reliantv1connect.MemoryServiceForgetChatMemoriesProcedure:      fat.ScopeReliantAPI,
	reliantv1connect.MemoryServiceListMemoryNamespacesProcedure:    fat.ScopeReliantAPI,
	reliantv1connect.MemoryServiceGetMemorySettingsProcedure:       fat.ScopeReliantAPI,
	reliantv1connect.MemoryServiceUpdateMemorySettingsProcedure:    fat.ScopeReliantAPI,
	reliantv1connect.MemoryServiceGetOrgMemorySettingsProcedure:    fat.ScopeReliantAPI,
	reliantv1connect.MemoryServiceUpdateOrgMemorySettingsProcedure: fat.ScopeReliantAPI,

	// reliant.v1.MessageService
	reliantv1connect.MessageServiceGetMessageProcedure: fat.ScopeReliantAPI,

	// reliant.v1.ModelEndpointService
	reliantv1connect.ModelEndpointServiceCreateModelEndpointProcedure: fat.ScopeReliantAPI,
	reliantv1connect.ModelEndpointServiceDeleteModelEndpointProcedure: fat.ScopeReliantAPI,
	reliantv1connect.ModelEndpointServiceListModelEndpointsProcedure:  fat.ScopeReliantAPI,
	reliantv1connect.ModelEndpointServiceTestModelEndpointProcedure:   fat.ScopeReliantAPI,
	reliantv1connect.ModelEndpointServiceUpdateModelEndpointProcedure: fat.ScopeReliantAPI,

	// reliant.v1.OrgPolicyImpactService
	reliantv1connect.OrgPolicyImpactServiceGetPolicyEnforcementProcedure: fat.ScopeReliantAPI,
	reliantv1connect.OrgPolicyImpactServiceGetPolicyImpactProcedure:      fat.ScopeReliantAPI,

	// reliant.v1.OrgProviderAccountService
	reliantv1connect.OrgProviderAccountServiceAddOrgProviderAPIKeyProcedure:        fat.ScopeReliantAPI,
	reliantv1connect.OrgProviderAccountServiceBindOrgProviderWorkspaceProcedure:    fat.ScopeReliantAPI,
	reliantv1connect.OrgProviderAccountServiceDeleteOrgProviderAccountProcedure:    fat.ScopeReliantAPI,
	reliantv1connect.OrgProviderAccountServiceListOrgProviderAccountsProcedure:     fat.ScopeReliantAPI,
	reliantv1connect.OrgProviderAccountServiceListOrgProviderWorkspacesProcedure:   fat.ScopeReliantAPI,
	reliantv1connect.OrgProviderAccountServiceReleaseOrgProviderSeatProcedure:      fat.ScopeReliantAPI,
	reliantv1connect.OrgProviderAccountServiceReorderOrgProviderAccountsProcedure:  fat.ScopeReliantAPI,
	reliantv1connect.OrgProviderAccountServiceRotateOrgProviderAPIKeyProcedure:     fat.ScopeReliantAPI,
	reliantv1connect.OrgProviderAccountServiceSetOrgProviderAccountGrantsProcedure: fat.ScopeReliantAPI,
	reliantv1connect.OrgProviderAccountServiceUnbindOrgProviderWorkspaceProcedure:  fat.ScopeReliantAPI,
	reliantv1connect.OrgProviderAccountServiceUpdateOrgProviderAccountProcedure:    fat.ScopeReliantAPI,

	// reliant.v1.OrgUsageService
	reliantv1connect.OrgUsageServiceGetOrgLLMUsageProcedure: fat.ScopeReliantAPI,

	// reliant.v1.PackageCommandsService
	reliantv1connect.PackageCommandsServiceGetCommandFavoritesProcedure: fat.ScopeReliantAPI,
	reliantv1connect.PackageCommandsServiceGetProcessProcedure:          fat.ScopeReliantAPI,
	reliantv1connect.PackageCommandsServiceGetProcessLogsProcedure:      fat.ScopeReliantAPI,
	reliantv1connect.PackageCommandsServiceKillProcessProcedure:         fat.ScopeReliantAPI,
	reliantv1connect.PackageCommandsServiceListCommandsProcedure:        fat.ScopeReliantAPI,
	reliantv1connect.PackageCommandsServiceListProcessesProcedure:       fat.ScopeReliantAPI,
	reliantv1connect.PackageCommandsServiceRunCommandProcedure:          fat.ScopeReliantAPI,
	reliantv1connect.PackageCommandsServiceSetCommandFavoriteProcedure:  fat.ScopeReliantAPI,

	// reliant.v1.PipelineService
	reliantv1connect.PipelineServiceEnrolRepositoryProcedure:       fat.ScopeReliantAPI,
	reliantv1connect.PipelineServiceGetPipelineStateProcedure:      fat.ScopeReliantAPI,
	reliantv1connect.PipelineServiceListCapabilityGrantsProcedure:  fat.ScopeReliantAPI,
	reliantv1connect.PipelineServiceListQueueProcedure:             fat.ScopeReliantAPI,
	reliantv1connect.PipelineServiceRevokeCapabilityGrantProcedure: fat.ScopeReliantAPI,
	reliantv1connect.PipelineServiceSetPipelineModeProcedure:       fat.ScopeReliantAPI,

	// reliant.v1.PlanService
	reliantv1connect.PlanServiceCreatePlanProcedure:         fat.ScopeReliantAPI,
	reliantv1connect.PlanServiceDeletePlanProcedure:         fat.ScopeReliantAPI,
	reliantv1connect.PlanServiceGetPlanProcedure:            fat.ScopeReliantAPI,
	reliantv1connect.PlanServiceGetPlanByChatIdProcedure:    fat.ScopeReliantAPI,
	reliantv1connect.PlanServiceListPlanTasksProcedure:      fat.ScopeReliantAPI,
	reliantv1connect.PlanServiceListPlansByProjectProcedure: fat.ScopeReliantAPI,
	reliantv1connect.PlanServiceUpdatePlanProcedure:         fat.ScopeReliantAPI,

	// reliant.v1.PresetService
	reliantv1connect.PresetServiceCreatePresetProcedure:           fat.ScopeReliantAPI,
	reliantv1connect.PresetServiceDeletePresetProcedure:           fat.ScopeReliantAPI,
	reliantv1connect.PresetServiceGetDefaultPresetProcedure:       fat.ScopeReliantAPI,
	reliantv1connect.PresetServiceGetDefaultPresetsBatchProcedure: fat.ScopeReliantAPI,
	reliantv1connect.PresetServiceGetPresetProcedure:              fat.ScopeReliantAPI,
	reliantv1connect.PresetServiceListPresetsProcedure:            fat.ScopeReliantAPI,
	reliantv1connect.PresetServiceListPresetsForWorkflowProcedure: fat.ScopeReliantAPI,
	reliantv1connect.PresetServiceSetDefaultPresetProcedure:       fat.ScopeReliantAPI,
	reliantv1connect.PresetServiceUpdatePresetProcedure:           fat.ScopeReliantAPI,

	// reliant.v1.ProjectGroupService
	reliantv1connect.ProjectGroupServiceCreateProjectGroupProcedure: fat.ScopeReliantAPI,
	reliantv1connect.ProjectGroupServiceDeleteProjectGroupProcedure: fat.ScopeReliantAPI,
	reliantv1connect.ProjectGroupServiceGetProjectGroupProcedure:    fat.ScopeReliantAPI,
	reliantv1connect.ProjectGroupServiceListProjectGroupsProcedure:  fat.ScopeReliantAPI,
	reliantv1connect.ProjectGroupServiceUpdateProjectGroupProcedure: fat.ScopeReliantAPI,

	// reliant.v1.ProjectService
	reliantv1connect.ProjectServiceAttachProjectToDaemonProcedure:       fat.ScopeReliantAPI,
	reliantv1connect.ProjectServiceCreateProjectProcedure:               fat.ScopeReliantAPI,
	reliantv1connect.ProjectServiceCreateProjectFromRepoProcedure:       fat.ScopeReliantAPI,
	reliantv1connect.ProjectServiceDeleteProjectProcedure:               fat.ScopeReliantAPI,
	reliantv1connect.ProjectServiceDetachProjectFromDaemonProcedure:     fat.ScopeReliantAPI,
	reliantv1connect.ProjectServiceGetProjectProcedure:                  fat.ScopeReliantAPI,
	reliantv1connect.ProjectServiceGetProjectChangesProcedure:           fat.ScopeReliantAPI,
	reliantv1connect.ProjectServiceGetProjectGitBranchesProcedure:       fat.ScopeReliantAPI,
	reliantv1connect.ProjectServiceGetProjectGitInfoProcedure:           fat.ScopeReliantAPI,
	reliantv1connect.ProjectServiceGetProjectInitStatusProcedure:        fat.ScopeReliantAPI,
	reliantv1connect.ProjectServiceGetProjectMetadataProcedure:          fat.ScopeReliantAPI,
	reliantv1connect.ProjectServiceGetProjectOrgMoveProcedure:           fat.ScopeReliantAPI,
	reliantv1connect.ProjectServiceGetProjectPromptsProcedure:           fat.ScopeReliantAPI,
	reliantv1connect.ProjectServiceInitializeGitRepoProcedure:           fat.ScopeReliantAPI,
	reliantv1connect.ProjectServiceInitializeProjectProcedure:           fat.ScopeReliantAPI,
	reliantv1connect.ProjectServiceListDeletedProjectsProcedure:         fat.ScopeReliantAPI,
	reliantv1connect.ProjectServiceListProjectDaemonsProcedure:          fat.ScopeReliantAPI,
	reliantv1connect.ProjectServiceListProjectDaemonsForDaemonProcedure: fat.ScopeReliantAPI,
	reliantv1connect.ProjectServiceListProjectOrgMovesProcedure:         fat.ScopeReliantAPI,
	reliantv1connect.ProjectServiceListProjectTagsProcedure:             fat.ScopeReliantAPI,
	reliantv1connect.ProjectServiceListProjectsProcedure:                fat.ScopeReliantAPI,
	reliantv1connect.ProjectServiceListProjectsWithAppsProcedure:        fat.ScopeReliantAPI,
	reliantv1connect.ProjectServiceListRepositoriesForDaemonProcedure:   fat.ScopeReliantAPI,
	reliantv1connect.ProjectServiceMarkProjectInstalledProcedure:        fat.ScopeReliantAPI,
	reliantv1connect.ProjectServiceMergeProjectsProcedure:               fat.ScopeReliantAPI,
	reliantv1connect.ProjectServiceMoveProjectToOrgProcedure:            fat.ScopeReliantAPI,
	reliantv1connect.ProjectServicePreviewProjectMachineMoveProcedure:   fat.ScopeReliantAPI,
	reliantv1connect.ProjectServicePreviewProjectMergeProcedure:         fat.ScopeReliantAPI,
	reliantv1connect.ProjectServicePreviewProjectOrgMoveProcedure:       fat.ScopeReliantAPI,
	reliantv1connect.ProjectServicePullProjectOnDaemonProcedure:         fat.ScopeReliantAPI,
	reliantv1connect.ProjectServicePurgeProjectNowProcedure:             fat.ScopeReliantAPI,
	reliantv1connect.ProjectServiceRecloneProjectOnDaemonProcedure:      fat.ScopeReliantAPI,
	reliantv1connect.ProjectServiceRemoveProjectFromDaemonProcedure:     fat.ScopeReliantAPI,
	reliantv1connect.ProjectServiceRestoreProjectProcedure:              fat.ScopeReliantAPI,
	reliantv1connect.ProjectServiceSaveProjectPromptsProcedure:          fat.ScopeReliantAPI,
	reliantv1connect.ProjectServiceSetAppProjectProcedure:               fat.ScopeReliantAPI,
	reliantv1connect.ProjectServiceSetProjectTagsProcedure:              fat.ScopeReliantAPI,
	reliantv1connect.ProjectServiceTouchProjectProcedure:                fat.ScopeReliantAPI,
	reliantv1connect.ProjectServiceUpdateProjectProcedure:               fat.ScopeReliantAPI,
	reliantv1connect.ProjectServiceUpdateProjectMetadataProcedure:       fat.ScopeReliantAPI,

	// reliant.v1.ProviderAccountService
	reliantv1connect.ProviderAccountServiceAddProviderAPIKeyProcedure:            fat.ScopeReliantAPI,
	reliantv1connect.ProviderAccountServiceDeleteProviderAccountProcedure:        fat.ScopeReliantAPI,
	reliantv1connect.ProviderAccountServiceGetChatProviderAccountProcedure:       fat.ScopeReliantAPI,
	reliantv1connect.ProviderAccountServiceGetPersonalFundingQuestionProcedure:   fat.ScopeReliantAPI,
	reliantv1connect.ProviderAccountServiceListProviderAccountsProcedure:         fat.ScopeReliantAPI,
	reliantv1connect.ProviderAccountServiceRefreshProviderAccountUsageProcedure:  fat.ScopeReliantAPI,
	reliantv1connect.ProviderAccountServiceReorderProviderAccountsProcedure:      fat.ScopeReliantAPI,
	reliantv1connect.ProviderAccountServiceResolvePersonalFundingChoiceProcedure: fat.ScopeReliantAPI,
	reliantv1connect.ProviderAccountServiceUpdateProviderAccountProcedure:        fat.ScopeReliantAPI,

	// reliant.v1.PullRequestRecordService
	reliantv1connect.PullRequestRecordServiceGetPullRequestRecordProcedure:   fat.ScopeReliantAPI,
	reliantv1connect.PullRequestRecordServiceListPullRequestRecordsProcedure: fat.ScopeReliantAPI,

	// reliant.v1.QuestionService
	reliantv1connect.QuestionServiceListAsyncQuestionsProcedure:   fat.ScopeReliantAPI,
	reliantv1connect.QuestionServiceListPendingQuestionsProcedure: fat.ScopeReliantAPI,

	// reliant.v1.RepoService
	reliantv1connect.RepoServiceAddRepoProcedure:        fat.ScopeReliantAPI,
	reliantv1connect.RepoServiceDiscoverReposProcedure:  fat.ScopeReliantAPI,
	reliantv1connect.RepoServiceGetRepoGitInfoProcedure: fat.ScopeReliantAPI,
	reliantv1connect.RepoServiceListReposProcedure:      fat.ScopeReliantAPI,
	reliantv1connect.RepoServiceRemoveRepoProcedure:     fat.ScopeReliantAPI,

	// reliant.v1.ScenarioService
	reliantv1connect.ScenarioServiceCreateScenarioProcedure: fat.ScopeReliantAPI,
	reliantv1connect.ScenarioServiceDeleteScenarioProcedure: fat.ScopeReliantAPI,
	reliantv1connect.ScenarioServiceExportScenarioProcedure: fat.ScopeReliantAPI,
	reliantv1connect.ScenarioServiceListScenariosProcedure:  fat.ScopeReliantAPI,
	reliantv1connect.ScenarioServiceRunScenarioProcedure:    fat.ScopeReliantAPI,
	reliantv1connect.ScenarioServiceUploadScenarioProcedure: fat.ScopeReliantAPI,

	// reliant.v1.SecretExecService
	reliantv1connect.SecretExecServiceCancelSecretExecProcedure:  fat.ScopeReliantAPI,
	reliantv1connect.SecretExecServiceGetSecretExecProcedure:     fat.ScopeReliantAPI,
	reliantv1connect.SecretExecServiceRequestSecretExecProcedure: fat.ScopeReliantAPI,
	reliantv1connect.SecretExecServiceResolveSecretExecProcedure: fat.ScopeReliantAPI,

	// reliant.v1.SettingsService
	reliantv1connect.SettingsServiceBatchUpsertSettingsProcedure:         fat.ScopeReliantAPI,
	reliantv1connect.SettingsServiceCompleteAntigravityOAuthProcedure:    fat.ScopeReliantAPI,
	reliantv1connect.SettingsServiceCompleteClaudeOAuthProcedure:         fat.ScopeReliantAPI,
	reliantv1connect.SettingsServiceCompleteCodexOAuthProcedure:          fat.ScopeReliantAPI,
	reliantv1connect.SettingsServiceCreateSettingProcedure:               fat.ScopeReliantAPI,
	reliantv1connect.SettingsServiceDeleteGlobalSkillProcedure:           fat.ScopeReliantAPI,
	reliantv1connect.SettingsServiceDeleteSettingProcedure:               fat.ScopeReliantAPI,
	reliantv1connect.SettingsServiceGetConfigHealthProcedure:             fat.ScopeReliantAPI,
	reliantv1connect.SettingsServiceGetInstalledSkillDefinitionProcedure: fat.ScopeReliantAPI,
	reliantv1connect.SettingsServiceGetPreferencesProcedure:              fat.ScopeReliantAPI,
	reliantv1connect.SettingsServiceGetPrivacySettingsProcedure:          fat.ScopeReliantAPI,
	reliantv1connect.SettingsServiceGetPromptsProcedure:                  fat.ScopeReliantAPI,
	reliantv1connect.SettingsServiceGetProviderStatusesProcedure:         fat.ScopeReliantAPI,
	reliantv1connect.SettingsServiceGetSettingProcedure:                  fat.ScopeReliantAPI,
	reliantv1connect.SettingsServiceGetShortcutsProcedure:                fat.ScopeReliantAPI,
	reliantv1connect.SettingsServiceInstallSkillProcedure:                fat.ScopeReliantAPI,
	reliantv1connect.SettingsServiceListInstalledSkillsProcedure:         fat.ScopeReliantAPI,
	reliantv1connect.SettingsServiceListRecommendedSkillsProcedure:       fat.ScopeReliantAPI,
	reliantv1connect.SettingsServiceListSettingsProcedure:                fat.ScopeReliantAPI,
	reliantv1connect.SettingsServicePollCopilotDeviceAuthProcedure:       fat.ScopeReliantAPI,
	reliantv1connect.SettingsServiceSavePromptsProcedure:                 fat.ScopeReliantAPI,
	reliantv1connect.SettingsServiceSetHiddenItemProcedure:               fat.ScopeReliantAPI,
	reliantv1connect.SettingsServiceSetSkillEnabledProcedure:             fat.ScopeReliantAPI,
	reliantv1connect.SettingsServiceStartCopilotDeviceAuthProcedure:      fat.ScopeReliantAPI,
	reliantv1connect.SettingsServiceSyncReliantProviderProcedure:         fat.ScopeReliantAPI,
	reliantv1connect.SettingsServiceTrackOnboardingEventProcedure:        fat.ScopeReliantAPI,
	reliantv1connect.SettingsServiceTrackPageVisitedProcedure:            fat.ScopeReliantAPI,
	reliantv1connect.SettingsServiceUpdatePreferencesProcedure:           fat.ScopeReliantAPI,
	reliantv1connect.SettingsServiceUpdatePrivacySettingsProcedure:       fat.ScopeReliantAPI,
	reliantv1connect.SettingsServiceUpdateSettingProcedure:               fat.ScopeReliantAPI,
	reliantv1connect.SettingsServiceUpdateShortcutsProcedure:             fat.ScopeReliantAPI,
	reliantv1connect.SettingsServiceValidateProviderAPIKeyProcedure:      fat.ScopeReliantAPI,

	// reliant.v1.SharingService
	reliantv1connect.SharingServiceListChatMembersProcedure:          fat.ScopeReliantAPI,
	reliantv1connect.SharingServiceListChatsGrantedToMeProcedure:     fat.ScopeReliantAPI,
	reliantv1connect.SharingServiceListSharedChatsProcedure:          fat.ScopeReliantAPI,
	reliantv1connect.SharingServiceListSharedProjectsProcedure:       fat.ScopeReliantAPI,
	reliantv1connect.SharingServiceListSharedWorkflowDraftsProcedure: fat.ScopeReliantAPI,
	reliantv1connect.SharingServiceRemoveChatMemberProcedure:         fat.ScopeReliantAPI,
	reliantv1connect.SharingServiceSetChatAccessProcedure:            fat.ScopeReliantAPI,
	reliantv1connect.SharingServiceSetChatMemberProcedure:            fat.ScopeReliantAPI,
	reliantv1connect.SharingServiceSetChatVisibilityProcedure:        fat.ScopeReliantAPI, //nolint:staticcheck // SA1019: deprecated for clients; still served
	reliantv1connect.SharingServiceSetProjectVisibilityProcedure:     fat.ScopeReliantAPI,
	reliantv1connect.SharingServiceSetWorkflowDraftSharingProcedure:  fat.ScopeReliantAPI,

	// reliant.v1.StreamingService
	reliantv1connect.StreamingServiceStreamChatUpdatesProcedure: fat.ScopeReliantAPI,
	reliantv1connect.StreamingServiceStreamOrgUpdatesProcedure:  fat.ScopeReliantAPI,
	reliantv1connect.StreamingServiceStreamUserUpdatesProcedure: fat.ScopeReliantAPI,

	// reliant.v1.TaskService
	reliantv1connect.TaskServiceAddTaskDependencyProcedure:    fat.ScopeReliantAPI,
	reliantv1connect.TaskServiceCreateTaskProcedure:           fat.ScopeReliantAPI,
	reliantv1connect.TaskServiceDeleteTaskProcedure:           fat.ScopeReliantAPI,
	reliantv1connect.TaskServiceGetTaskProcedure:              fat.ScopeReliantAPI,
	reliantv1connect.TaskServiceListReadyTasksProcedure:       fat.ScopeReliantAPI,
	reliantv1connect.TaskServiceListTasksProcedure:            fat.ScopeReliantAPI,
	reliantv1connect.TaskServiceRemoveTaskDependencyProcedure: fat.ScopeReliantAPI,
	reliantv1connect.TaskServiceUpdateTaskProcedure:           fat.ScopeReliantAPI,

	// reliant.v1.TerminalService
	reliantv1connect.TerminalServiceCloseSessionProcedure: fat.ScopeReliantAPI,
	reliantv1connect.TerminalServiceListSessionsProcedure: fat.ScopeReliantAPI,

	// reliant.v1.TokenService
	reliantv1connect.TokenServiceCreateTokenProcedure: fat.ScopeReliantAPI,
	reliantv1connect.TokenServiceListTokensProcedure:  fat.ScopeReliantAPI,
	reliantv1connect.TokenServiceRevokeTokenProcedure: fat.ScopeReliantAPI,
	reliantv1connect.TokenServiceUpdateTokenProcedure: fat.ScopeReliantAPI,

	// reliant.v1.ToolCallService
	reliantv1connect.ToolCallServiceCancelToolCallProcedure:      fat.ScopeReliantAPI,
	reliantv1connect.ToolCallServiceConvertToBackgroundProcedure: fat.ScopeReliantAPI,

	// reliant.v1.ToolsDaemonService
	reliantv1connect.ToolsDaemonServiceConnectDaemonProcedure:        fat.ScopeReliantAPI,
	reliantv1connect.ToolsDaemonServiceConnectGatewayProcedure:       fat.ScopeReliantAPI,
	reliantv1connect.ToolsDaemonServiceConnectPreviewTunnelProcedure: fat.ScopeReliantAPI,
	reliantv1connect.ToolsDaemonServiceReportToolResultProcedure:     fat.ScopeReliantAPI,
	reliantv1connect.ToolsDaemonServiceWhoAmIProcedure:               fat.ScopeReliantAPI,

	// reliant.v1.TriggerService
	reliantv1connect.TriggerServiceDraftAutomationProcedure:       fat.ScopeReliantAPI,
	reliantv1connect.TriggerServiceGetActivationCarryProcedure:    fat.ScopeReliantAPI,
	reliantv1connect.TriggerServiceGetLaunchEventProcedure:        fat.ScopeReliantAPI,
	reliantv1connect.TriggerServiceGetTriggerProcedure:            fat.ScopeReliantAPI,
	reliantv1connect.TriggerServiceListReplayEventsProcedure:      fat.ScopeReliantAPI,
	reliantv1connect.TriggerServiceListTriggerEventsProcedure:     fat.ScopeReliantAPI,
	reliantv1connect.TriggerServiceListTriggersProcedure:          fat.ScopeReliantAPI,
	reliantv1connect.TriggerServicePreviewReplayProcedure:         fat.ScopeReliantAPI,
	reliantv1connect.TriggerServicePreviewTriggerMatchesProcedure: fat.ScopeReliantAPI,
	reliantv1connect.TriggerServiceResetActivationCarryProcedure:  fat.ScopeReliantAPI,
	reliantv1connect.TriggerServiceResolveTriggerSendersProcedure: fat.ScopeReliantAPI,

	// reliant.v1.UsageService
	reliantv1connect.UsageServiceGetLLMUsageProcedure: fat.ScopeReliantAPI,

	// reliant.v1.WaitService: a chat's waits, scoped as the chat's own rpcs
	// (no per-feature scope, owner 2026-12-09).
	reliantv1connect.WaitServiceCancelWaitProcedure: fat.ScopeReliantAPI,
	reliantv1connect.WaitServiceGetWaitProcedure:    fat.ScopeReliantAPI,
	reliantv1connect.WaitServiceListWaitsProcedure:  fat.ScopeReliantAPI,

	// reliant.v1.WorkService
	reliantv1connect.WorkServiceGetWorkAccessProcedure:     fat.ScopeReliantAPI,
	reliantv1connect.WorkServiceListWorkLanesProcedure:     fat.ScopeReliantAPI,
	reliantv1connect.WorkServiceCreateWorkLaneProcedure:    fat.ScopeReliantAPI,
	reliantv1connect.WorkServiceUpdateWorkLaneProcedure:    fat.ScopeReliantAPI,
	reliantv1connect.WorkServiceReorderWorkLanesProcedure:  fat.ScopeReliantAPI,
	reliantv1connect.WorkServiceDeleteWorkLaneProcedure:    fat.ScopeReliantAPI,
	reliantv1connect.WorkServiceListWorkTagsProcedure:      fat.ScopeReliantAPI,
	reliantv1connect.WorkServiceCreateWorkTagProcedure:     fat.ScopeReliantAPI,
	reliantv1connect.WorkServiceUpdateWorkTagProcedure:     fat.ScopeReliantAPI,
	reliantv1connect.WorkServiceDeleteWorkTagProcedure:     fat.ScopeReliantAPI,
	reliantv1connect.WorkServiceListWorkGoalsProcedure:     fat.ScopeReliantAPI,
	reliantv1connect.WorkServiceGetWorkGoalProcedure:       fat.ScopeReliantAPI,
	reliantv1connect.WorkServiceCreateWorkGoalProcedure:    fat.ScopeReliantAPI,
	reliantv1connect.WorkServiceUpdateWorkGoalProcedure:    fat.ScopeReliantAPI,
	reliantv1connect.WorkServiceListWorkTasksProcedure:     fat.ScopeReliantAPI,
	reliantv1connect.WorkServiceGetWorkTaskProcedure:       fat.ScopeReliantAPI,
	reliantv1connect.WorkServiceCreateWorkTaskProcedure:    fat.ScopeReliantAPI,
	reliantv1connect.WorkServiceUpdateWorkTaskProcedure:    fat.ScopeReliantAPI,
	reliantv1connect.WorkServiceMoveWorkTaskProcedure:      fat.ScopeReliantAPI,
	reliantv1connect.WorkServiceListWorkWaitsProcedure:     fat.ScopeReliantAPI,
	reliantv1connect.WorkServiceAddWorkWaitProcedure:       fat.ScopeReliantAPI,
	reliantv1connect.WorkServiceClearWorkWaitProcedure:     fat.ScopeReliantAPI,
	reliantv1connect.WorkServiceAnswerWorkWaitProcedure:    fat.ScopeReliantAPI,
	reliantv1connect.WorkServiceTakeOverWorkWaitProcedure:  fat.ScopeReliantAPI,
	reliantv1connect.WorkServiceListWorkClaimsProcedure:    fat.ScopeReliantAPI,
	reliantv1connect.WorkServiceClaimWorkTaskProcedure:     fat.ScopeReliantAPI,
	reliantv1connect.WorkServiceClaimNextWorkTaskProcedure: fat.ScopeReliantAPI,
	reliantv1connect.WorkServiceFinishWorkClaimProcedure:   fat.ScopeReliantAPI,
	reliantv1connect.WorkServiceListWorkCommentsProcedure:  fat.ScopeReliantAPI,
	reliantv1connect.WorkServiceAddWorkCommentProcedure:    fat.ScopeReliantAPI,
	reliantv1connect.WorkServiceAddWorkLinkProcedure:       fat.ScopeReliantAPI,
	reliantv1connect.WorkServiceRemoveWorkLinkProcedure:    fat.ScopeReliantAPI,
	reliantv1connect.WorkServiceListWorkEventsProcedure:    fat.ScopeReliantAPI,

	// reliant.v1.WorkflowService
	reliantv1connect.WorkflowServiceCopyWorkflowProcedure:          fat.ScopeReliantAPI,
	reliantv1connect.WorkflowServiceCreateWorkflowDraftProcedure:   fat.ScopeReliantAPI,
	reliantv1connect.WorkflowServiceDeleteWorkflowProcedure:        fat.ScopeReliantAPI,
	reliantv1connect.WorkflowServiceExportWorkflowProcedure:        fat.ScopeReliantAPI,
	reliantv1connect.WorkflowServiceForkOrphanedWorkflowProcedure:  fat.ScopeReliantAPI,
	reliantv1connect.WorkflowServiceGetWorkflowProcedure:           fat.ScopeReliantAPI,
	reliantv1connect.WorkflowServiceImportWorkflowProcedure:        fat.ScopeReliantAPI,
	reliantv1connect.WorkflowServiceListWorkflowsProcedure:         fat.ScopeReliantAPI,
	reliantv1connect.WorkflowServiceSaveWorkflowProcedure:          fat.ScopeReliantAPI,
	reliantv1connect.WorkflowServiceSetWorkflowStatusProcedure:     fat.ScopeReliantAPI,
	reliantv1connect.WorkflowServiceSetWorkflowVisibilityProcedure: fat.ScopeReliantAPI,
	reliantv1connect.WorkflowServiceValidateWorkflowProcedure:      fat.ScopeReliantAPI,

	// reliant.v1.WorktreeReclaimService
	reliantv1connect.WorktreeReclaimServiceDecideWorktreeReclaimProcedure: fat.ScopeReliantAPI,

	// reliant.v1.WorktreeService
	reliantv1connect.WorktreeServiceArchiveWorktreeProcedure:          fat.ScopeReliantAPI,
	reliantv1connect.WorktreeServiceCommitWorktreeProcedure:           fat.ScopeReliantAPI,
	reliantv1connect.WorktreeServiceCreateWorktreeProcedure:           fat.ScopeReliantAPI,
	reliantv1connect.WorktreeServiceCreateWorktreePRProcedure:         fat.ScopeReliantAPI,
	reliantv1connect.WorktreeServiceDeleteWorktreeProcedure:           fat.ScopeReliantAPI,
	reliantv1connect.WorktreeServiceDeleteWorktreeRecoveryProcedure:   fat.ScopeReliantAPI,
	reliantv1connect.WorktreeServiceDiscoverWorktreesProcedure:        fat.ScopeReliantAPI,
	reliantv1connect.WorktreeServiceGetWorktreeProcedure:              fat.ScopeReliantAPI,
	reliantv1connect.WorktreeServiceGetWorktreeChangesProcedure:       fat.ScopeReliantAPI,
	reliantv1connect.WorktreeServiceGetWorktreeCommitsProcedure:       fat.ScopeReliantAPI,
	reliantv1connect.WorktreeServiceGetWorktreeGitStatusProcedure:     fat.ScopeReliantAPI,
	reliantv1connect.WorktreeServiceGetWorktreePRProcedure:            fat.ScopeReliantAPI,
	reliantv1connect.WorktreeServiceImportWorktreeProcedure:           fat.ScopeReliantAPI,
	reliantv1connect.WorktreeServiceListArchivedWorktreesProcedure:    fat.ScopeReliantAPI,
	reliantv1connect.WorktreeServiceListWorktreeRecoveriesProcedure:   fat.ScopeReliantAPI,
	reliantv1connect.WorktreeServiceListWorktreeRepoStatusesProcedure: fat.ScopeReliantAPI,
	reliantv1connect.WorktreeServiceListWorktreesProcedure:            fat.ScopeReliantAPI,
	reliantv1connect.WorktreeServicePruneWorktreesProcedure:           fat.ScopeReliantAPI,
	reliantv1connect.WorktreeServicePullWorktreeProcedure:             fat.ScopeReliantAPI,
	reliantv1connect.WorktreeServicePushWorktreeProcedure:             fat.ScopeReliantAPI,
	reliantv1connect.WorktreeServiceRecreateWorktreeProcedure:         fat.ScopeReliantAPI,
	reliantv1connect.WorktreeServiceRestoreWorktreeRecoveryProcedure:  fat.ScopeReliantAPI,
	reliantv1connect.WorktreeServiceRevertFilesProcedure:              fat.ScopeReliantAPI,
	reliantv1connect.WorktreeServiceStageFilesProcedure:               fat.ScopeReliantAPI,
	reliantv1connect.WorktreeServiceUnarchiveWorktreeProcedure:        fat.ScopeReliantAPI,
	reliantv1connect.WorktreeServiceUnstageFilesProcedure:             fat.ScopeReliantAPI,
	reliantv1connect.WorktreeServiceUpdateWorktreeProcedure:           fat.ScopeReliantAPI,
}

// Mobile's read-only preview. Inbox is deliberately absent until its
// organization confinement is established for every item source.
var mobileReadProcedures = map[string]bool{
	reliantv1connect.ChatServiceListChatsProcedure:              true,
	reliantv1connect.ChatServiceGetChatProcedure:                true,
	reliantv1connect.ChatServiceListMessagesProcedure:           true,
	reliantv1connect.ProjectServiceListProjectsProcedure:        true,
	reliantv1connect.StreamingServiceStreamChatUpdatesProcedure: true,
}

// explicitScopeProcedures are the procedures whose scope must be GRANTED on the
// token: reliant:api, which Set.Permits lets stand in for the inbox scopes,
// does not satisfy them. A token that predates the scope stays refused.
var explicitScopeProcedures = map[string]bool{
	reliantv1connect.ApprovalServiceApproveProcedure:      true,
	reliantv1connect.ApprovalServiceDenyProcedure:         true,
	reliantv1connect.ApprovalServiceBatchApproveProcedure: true,
	reliantv1connect.ApprovalServiceBatchDenyProcedure:    true,
	enginev1connect.EngineApprovalServiceDecideProcedure:  true,
	enginev1connect.EngineApprovalServiceAnswerProcedure:  true,
}

// admitProcedure is the one admission check between a verified credential and
// the procedure it called, run by the AuthInterceptor on every authenticated
// request before any handler. In order, each refusal naming what is wrong:
//
//  1. an end-user session token reaches only endUserProcedures, and only it
//     reaches endUserOnlyProcedures (end_user_procedures.go);
//  2. a service account reaches only serviceAccountProcedures, whatever its
//     key's scopes (service_account_procedures.go): asked before the scope so
//     the refusal says what is wrong, since no scope would let it through;
//  3. an access token must hold its procedure's row in procedureScopes
//     (requireProcedureScope), scope_missing naming the scope otherwise.
//
// A session carries no principal and is admitted by 3: the handlers authorize
// it by the person's role, as they authorize every caller after this.
func admitProcedure(procedure string, verified *auth.Verified) error {
	if err := requireEndUserProcedure(procedure, verified); err != nil {
		return err
	}
	if err := requireServiceAccountProcedure(procedure, verified); err != nil {
		return err
	}
	if p := verified.Principal; p != nil {
		return requireProcedureScope(procedure, p)
	}
	return nil
}

// ScopeForProcedure is the scope an access token needs for procedure: its row
// in procedureScopes, else reliant:api.
func ScopeForProcedure(procedure string) fat.Scope {
	if s, ok := procedureScopes[procedure]; ok {
		return s
	}
	return fat.ScopeReliantAPI
}

// requireProcedureScope refuses a machine credential that lacks the scope its
// procedure needs: PermissionDenied with reason scope_missing and the scope
// named in the error metadata.
func requireProcedureScope(procedure string, p *fat.Principal) error {
	// This dedicated credential adds only these reads, without changing the
	// established scope required of any other credential.
	if p.IsReliantMobile() && mobileReadProcedures[procedure] {
		return nil
	}
	scope := ScopeForProcedure(procedure)
	if explicitScopeProcedures[procedure] {
		if auth.MachineBound(p) {
			return auth.MachineCredentialRefusal()
		}
		if p == nil || !p.Scopes.Has(scope) {
			return auth.ScopeMissing(scope)
		}
		return nil
	}
	return p.Require(scope)
}
