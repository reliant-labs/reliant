package accesstoken

// ── Admin actions ─────────────────────────────────────────────────────
//
// admin:read and admin:invoke control an app's admin actions: the support
// and operations procedures an app declares (refund an order, resend an
// invite, unlock an account) that a control plane's AdminActionService
// invokes against one environment's pods on a person's behalf. This package
// knows no rpc; the table below is the contract a control plane enforces.
//
//	List an env's actions (with why each is not invocable)   admin:read
//	Read one run, list runs                                   admin:read
//	Follow the platform event family `admin`                  admin:read
//	Invoke an action, a batch, or a dry run                   admin:invoke
//	Mint an operator token for a CLI-delivered env            admin:invoke
//	Report a CLI-delivered run's result                       admin:invoke
//	Cancel a run                                              admin:invoke
//
// Deciding a run's pending approval is NOT admin:invoke: a control plane
// checks the decider against the action's approvers (KCL, four eyes), so
// holding admin:invoke never lets an invoker approve their own request.
//
// THE SCOPE ADMITS; THE ACTION DECIDES. admin:invoke is the first of a
// control plane's checks, not the last. After it, the caller must hold one of
// the action's roles in that env (KCL), and the action's confirm, reason,
// rate, idempotency and approval policy apply. So the scope says who may
// operate an env at all; it never says what they may do there.
//
// WHICH SCOPE SATISFIES WHICH ([Set.Permits]):
//
//   - admin:invoke implies admin:read at the point of use: an invoker reads
//     the list it invokes from and the runs it started. The stored grant is
//     not widened, and Covers stays exact, so an invoke holder cannot MINT
//     admin:read without holding it.
//   - admin:read implies nothing.
//   - Nothing else implies either. db:query reads an env's database and
//     deploy:write ships its code; neither is operating its users' accounts
//     through the app's own procedures.
//
// WHO HOLDS WHAT. admin:read is in the developer and admin bundles;
// admin:invoke in the admin bundle only; ci holds neither. Both ride a
// daemon's credential and an on-demand exchange: an agent's tool and a
// workflow step invoke as their person, under the same role and approval
// checks (a control plane refuses `dangerous` actions to agents itself).
//
// Neither acts as a person in this package: a grant may name them with no
// acting user. A control plane's role check needs a person (KCL roles name
// member emails and org roles), so it refuses an org automation token there
// today; the scope leaves room for a role that names an automation later.
// Both may be bound to one environment (ResourceEnvironment), which is how a
// grant says "operates prod".

// AdminScopes are the two scopes above, narrowest first.
var AdminScopes = []Scope{
	ScopeAdminRead,
	ScopeAdminInvoke,
}
