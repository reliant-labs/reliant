package accesstoken

// ── Status page incidents ─────────────────────────────────────────────
//
// status:write and status:publish control what an environment's status page
// SAYS: the incidents an organization posts to its own users, their updates,
// and a component's shown state when a person overrides what was measured
// (docs/proposals/status-page.md, section 8 and decision 12). This package
// knows no rpc; the table below is the contract a control plane's
// StatusService enforces.
//
//	Create an incident, draft an update, discard a draft   status:write
//	Schedule and update maintenance (later)                status:write
//	Publish an update                                      status:publish
//	Override a component's state                           status:publish
//	Hide a published update                                status:publish
//	Publish or unpublish a page (later)                    status:publish
//
// Reading the page, its incidents and its revisions is obs:read: what a
// status page says is part of the telemetry a member already reads.
//
// WHICH SCOPE SATISFIES WHICH ([Set.Permits]):
//
//   - status:publish implies status:write at the point of use: a holder
//     that can publish can draft. The stored grant is not widened, and
//     Covers stays exact, so a publish holder cannot MINT status:write
//     without holding it.
//   - status:write implies nothing: a draft is never public.
//   - Nothing else implies either. obs:write edits dashboards and obs:triage
//     acts on issues; speaking publicly is a separate authority.
//
// WHO HOLDS WHAT. status:write is in the developer and admin bundles and
// rides a daemon's credential: people and agents both draft. status:publish
// is in the admin bundle only, NEVER ON A DAEMON and never elevated to on
// demand: public words speak for the company, so an agent's credential never
// publishes (proposal decision 4).
//
// Neither acts as a person: an org automation token may carry them (one that
// drafts from an alert, say). Both may be bound to one environment
// (ResourceEnvironment). A control plane further requires a PERSON in a
// browser session for every status:publish act; that is the control plane's
// check, made with the credential's identity, and the scope alone never
// satisfies it.

// StatusScopes are the two scopes above, narrowest first.
var StatusScopes = []Scope{
	ScopeStatusWrite,
	ScopeStatusPublish,
}
