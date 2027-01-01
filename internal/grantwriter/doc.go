// Package grantwriter is the server behind cmd/forge-grant-writer: a narrow API
// that writes OpenBao mounts, policies and roles for the programs that need
// access granted, without giving them the right to write policy themselves.
//
// A caller sends one of pkg/secretaccess's typed requests (which cluster to
// trust, which exact names a reader may read, which env to copy or destroy).
// The writer derives the policy text and role from the request and from what
// its config declares for that caller, and never accepts either from the wire.
//
// It keeps no state: every name derives from the request, so replicas need no
// leader. It reads no secret value and has no capability to.
//
//   - config.go: the declaration it serves (callers, readers, reserved names);
//   - server.go, handlers.go: caller login, the requests, refusals, audit;
//   - store.go: its own OpenBao login and API calls;
//   - policy.go: the ACL policy and caller roles the store must hold for it;
//   - check.go: the report-only check of the env-* grants already in the store.
//
//forge:exclude-contract: one HTTP server over a declared config, with one implementation and no injected component
package grantwriter
