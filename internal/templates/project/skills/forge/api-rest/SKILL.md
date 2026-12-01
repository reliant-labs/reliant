---
name: api-rest
description: REST URLs on top of Connect handlers via connectrpc.com/vanguard — opt-in runtime transcoding (no parallel codegen), default annotations on CRUD RPCs, and composition with api.openapi.
---

# REST Mode (Vanguard Transcoding)

Forge's default API surface is Connect-RPC: JSON-over-POST at
`/<service>/<Method>`. Set `api.rest: true` in `forge.yaml` and the
server puts
[`connectrpc.com/vanguard`](https://github.com/connectrpc/vanguard-go) —
Buf's official REST layer for Connect — in front of the Connect mux. The
same handler now answers four protocol skins (Connect, gRPC, gRPC-Web,
REST) with one set of RPC implementations.

There is no parallel codegen pipeline. Vanguard reads
`google.api.http` annotations off the proto descriptors at runtime and
translates REST↔Connect on the fly.

## Enabling

```yaml
# forge.yaml
api:
  rest: true       # vanguard wraps the mux; CRUD RPCs gain default REST URLs
  # openapi: true  # sibling toggle — adds OpenAPI spec generation
```

REST needs three pieces of wiring, and each lives in a file the project
owns:

1. **The server serves REST.** In a composition-graph project,
   `internal/app/providers.go` passes `REST: true` in
   `serverkit.ListenerDeps` (a project that builds its listener in its own
   package under `internal/`, such as `internal/grpc/`, passes it there);
   a project that predates the graph calls
   `serverkit.RESTHandler(srv.Mux, mounted, logger)` in
   `cmd/<bin>/cmd/serve.go` and serves its result. Either way, a request
   the mux has a route for — every Connect / gRPC / gRPC-Web procedure,
   and any other route on it, such as the login broker's `/auth/*` — goes
   to the mux unchanged. Any other request is matched against the REST
   routes; a match is relayed to the same handler as a Connect call, in
   process, so its interceptor chain (auth included) runs exactly as for a
   Connect request, and it sees the REST caller's address, TLS state and
   Host. If the REST routes cannot be built, the error is logged and the
   bare mux serves: REST is lost, Connect is not.
2. **`google/api/annotations.proto` resolves.** Either `buf.yaml`
   declares the `buf.build/googleapis/googleapis` BSR dep and `buf.lock`
   pins it, or a module of the workspace vendors the file (with
   `modules: - path: proto`, at `proto/google/api/annotations.proto`, beside
   `proto/google/api/http.proto`) — the offline choice, with no BSR access.
3. **RPCs carry `google.api.http` annotations.** Vanguard routes only an
   annotated rpc; with none, REST serves no routes. Every proto of the
   workspace's buf modules counts, not only `proto/services/`.

### On an existing project

Flipping `api.rest: true` and running `forge generate` does **not** write
any of these: `providers.go` and `serve.go` are scaffolded once with the
`api.rest` value of their birth, `buf.yaml` is Tier-2 (hand edits are
respected), and the protos are yours. forge never rewrites owned files, so
instead `forge generate` prints a post-generation warning for each piece
that is missing, naming the edit. It reads the server wiring as Go syntax in
`internal/app/`, the primary binary's `cmd/<bin>/cmd/` and the rest of
`internal/` (test files, comments and `testdata/` never count), the protos of
every module `buf.yaml` declares (`proto/` without one), and a vendored
`google/api/annotations.proto` in any of those modules. Make the edits by
hand:

```go
// internal/app/providers.go, in serverkit.ListenerDeps
REST: true,
```

```yaml
# buf.yaml
deps:
  - buf.build/googleapis/googleapis
```

```bash
buf dep update        # writes buf.lock
```

Then add the annotations (the CRUD defaults are below) and run
`forge generate`; the warnings stop once the wiring is complete.

`api.rest: false` (or absent) is the default. Turning it off again is the
reverse edit: `REST: false`, and drop the dep and annotations if nothing
else uses them.

## CRUD Defaults

When `api.rest: true`, the plan-proto scaffolder emits these
annotations on CRUD-prefixed RPCs of a proto it writes; on protos that
already exist, add them by hand:

| Method                | Annotation                                                         |
| --------------------- | ------------------------------------------------------------------ |
| `Get<Entity>`         | `option (google.api.http) = { get: "/v1/<entities>/{id}" };`       |
| `List<Entity>`        | `option (google.api.http) = { get: "/v1/<entities>" };`            |
| `Create<Entity>`      | `option (google.api.http) = { post: "/v1/<entities>" body: "*" };` |
| `Update<Entity>`      | `option (google.api.http) = { patch: "/v1/<entities>/{id}" body: "*" };` |
| `Delete<Entity>`      | `option (google.api.http) = { delete: "/v1/<entities>/{id}" };`    |

Pluralisation is naïve: lowercase the entity name and append `s`. So
`Patient` → `/v1/patients`. For irregular plurals (`person` →
`people`) edit the annotation after generation — `forge generate`
only writes the `.proto` during the initial plan emission, so
hand-edits stick.

## Hand-Written Annotations

Non-CRUD RPCs are emitted without annotations. To expose one over
REST, add the annotation by hand:

```proto
import "google/api/annotations.proto";

service ReportsService {
  rpc StreamReport(StreamReportRequest) returns (stream ReportChunk) {
    option (google.api.http) = {
      get: "/v1/reports/{report_id}/stream"
    };
  }

  // POST with a request body
  rpc GenerateReport(GenerateReportRequest) returns (GenerateReportResponse) {
    option (google.api.http) = {
      post: "/v1/reports:generate"
      body: "*"
    };
  }
}
```

Vanguard understands the full
[`google.api.HttpRule`](https://github.com/googleapis/googleapis/blob/master/google/api/http.proto)
surface — path patterns, body / response_body selectors, additional
bindings, and so on.

Streaming RPCs have a REST mapping only when the streamed side is a
`google.api.HttpBody`: a client stream's request body is the whole HTTP
request body, and a server stream writes one chunk per message to the
response body. Bidirectional streams have no REST mapping. Annotating a
streaming RPC whose streamed message is anything else fails the REST
routes at startup (logged as `init vanguard REST handler`), and the
server falls back to Connect only — leave such an RPC un-annotated.

## Composition With `api.openapi`

`api.rest` and `api.openapi` are independent toggles:

| `api.rest` | `api.openapi` | What you get                                                      |
| ---------- | ------------- | ----------------------------------------------------------------- |
| `false`    | `false`       | Connect / gRPC only (default).                                    |
| `true`     | `false`       | REST + Connect + gRPC. No spec emitted.                           |
| `false`    | `true`        | Connect / gRPC only. OpenAPI spec reflects Connect URLs.          |
| `true`     | `true`        | REST + Connect + gRPC. OpenAPI spec reflects the REST URLs.       |

Turning both on is the typical "expose a REST API with a published
spec" workflow.

## Troubleshooting

- **`google/api/annotations.proto: file does not exist`** — buf.yaml
  is missing the googleapis dep (or buf.lock is missing), and no module
  vendors the file. Add the dep by hand, then run `buf dep update`:
  ```yaml
  deps:
    - buf.build/googleapis/googleapis
  ```
  or vendor `google/api/annotations.proto` and `google/api/http.proto` into
  a module (`proto/google/api/`).
- **REST request returns `404`** — vanguard only routes requests
  whose path matches an annotation. Check `forge project audit` (or `buf
  build`) confirms the annotation parsed, and that the server did not log
  `init vanguard REST handler` at startup (every REST route is then off).
- **A REST path shadowed by another route** — a route registered on the
  mux wins over a REST template that matches the same path, and a `/`
  catch-all on the mux would take every REST request. Keep REST templates
  under their own prefix (`/v1/…`).
- **REST request returns `405`** — method mismatch between request
  (e.g. `POST`) and annotation (e.g. `get:`).
- **Connect / gRPC requests still work?** — yes. Vanguard is purely
  additive; the original `/services.foo.v1.FooService/Bar` JSON-over-POST
  path stays available.

## Limits

Vanguard is runtime transcoding, not a code generator. Generated REST
clients are not produced. If you want typed REST clients, use the
OpenAPI spec emitted by `api.openapi: true` with your client
generator of choice.
