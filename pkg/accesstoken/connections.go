package accesstoken

// ── Connections ───────────────────────────────────────────────────────
//
// connections:manage lets a caller manage a person's own OAuth and API-key
// connections without holding the person's whole API (reliant:api). Its first
// holder is a Reliant Engine end-user session token: the browser or mobile app
// of an app's end user connects that end user's GitHub, and nothing else of
// the app's org. Like the runs, triggers and inbox scopes, this package knows
// no rpc and imports no Reliant code; the table below is the contract a
// Reliant API enforces with [RequireScope].
//
//	ConnectionService
//	  ListIntegrations, ListConnections, GetConnection,
//	    ListConnectionEvents                           connections:manage
//	  CreateApiKeyConnection, StartOAuth,
//	    CompleteOAuth, TestConnection,
//	    RenameConnection, SetDefaultConnection,
//	    DeleteConnection                               connections:manage
//
// One scope reads and writes: every ConnectionService rpc is already scoped to
// the caller's own connections, and a connection's metadata is what managing
// it needs to see. The credential itself is never readable by any scope; the
// worker reads it at call time.
//
// WHICH SCOPE SATISFIES WHICH ([Set.Permits]):
//
//   - reliant:api permits it, so an existing token keeps every permission it
//     had. Its stored grant is not widened.
//   - connections:manage implies nothing and is implied by nothing else:
//     connecting an account is not starting a run with it.
//
// WHOSE CONNECTIONS IS THE API'S CHECK, NOT THIS PACKAGE'S. A credential bound
// to one end user reaches only that end user's connections; the Reliant API
// makes that check with the credential's identity.
//
// It acts as a person ([RequiresActingUser]) and cannot be bound to a
// resource.

// ConnectionsScopes are the scopes above.
var ConnectionsScopes = []Scope{
	ScopeConnectionsManage,
}

func isConnectionsScope(s Scope) bool {
	for _, known := range ConnectionsScopes {
		if known == s {
			return true
		}
	}
	return false
}
