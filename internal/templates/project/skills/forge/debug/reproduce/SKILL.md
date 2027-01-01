---
name: reproduce
description: Reproduce bugs — diagnostic logging, runtime evidence collection, and e2e reproduction.
---

# Reproduce Bugs

## When to Use

The bug requires runtime evidence — you can't determine the cause from code reading alone.

## System Discovery

1. Check `forge env up dev` output for service ports and startup logs
2. Find API routes in `proto/` definitions
3. Identify the service and handler involved in the bug

## Start from the production issue

`forge scaffold regression-test <issue-id> <env>` writes a Go test that makes
the call that failed (a unary rpc handler or a component), with made-up values
of the recorded shape and `tdd.NoServerFault` as the assertion. It copies no
production text. It is a skeleton: telemetry holds no rows, no text and no
dependency answers, so add what the test lists until it fails with the
`server fault: origin=… type=… sqlstate=…` in its comment. A different failure is
not the bug reproduced, and `not set up yet: …` is no failure of the code at all:
it names the dependency to supply, with its type. A pass before any fix means
"not reproduced", not "fixed", and a match the test calls weak needs the error
itself compared with the issue's. After the fix, assert the right
answer instead.

## Diagnostic Logging

Mark all debug logging clearly so it can be cleaned up:

```go
// DEBUG-REPRO: Remove after fixing [description]
```

What to log, in order of placement:
1. **Inputs** at function entry
2. **State** before and after mutations
3. **Branches** — which decision path was taken
4. **Errors** with full context (wrapped, not bare)
5. **Exit** values and final state

## Triggering the Bug

- **First confirm the wire.** Before blaming the code, verify the caller can actually reach the target: is the service up, is the kubectl context current (services may live in different clusters), are credentials live? Stale connection state is a top false-cause.
- **Read the actual runtime logs.** `forge cluster logs --service <name>` tails the pod's logs (kubectl-backed) — read the server's view of the request, don't infer from the client error alone. It tails only the owner cluster; for a peer in another cluster, `kubectl --context <other> -n <ns> logs <pod>`.
- **Localize first with `forge project introspect handlers`.** It prints every RPC path the assembled binary serves. If the RPC you're triggering isn't in the list, the fault is a downstream/remote hop — stop digging in this binary.
- **Hit the endpoint with `forge api curl <service.method>`.** Builds a copy-pasteable Connect request from the shell. It stops at the auth interceptor (no token minting), so add your own credential for an authed call.
- Exercise via Connect client; query DB state before and after the operation.
- **Put Delve on it** if logging isn't enough: `forge debug start <svc> --run` (its own debug build, with the env's config; `--app-port` when env up holds the port) or `forge debug start --attach <pid> --run` on the running process (without `--run` the target is left halted). `forge debug break <Rpc>`, fire the request in the background, `forge debug continue --timeout 60s`, then `eval`. `forge debug stop` detaches from an attached process (breakpoints removed; it keeps running) and kills only what `start` launched.

## E2E Reproduction

Write a minimal test under `e2e/` that triggers the bug against the live stack:

```
task test:e2e
```

The test should assert on the **wrong** behavior first (red), then flip to expected after fix.

## Prove the Fix — Don't Trust a Green Smoke

A green `forge env smoke` / `forge env status <env>` does NOT mean the app flow works — they check listeners, local compose, and telemetry, not app-flow invariants. The only things that **prove** an app-flow fix:

1. a declarative, exit-coded app-health assertion that fails non-zero when the invariant is violated (model: a project `doctor:<flow>` task), and
2. a full `task test:e2e`.

Add or extend one of these so the fix stays proven, not just observed-once.

## Evidence Format

Collect and present:
- Environment (OS, Go version, service versions)
- Exact trigger command or request
- Observed vs expected behavior
- Relevant log lines
- State changes (DB rows, cache entries)

## User Handoff

If you can't reproduce programmatically, provide exact manual steps and specify what logs to collect.

## Cleanup

Always grep for `DEBUG-REPRO` markers and remove them after the bug is fixed.
