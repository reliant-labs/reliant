// Package tdd is a generics-based table-driven test library for Forge
// projects. It collapses the per-RPC test boilerplate (table struct, range
// loop, error-code assertion, mock construction) into a small set of
// reusable helpers so that scaffolded test files can be tiny shims that
// declare cases and let the library carry the iteration.
//
// The library is dependency-light on purpose — it uses only the standard
// library plus connectrpc.com/connect (the same RPC dependency Forge
// projects already pull in). It does not introduce assertion frameworks,
// mock generators, or other runtime dependencies.
//
// # The four helpers
//
//   - [TableRPC] runs a slice of [Case] rows against a Connect handler
//     function and asserts on either a happy-path response or an expected
//     [connect.Code] error.
//
//   - [TableContract] runs a slice of [ContractCase] rows against a
//     contract.go-defined Service interface implementation. Each case
//     supplies a closure that invokes one method; the helper compares the
//     returned error and (optionally) the returned value.
//
//   - [E2EClient] takes an *httptest.Server and a typed-client factory
//     and returns a client wired to the server's URL, registering
//     t.Cleanup(srv.Close) for you.
//
//   - [NewMock] is a tiny option-based constructor for the Func-field
//     mocks Forge generates from contract.go (mock_gen.go).
//
// # Standalone helpers
//
//   - [AssertConnectError] asserts that an error is a Connect error with
//     the expected code, with a clear message on mismatch.
//
//   - [NoServerFault] asserts that a call ends in no server fault and no
//     panic: the assertion of `forge scaffold regression-test`.
//
//   - [WriteTwice] makes the same write twice and fails if the second call
//     changes the database or ends in a server fault. forge scaffolds a test
//     with it for each custom write declared idempotent.
//
//   - [WithTimeout] returns a context.Context with the given deadline and
//     a cleanup func, suitable for table-row Setup hooks.
//
//   - [SetupMockDB] returns a real-postgres *sql.DB (pkg/pgtest),
//     registers cleanup, and is the same shape used by the
//     bootstrap_testing scaffold.
//
// # connect-go v2
//
// A v2 handler is "simple" — func(ctx, *Req) (*Resp, error) — so the RPC
// table helpers have v2 forms: [CaseV2], [RPCCaseV2], [HandlerFuncV2],
// [TableRPCV2], [RunRPCCasesV2], [AssertConnectErrorV2] and
// [AssertScaffoldStubV2]. They behave exactly as their v1 twins. The other
// helpers have no connect type and serve both majors.
//
// v2 moves request and response metadata from the Request/Response
// wrappers to the call's *connect.CallInfo, which is nil when a test calls
// a handler method directly. So the v2 table calls each handler through
// [CallV2] — an in-process connect.Server.Call with a real CallInfo and no
// interceptors — and a [CaseV2] row sets request headers with Header and
// reads response metadata with CheckCallInfo, as a v1 row did with
// Req.Header() and resp.Header(). Hand-written tests call CallV2 directly.
//
// See pkg/tdd/*_test.go for usage examples; the same patterns appear in
// the templates under internal/templates/{service,internal-package,test/e2e}.
package tdd
