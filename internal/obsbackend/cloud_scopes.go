package obsbackend

// ScopeDeclarer is a control-plane client that can be told, before its first
// call, the scope each procedure needs; *cloud.Client satisfies it.
type ScopeDeclarer interface {
	DeclareScope(scope string, procedures ...string)
}

// DeclareCloudScopes tells c the scope each procedure the cloud backend calls
// needs of a machine credential, so a narrow `forge login` or helper token is
// elevated for it before the first read instead of after a refusal. Every
// read needs obs:read; changing an issue needs obs:triage, which obs:read does
// not imply. The deploy procedures the backend also calls (environments,
// releases) need deploy:read, which the base credential carries, so they are
// not declared.
//
// It also tells a client that takes response limits (ResponseLimitDeclarer)
// the bigger read GetTrace needs (MaxTraceResponseBytes).
//
// Keep it in step with the procedures above: an undeclared one still works
// (the client elevates after one refusal), it just costs that refusal, and a
// wrong declaration falls back to that same reactive path.
//
// Where the control plane checks each scope for a machine credential
// (control-plane, verified 2026-11-10): the reads go through
// authutil.Service.RequireObsRead (observability, activity, telemetry status,
// alerting's gate for obsRead, delivery insights) or obsread's admitMachine without Triage
// (issues, rum), both obs:read; dashboard reads need obs:read
// (dashboard.authorizeMachine); UpdateIssueStatus, AddIssueComment,
// UpdateIssueComment, DeleteIssueComment, AssignIssue and
// DeclareMaintenanceWindow admit with Triage, which is obs:triage. StatusService (forge
// docs/proposals/status-page.md §8): ListStatusIncidents and
// ListStatusMaintenance need obs:read; CreateStatusIncident,
// DraftStatusUpdate, ScheduleMaintenance, UpdateMaintenance and
// CancelMaintenance need status:write (a published window's change needs a
// person's console session besides, which no CLI credential is).
func DeclareCloudScopes(c ScopeDeclarer) {
	c.DeclareScope("obs:read",
		procSearchLogs, procListTraces, procGetTrace, procListMetrics, procQueryPanel,
		procGetMetric, procListMetricExemplars,
		procGetServiceOverview, procListAlerts, procListAlertHistory, procListTelemetryDeliveries, procListWorkloads,
		procGetReleaseHealth, procListActivity, procGetUserActivity,
		procListIssues, procGetIssue, procListIssueEvents, procListIssueTimeline, procListMaintenanceWindows,
		procListSessions, procGetSession, procGetSessionTimeline,
		procListDashboards, procGetDashboard,
		procExportPGOProfile, procGetFlamegraph,
		procGetDoraMetrics,
		// GetReleaseSkew admits obs:read like every observability read
		// (control-plane cli_login_scopes.go).
		procGetReleaseSkew,
		// SloService admits obs:read or deploy:read (control-plane
		// slo.proto, SCOPE).
		procListSlos, procGetSlo,
		// ChangesService admits obs:read for its reads, and GetChangeReadout
		// requires it (control-plane changes.proto, WHO MAY DO WHAT).
		procListChanges, procGetChangeReadout,
		procListStatusIncidents, procListStatusMaintenance,
	)
	// Drafting a status incident, a maintenance window or an update needs
	// status:write; publishing one is a person's, in a browser session, and
	// forge never calls it.
	c.DeclareScope("status:write", procCreateStatusIncident, procDraftStatusUpdate,
		procScheduleMaintenance, procUpdateMaintenance, procCancelMaintenance)
	c.DeclareScope("obs:triage", procUpdateIssueStatus, procAddIssueComment, procUpdateIssueComment, procDeleteIssueComment, procAssignIssue,
		procDeclareMaintenanceWindow)
	// Captured GenAI content is its own scope, never obs:read's: an exchange
	// yields it only while the person behind the credential holds the env's
	// content grant, and the control plane audits every read.
	c.DeclareScope("obs:content:read", procGetGenAIContent)
	if d, ok := c.(ResponseLimitDeclarer); ok {
		d.DeclareResponseLimit(MaxTraceResponseBytes, procGetTrace, procGetGenAIContent)
	}
}

// ResponseLimitDeclarer is a control-plane client that can be told the most
// bytes of a procedure's reply it reads; *cloud.Client satisfies it.
type ResponseLimitDeclarer interface {
	DeclareResponseLimit(limit int64, procedures ...string)
}

// MaxTraceResponseBytes bounds the GetTrace answer read. A trace is up to
// obsquery.MaxSpansPerTrace spans, each with its span and resource attributes:
// a 10,000-span prod trace measured 17 MiB (about 1.7 KiB a span), well over
// the client's 8 MiB default, which cut it off and failed to decode it
// ("unexpected end of JSON input"). 64 MiB leaves room for spans with
// several times those attributes, and stays a bound.
const MaxTraceResponseBytes int64 = 64 << 20
