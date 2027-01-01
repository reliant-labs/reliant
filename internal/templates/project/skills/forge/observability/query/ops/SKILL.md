---
name: observability/query/ops
description: The code-level view of telemetry — `forge obs ops` ranks every component op (the `<pkg>.<Method>` spans of forge's generated decorators), rpc and endpoint by calls, errors and p50/p95/p99 with its source location; `forge obs blast-radius` maps a diff to the ops it changes, with each op's traffic, for an edit or a PR review; when to reach for which, how `obs check` judges the ops a release changed; and `forge obs removed-rpcs`, the verdict on whether an rpc a change removes is still called.
---

# Ops: the code the telemetry is about

An **op** is one unit the running code names a span after, so source and
telemetry join on the span name alone:

| Kind | Span | Name |
|---|---|---|
| `rpc` | a Connect rpc's server span (SERVER) | `<proto pkg>.<Service>/<Method>`, e.g. `todo.v1.TodoService/CreateTodo` |
| `endpoint` | any other server span: an HTTP route | the span name, e.g. `GET /healthz` |
| `component` | the span a component's generated `middleware_gen.go` decorator opens (INTERNAL) | `<pkg>.<Method>`, e.g. `billing.Charge` |

Newer decorators also stamp `forge.op` (= the span name), `code.function.name`
(`<import path>.<Iface>.<Method>`) and `code.file.path` (the implementation's
project-relative file). Older builds carry the name only; the checkout fills
in the location.

## Which one, when

| Moment | Run |
|---|---|
| Before editing a component or handler | `forge obs ops <env> --kind component --sort p95` or `forge obs blast-radius <env>`: how hot and how fragile the code you are about to touch is |
| Reviewing a PR | `forge obs blast-radius <env> --base <base> --head <sha> --json`: what the diff changes and how much traffic runs through it (control-plane pr-review reads this document) |
| Before removing or renaming an rpc | `forge obs removed-rpcs <env>`: an exit status, 0 nothing calls it, 1 still called, 2 cannot tell |
| After a deploy | `forge obs check <env>`: its `changed_op_errors` / `changed_op_latency` findings judge each op the release changed (`observability/release-health`, Changed ops) |

## `forge obs ops [env]`

```bash
forge obs ops prod --sort p95 --top 5
forge obs ops prod --kind component --sort errors --since 6h --json
forge obs ops prod --name billing.Charge,todo.v1.TodoService/CreateTodo --since 7d --json
```

| Flag | Meaning |
|---|---|
| `--sort calls\|p95\|errors\|rate` | the ranking (default `calls`); `errors` is the error ratio |
| `--top N` | most ops to return (default 20); `omitted` counts the rest |
| `--kind rpc,endpoint,component` | only these kinds (default all) |
| `--name OP` | only these ops, by span name: repeatable or comma-separated, at most 200 names of at most 200 characters. The query itself is narrowed to them (an `in` on the span name, locally and through the control plane), so it stays cheap over a long window where an unnarrowed one may not. With `--name`, `--top` defaults to every requested op. A name `--kind` leaves out is refused |
| `--since`, `--from/--to`, `--service`, `--filter`, `--explain` | the common telemetry flags (`observability/query`) |

Each op: `service`, `name`, `kind`, `found`, `calls`, `errors`, `error_ratio`,
`rate_per_second`, `p50_ms`/`p95_ms`/`p99_ms` (weighted for tail sampling),
and its code: `code_file_path`, `code_function`, `code_line`, with
`code_source` `telemetry` (the span's `code.file.path`) or `static` (found in
this checkout by the op's name); absent when neither knew. `found` is false
only for an op `--name` asked for that had no spans in the window and scope:
it is still listed, with zero figures and `service` `""`, so "no traffic"
reads apart from "not asked"; `names` echoes the requested ops. (`--filter
span.name=…` is not the way to ask for an op: span.name is not a filterable
attribute.) Each kind's table
is the busiest 200 ops; `--sort` re-ranks within them. Schema
`forge.obs.ops/v1`. `suggested[]` names the top op's slowest and failing
traces (a component op by `--filter span.attr.forge.op=<op>` when its spans
carry it). The hosted MCP's `obs_ops` tool is this document, located from
telemetry only; its `name` input is `--name`.

## `forge obs blast-radius [env]`

```bash
forge obs blast-radius prod                      # this branch's changes, with prod's traffic
forge obs blast-radius prod --base origin/main --head HEAD --json
forge obs blast-radius                           # no env: the static mapping alone
```

| Flag | Meaning |
|---|---|
| `--base REV` | default: the merge-base with `origin/main` |
| `--head REV` | the commits `base..REV`, tree to tree (nothing uncommitted is read). Default: the working tree — the commits `base..HEAD` plus a pseudo-commit of HEAD against the working tree: staged and unstaged changes (the working tree's content wins) and every untracked file `.gitignore` does not exclude |
| `--since D` | the traffic window (default `7d`) |

It reads the diff, maps each changed declaration to the ops it can change, and
adds each op's traffic from `obs ops`. Every op says why (`via`):

| Via | The change is… |
|---|---|
| `method` | the op's implementing method |
| `handler` | the rpc's handler, or a declaration in its `rpc_<name>.go` the handler reaches |
| `helper` | reached from the op's method through the package's call graph (every op that reaches it is named) |
| `package` | in the package but reached by no op (a constructor, Deps, a type): every op of the package |
| `proto` | the rpc's declaration, or a message it takes or returns |

Each op lists the commits that changed it, with the PR from a trailing
`(#123)` in the subject. Every changed file not mapped is listed as
unattributed, with its reason (generated, test file, not Go source, a package
with no ops, comments or imports only), so nothing is dropped silently.

The mapping needs only the checkout: with no env it is the whole answer. A
telemetry read that fails degrades the document to `telemetry.status =
unavailable` with the reason and still exits 0; it never hides the mapping.
Schema `forge.obs.blast_radius/v1`. It reads the repository, so it runs in the
CLI and in the local `forge mcp` (`blast_radius`).

## `forge obs removed-rpcs <env>`

```bash
forge obs removed-rpcs prod                              # this branch and the working tree
forge obs removed-rpcs prod --base origin/main --head HEAD --json
forge obs removed-rpcs prod --override-removed-rpcs "ACME moved to v2"
```

May this change remove the rpcs it removes? It compares the rpcs at the merge
base with the ones at the head and asks the env whether anything called the
missing ones over `--since` (default 14d, at most 30d).

| Exit | `verdict` | Means |
|---|---|---|
| 0 | `pass` | no rpc removed (`nothing_removed`), or none called and the metrics of every workload that could serve it cover the window (`no_calls`) |
| 0 | `overridden` | `--override-removed-rpcs "<reason>"` admitted a 1 or a 2; `override` records the reason and who gave it |
| 1 | `fail` | `still_called`: one call in the window is enough |
| 2 | `cannot_tell` | `window_not_covered`, `server_unknown`, `calls_unsettled`, `no_rpc_metrics`, `query_failed`, `backend_unavailable`. Never read it as a pass |

`change` says how it went: `rpc_removed`, `rpc_renamed` (`renamed_to` is a
guess from the types and position; the old name's callers break all the same),
`service_removed`, or `handler_removed` (still in the proto, its handler method
gone, so calls answer Unimplemented).

Calls come from the `rpc.server.calls` metric, which is not sampled;
blast-radius reads sampled spans over 7 days, so its "no traffic" is not proof
that nothing calls an rpc. `callers` and `client_releases` do come from spans of
the last 7 days: estimates, and an empty list does not mean nobody. `deprecated`
lists every rpc marked `option deprecated = true;` with its calls, so you can
watch one reach zero before removing it.

"No calls" passes only when every workload that could serve the rpc exported
metrics (`rpc.server.calls` or `go.goroutine.count`) through the whole window.
That is every service, worker and operator the env declares, except one whose
build cannot hold this module's handlers (a frontend, another Go module,
language or repository) and a `GoBuild` whose code does not import the handler
when another one's does. An image forge does not build counts whatever its name:
it may be yours, pushed by another pipeline. A `forge.Manifests` object counts
when a container of it runs an image the env builds (unless it only runs
`sleep`, an image pre-pull); the others, and Helm charts, are listed in
`not_considered` and do not change the verdict.

One that sent neither metric gives `server_unknown`: make it export them if it
runs this project's code, else pass `--override-removed-rpcs "<reason>"`. One
that started inside the window gives `window_not_covered`, so a workload added
last week holds the answer back until `--since` fits it. `calls_unsettled`: the
rpc's counter was already above zero when first seen, minutes into the window,
and nothing dates those calls. An env the control plane runs, first deployed
inside the window, is judged from that deploy (`first_deploy`).

Not checked: fields, messages and enum values (`buf breaking`), HTTP routes that
are not rpcs, protos outside `proto/`. A handler is a `*Service` method in
`internal/handlers/<svc>`; one moved elsewhere reads as removed. Coverage is per
service, so one silent replica beside a reporting one is not noticed. An env
read from a declared Prometheus answers `cannot_tell`. In CI: `proto-breaking`.
Schema `forge.obs.removed_rpcs/v1`.
