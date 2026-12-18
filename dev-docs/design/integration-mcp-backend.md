# Integration MCP backend: curated integrations backed by a vendor's hosted MCP server

**Status.** The owner approved this design on 2026-12-02, with the decisions recorded in §12. None
of it is implemented yet.
- Branch: `feat/google-mcp-backend`.
- The implementation waves are in Appendix A.

**First consumers. All three ship in release 1:**
- **Google Drive** (`drivemcp.googleapis.com/mcp/v1`) and **Google Docs**
  (`docsmcp.googleapis.com/mcp/v1`). They use the shared Google OAuth client, which is already
  registered. Every tool is exposed, and Google's approval prompts are supported.
- **Attio** (`mcp.attio.com/mcp`). It connects through MCP-spec OAuth: the authorization server is
  discovered, and the client is registered dynamically.

**Conventions.**
- Paths are relative to `reliant/` unless they name another repo.
- **UNVERIFIED** marks anything not checked against code or a live server.
- Line numbers refer to commit `c3b112c0dc`.

## 0. Summary

### Tools

A curated manifest can gain an optional `mcp:` block. It names:
- the vendor's remote MCP endpoint;
- which tools to expose;
- per-tool overrides;
- a Reliant-side `confirm` policy.

A **checked-in snapshot** of the vendor's `tools/list` sits beside the manifest.

At catalog load, the loader turns **each exposed MCP tool into an ordinary `ActionSpec`**:
- `executor: go:mcp` and `placement: server`;
- params taken from the tool's `inputSchema`;
- tool name `<id>__<tool>`;
- **agent-only**: using it as a workflow node is refused.

All of these actions run through one new Go executor, `go:mcp`. It calls the vendor through a new
server-only MCP client, `internal/mcp/serverclient`. That client reuses the MCP Go SDK v1.8.0, which
is already in go.mod.

The bearer token comes from Connections, through the credential the runner already resolves. The
agent never sees it.

### Two ways to connect

Both are stored, refreshed and applied by the existing Connections layer.

1. **Pre-registered `oauth2`** (Google).
   - Drive and Docs attach to **one new `google` connection**, through an additive
     `connection.use: {integration: google, scopes: [...]}`.
   - Connecting Drive or Docs starts the `google` grant, or widens it incrementally.
   - Scopes default to full `drive` + `documents`. Falling back to `drive.file` is a one-line
     manifest change.
   - gmail, google_sheets and google_calendar are not touched.
2. **`mcp_oauth`** (Attio now, and any spec-compliant hosted MCP later). This is a new `AuthMethod`
   arm.
   - The authorization server is discovered from the MCP resource: RFC 9728, then RFC 8414.
   - The client identity is a Client ID Metadata Document when the server advertises support.
     Otherwise it comes from dynamic client registration (RFC 7591), stored once per deployment.
   - The flow, state, PKCE, callback and token storage all belong to the existing Connections
     broker.

### One pause-and-replay mechanism for approvals

It is built on Reliant's approval card, extended with labelled options and a markdown body. It
serves two cases:
- **Vendor elicitation.** Google's MCP form elicitation (`resultType: "input_required"`) becomes an
  approval card with Google's own choices, including its "always allow" options. The call is then
  replayed with `requestState` and `inputResponses`.
- **Reliant confirmation.** A manifest-level or per-tool `confirm` policy makes the integration tool
  itself ask first, using the same card and the same replay. Attio's mutating tools use this.

### Why tools are pinned at load time, not discovered at runtime

- Every consumer of the tool list is static per process: the registry, placement, `NeedsMachine`,
  filter expansion, catalogindex and preflight (§3.1).
- A pinned snapshot also means a vendor cannot change our tool surface without a reviewed PR.

### Release 1 scope

Release 1 covers everything above. Out of scope:
- runtime drift detection (the snapshot task stays);
- moving gmail, sheets and calendar to MCP;
- user-added remote MCP servers;
- a Google Picker;
- session reuse.

---

## 1. What exists today (grounding)

### Manifest model
- YAML is decoded strictly into `reliantv1.IntegrationManifest`
  (`internal/integrations/manifest/manifest.go:88-118`) and validated by `Validate` (`:250-293`).
- `LoadFS` (`:203-239`) loads `*/manifest*.yaml` plus fragments (`assemble.go:15-40`, `$ref:
  <file>.yaml`).
- The catalog embeds `*/*.yaml */*/*.yaml` (`internal/integrations/catalog/catalog.go:22`).
- The published JSON Schema is generated from the proto plus `schema/rules.go`
  (`schema/schema.go:1-13`, via `go generate`).

### Tool names
- `manifest.ToolName` (`manifest.go:242-247`) is `tool.name` if set, else `<id>__<action id with .
  → _>`.
- Action ids must match `^[a-z][a-z0-9_]*(\.[a-z][a-z0-9_]*)*$` (`:67`).
- Tool names must match `^[a-zA-Z0-9_-]{1,64}$` (`:68`).

### Go executors
- `executor: go:<name>` replaces `request` (`manifest.go:353-370`).
- The runner dispatches at `httpaction.go:116`, calling `runExecutor` (`executor.go:179-198`).
- Executors register from `init()` into `httpaction.Executors()` (`executor.go:103-135`). The worker
  refuses to boot when one is missing (`internal/app/providers_worker.go:224`).
- An `ExecutorCall` (`executor.go:24-36`) carries:
  - the validated params;
  - the resolved `Credential`;
  - the netguard-guarded `Runner`.

### Credential
- `httpaction.Credential` (`credential.go:19-27`) exposes only `Apply(req)`, `Scrub`, `Params` and
  `ConnectionID`.
- `RejectableCredential.Rejected` (`:36-39`) refreshes after a 401.
- `RunAuthenticated` (`:176-231`):
  1. admits the org policy;
  2. resolves the manifest's own connection;
  3. runs the call;
  4. scrubs the result (`httpaction.go:99-107`).

### Agent tools
- `integrationToolDefinitions` (`internal/llm/tools/integration_tools.go:195-218`) registers every
  `tool.expose` action. Each is tagged `integration` and gets the manifest's placement.
- `integrationTool.Run` (`:333-385`) calls the shared runner (`:185-188`), wrapped by the write
  ledger.
- Gating is decided per run: `UsableIntegrations` (`:130-158`), applied in `capabilities.go:366-387`.

### Placement and runs with no machine
- `RemoteExecutor` runs server- and any-placed tools in-process on the worker
  (`internal/toolexec/remote_executor.go:226-256, :367`).
- Preflight wakes a daemon only for a daemon-placed action
  (`internal/workflow/runtime/preflight.go:205-219`).
- `NeedsMachine`, `PlacementOf` and `ExpandToolFilter` all read the static registry
  (`placement.go:56-74`, `machine.go:53`, `registry.go:486`).

### MCP
- `internal/mcp` imports `os/exec` and is daemon-only. The worker relays calls to it over NATS
  (`research/TOOL_PLACEMENT.md` §1).
- There is no `internal/mcp/serverclient` package. A first cut was added in #575 and later deleted
  (TOOL_PLACEMENT.md §4.2).
- There is no client-side MCP OAuth.
- `internal/mcpserver/oauth.go` is Reliant acting as an MCP **server**. It is a reference only.

### Connections: one connection per integration id
This assumption is built in everywhere:
- the DB index `connections_one_default (user_id, integration_id)` (baseline `:2559`);
- the broker (`internal/connections/oauth.go:329, :583`);
- the resolver (`resolver.go:473, :489-491`);
- refresh (`tokensource.go:335`);
- the host pin (`resolver.go:170-178`, `providers.go:261-282`).

### OAuth
- **Provider:** `Broker.provider` (`oauth.go:263-275`) accepts only `oauth2` with an env client
  (`providers.go:33-36, :95-108`).
- **Start:** `Start` (`oauth.go:294-383`) requests exactly the manifest's scopes (`:377`).
  - The redirect URI is `PUBLIC_URL + /integrations/oauth/<id>/callback` (`:27, :254-259`).
  - `Relay` (`:657-700`) hands the code back to the web app or to the desktop loopback receiver.
- **Complete:** `Complete` (`:420-519`):
  - exchanges the code via forge `pkg/oauth2.Exchanger` (`:475`);
  - parses `scope` (`:511`);
  - records `oauth_client` (`:570, :602`).
- **Upsert:** `upsert` (`:525-607`) updates the existing connection in place on `reconnect_id`, or
  when the account matches. It refuses a different account (`:535`).
- **Refresh:** (`tokensource.go:334-410`) uses the provider's endpoint and client. It marks
  `needs_reauth` on `invalid_grant` (`:466, :481`).
- **Flow table:** `oauth_flows` (baseline `:894-907`) holds the hashed state, the sealed PKCE
  verifier, the integration, the reconnect target and a 10-minute expiry. Its queries are in
  `internal/store/oauth_flow_repo_ext.go`.

### forge `pkg/oauth2`
Pinned forge version: `v1.21.1-0.20261201213741`.
- `TokenRequest.Extra` and `RefreshRequest.Extra` (`exchange.go:50-52`, `refresh.go:13-15`) can
  carry RFC 8707 `resource`. **UNVERIFIED:** that `resource` is not a reserved key (`exchange.go:58`).
- `DiscoverAuthorizationServer` (`discovery.go:141-152`) does RFC 8414 discovery, but does not
  require `issuer == server`.
- There is no RFC 9728 or RFC 7591 support.

### Approvals
- **The gate:** a pre-call gate that workflow code runs for a hardcoded set of tools
  (`internal/workflow/runtime/activation_approval.go:63, :333`).
- **The decision signal:** the decision arrives as `signal.approval.<id>`
  (`internal/handlers/approval/approval.go:350-364`).
- **Waiting:** `executeApprovalSignalFlow` (`approval_flow.go:157`) waits for it, with a 1h timeout
  (`:18`). Unattended runs auto-resolve (`:58-77`).
- **How tools see verdicts:** through the ctx. At `execute_tools.go:470` the activity calls
  `automationpolicy.WithExecution(ctx, …Approvals: rtx.ActivationApprovals…)`, and
  `ActivationApprovals` lives on `types.RuntimeContext` (`activities/types/runtime_context.go:94`).
- **The approval message:** `Approval` (`proto/reliant/v1/approval.proto:115-144`) has neither
  options nor a markdown body. It does have a free-form `action_taken` (`:131, :194, :211`).
- **Mutating actions are not gated.** `integrationTool.RequiresPermission`
  (`integration_tools.go:303`) has no runtime caller.

## 2. Manifest schema

### 2.1 Proto changes

All of these changes are additive.

`proto/reliant/v1/integration.proto`:

```proto
message IntegrationManifest {
  // ... 1-11 unchanged ...
  McpBackend mcp = 12;            // curated only; tools expand into agent-only actions
}

message McpBackend {
  string url = 1;                 // https streamable-HTTP endpoint; host covered by base_url/allowed_hosts;
                                  // for mcp_oauth also the RFC 8707 resource
  string transport = 2;           // "streamable_http" (default, only value)
  repeated string include = 3;    // tool names, or ["*"]
  repeated string exclude = 4;
  map<string, McpToolOverride> tools = 5;
  string elicitation = 6;         // "form" (default) | "none"
  int32 timeout_seconds = 7;      // 1..120, default 60
  int64 max_response_bytes = 8;   // default 4 MiB, max 10 MiB
  repeated McpToolSnapshot snapshot = 9;  // `snapshot: {$ref: mcp_tools.yaml}`, generated
  string confirm = 10;            // Reliant-side confirmation default: "never" (default) | "mutating" | "always"
}

message McpToolOverride {
  string id = 1;
  string tool_name = 2;
  optional bool mutates = 3;      // default: !annotations.readOnlyHint
  string display_name = 4;
  string summary = 5;
  string description = 6;         // required when the vendor's exceeds MaxMcpToolDescription
  repeated string keywords = 7;
  repeated string tags = 8;
  string confirm = 9;             // "" (inherit) | "never" | "always"
}

message McpToolSnapshot {
  string name = 1; string title = 2; string description = 3;
  google.protobuf.Struct input_schema = 4;
  google.protobuf.Struct output_schema = 5;
  McpToolAnnotations annotations = 6;
}
message McpToolAnnotations {
  optional bool read_only_hint = 1; optional bool destructive_hint = 2;
  optional bool idempotent_hint = 3; optional bool open_world_hint = 4;
}

message ActionSpec {
  // ... 1-14 unchanged ...
  string mcp_tool = 15;           // the vendor's tool name a go:mcp action calls
  // Confirm is the Reliant-side confirmation policy for this action as an agent
  // tool: "never" (default) or "always" (ask the run's owner through an approval
  // card before every call). Hand-written actions may set it; the loader sets it
  // on derived actions from mcp.confirm / tools[name].confirm.
  string confirm = 16;
}

message ConnectionSpec {
  // ... existing fields; 1 and 6 unused, do not reuse ...
  ConnectionUse use = 11;
}
message ConnectionUse {
  string integration = 1;         // the manifest that owns the grant
  repeated string scopes = 2;     // what this integration needs on it
}

message AuthMethod {
  oneof method {
    OAuth2Auth oauth2 = 1; ApiKeyAuth api_key = 2; BasicAuth basic = 3; DelegatedAuth delegated = 4;
    McpOAuthAuth mcp_oauth = 5;   // OAuth 2.1 per the MCP authorization spec, §7
  }
}
message McpOAuthAuth {
  repeated string scopes = 1;
  string authorization_server = 2;           // pinned issuer (exact match)
  string resource = 3;                       // "send" (default) | "omit"
  repeated string client_registration = 4;   // order of "preregistered" | "cimd" | "dcr"; default all three in that order
  map<string, string> authorize_params = 5;
  optional bool revoke = 6;                  // default true
}

message IdentityProbe {
  // ... 1-9 unchanged ...
  string mcp_tool = 10;           // mcp_oauth only: a no-argument tool whose result identifies the account
}
```

`proto/reliant/v1/connection.proto`, in `message Integration`. Fields 3-5 are unused; 9 is the next
free number.

```proto
  string connects_through = 9;          // "google" for google_drive
  repeated string required_scopes = 10;
```

`proto/reliant/v1/approval.proto`. Fields 25 and 26 are free; 13, 14 and 20-22 are reserved.

```proto
message Approval {
  // ...
  // Options, when set, replace plain approve/deny. The chosen value is sent as
  // action_taken on Approve (denies=false) or Deny (denies=true).
  repeated ApprovalOption options = 25;
  optional string body_markdown = 26;    // rendered as markdown by the card
}
message ApprovalOption {
  string value = 1;                      // e.g. ALLOW_ONCE, ALLOW_TOOL_ALWAYS, DENY_ONCE
  string label = 2;
  optional string description = 3;
  bool denies = 4;
}
```

**How `mcp_oauth` connections are stored.** They are listed as `CONNECTION_AUTH_KIND_OAUTH2`, and
the row stores `auth_kind = 'oauth2'`.
- The grant is an authorization-code grant, so the label is accurate.
- The DB check constraint is unchanged, so no migration is needed for it.
- Old clients keep working.

Every field number above is fresh, so `buf breaking` stays green.

### 2.2 Authoring (YAML)

```yaml
# catalog/google_drive/manifest.yaml
id: google_drive
version: 1
display_name: Google Drive
connection:
  base_url: https://drivemcp.googleapis.com
  use:
    integration: google
    scopes: [https://www.googleapis.com/auth/drive]   # fallback: .../auth/drive.file (one line)
mcp:
  url: https://drivemcp.googleapis.com/mcp/v1
  elicitation: form
  include: ["*"]                                      # every Drive tool
  tools:
    download_file_content: {mutates: false}           # overrides only where needed
  snapshot: {$ref: mcp_tools.yaml}
```

```yaml
# catalog/attio/manifest.yaml
id: attio
version: 1
display_name: Attio
connection:
  base_url: https://mcp.attio.com
  auth:
    - mcp_oauth:
        authorization_server: https://app.attio.com
        scopes: [openid, offline_access, mcp]
  probe: {mcp_tool: whoami, external_id: "...", label: "..."}   # CEL after the live check
mcp:
  url: https://mcp.attio.com/mcp
  confirm: mutating                   # Attio relies on hosts to confirm writes
  include: ["*"]
  exclude: [query-particle-sql, merge-records, delete-view, delete-comment, delete-task]
  snapshot: {$ref: mcp_tools.yaml}
```

Adding another spec-compliant vendor (Linear, Notion, Sentry) uses exactly this shape. It needs no
Go code and no deploy change.

### 2.3 Expansion and validation

The code lives in `internal/integrations/manifest/mcp.go` (new).

`expandMcp(m, trust)` runs in `parseNode` (`manifest.go:98-118`): after decoding, and before
`fillParamOrder` and `Validate`. It considers each name in `include`, or every snapshot tool for
`"*"`, skips the names in `exclude`, and appends one action per remaining tool:

| ActionSpec field | Value |
|---|---|
| `id` | `tools[name].id`, else `name` lower-cased with `[^a-z0-9_]` → `_` (`search-records` → `search_records`) |
| `tool` | `{expose: true, name: tools[name].tool_name, tags}` → `<id>__<action id>` |
| `placement`, `executor` | `server`, `go:mcp` |
| `mcp_tool` | `name`, verbatim |
| `mutates` | `manifest.McpToolMutates`: the override, else a match in `mcp.read_tools` (names or `path.Match` globs) is a read, else — when `mcp.trust_annotations` is unset or true — `read_only_hint` without `destructive_hint` is a read, else a write |
| `confirm` | `tools[name].confirm`, else `mcp.confirm` resolved: `mutating` → `always` iff `mutates`; `never`/`""` → `never` |
| `params` | snapshot `input_schema` + optional `connection` string param (`credential.go:195`) |
| `param_order` | the snapshot schema's property order |
| text | the override, else `annotations.title` / first sentence (≤200 chars) / the vendor description |
| `output` | none (agent-only) |

**Load-time rules.** Each failure is a `Validate` error, and each rule gets a failing-first test.

1. **Trust.** `mcp` requires `TrustCurated`, the same as server placement
   (`manifest.go:318-322`).
2. **Endpoint and enums.**
   - `url` must be https with no userinfo (`parseHTTPS`, `:295-307`).
   - Its host must pass `checkHost` (`:633-671`).
   - `transport`, `elicitation` and the `confirm` values must be valid enum values.
   - Timeouts and sizes must be within their bounds.
3. **Tool names exist.** `include` is non-empty, and every name in include, exclude or tools exists
   in the snapshot. Each `read_tools` entry is a valid glob other than `"*"` that matches a snapshot
   tool, and matches no tool with `destructive_hint` unless that tool's `mutates` override decides it.

**Feature-gated manifests.** `IntegrationManifest.feature` (curated only; today `gtm`) hides the
integration from every caller not entitled to the feature: its tools are feature-gated like the GTM
tools (`tools.FeatureGate`), the catalog's search, browse and entry reads leave it out
(`catalogindex` `Entitled`), and `ConnectionService.ListIntegrations` does not list it.
4. **Ids and names.**
   - A normalised id must not collide with another action id.
   - A tool name must be at most 64 characters.
   - Either problem is fixed with an override. The existing duplicate checks (`:276-291`) also
     apply.
5. **Reserved param.** A snapshot `input_schema` must not have a `connection` property. Exclude such
   a tool, or wrap it in a hand-written action.
6. **Long descriptions.** A vendor description longer than `MaxMcpToolDescription` (4096 characters)
   needs an override.
   - Descriptions are never truncated downstream (`integration_tools.go:290-295`).
   - Google's `update_doc` description is 35,839 characters.
7. **Executor link.** `executor: go:mcp` requires `mcp_tool`, and `mcp_tool` requires
   `executor: go:mcp`. `mcp_tool` must name a tool in the snapshot.
8. **Confirm values.** `ActionSpec.confirm` must be "", `never` or `always`. `always` together with
   `placement: daemon` is refused, because the pause runs on the server.
9. **Shared connection.**
   - `connection.use` and `connection.auth` are mutually exclusive.
   - `use.integration` must name a loaded manifest that uses `oauth2`.
   - `use.scopes` must be non-empty.
   - This check runs in `LoadFS`, beside `CheckTypeRefs` (`:235`).
10. **Connection-only manifests.** The "at least one action or trigger" rule (`:265-267`) is relaxed
    for a manifest that declares `auth`. `LoadFS` then requires that some other manifest `use`s it.
11. **`mcp_oauth`.**
    - It requires an `mcp` block and `TrustCurated`, and may appear at most once.
    - `authorization_server` must be https.
    - `resource` and `client_registration` must be valid enum values.
    - `authorize_params` has the same refusals as `OAuth2Auth`.
    - `probe.mcp_tool` is allowed only with `mcp_oauth`, and the tool must be in the snapshot.

`schema/rules.go` gains the new enums and required fields, and `go generate` rewrites the published
schemas.

**Hand-written actions are unaffected.** They are left as they are, and the derived actions are
appended after them. Only derived actions are agent-only (§4.3). A hand-written `go:mcp` action with
curated params follows the ordinary rules.

### 2.4 The snapshot

**The file.** `catalog/<id>/mcp_tools.yaml` holds the `McpToolSnapshot` list, sorted by name.

**How it is written.** `tools/mcpsnapshot` writes it, run as `task integrations:mcp-snapshot
ID=<id>` or `URL=… OUT=…`. The tool POSTs `tools/list` to the endpoint.
- **Google** answers `tools/list` without authentication. This was verified with curl on 2026-12-02.
- **Attio** returns 401. For it, the tool takes `MCP_SNAPSHOT_BEARER`, or `--oauth`. The `--oauth`
  mode runs a loopback `mcp_oauth` sign-in through `mcpauth`, on a developer's own machine, never on
  a server.
- The tool never runs in CI.

**Snapshot from the exact URL.** The live `drivemcp …/mcp/v1` serves 18 tools. Three of them,
`add_comment_reply`, `resolve_comment_thread` and `share_file`, are not on Google's reference page.

**No runtime drift detection.** It is out of scope. A snapshot refresh is a reviewed PR.

## 3. Server MCP client

There are two new packages:
- `internal/mcp/serverclient`: vendor-neutral and manifest-neutral. It owns the transport, the call,
  result conversion, parsing the form's choices, and typed errors.
- `internal/integrations/mcpaction`: the `go:mcp` executor.
  - It glues `httpaction.ExecutorCall` to `serverclient`.
  - It maps each outcome to `httpaction.Result`, `*httpaction.CredentialError` or
    `toolinput.InputRequired`.

### 3.1 Why reuse the SDK, and why not discover tools at runtime

The SDK is `go-sdk v1.8.0` (go.mod:35). It already does what we need:
- It speaks protocol versions 2026-07-28 and 2025-11-25 (`mcp/shared.go:50-63`).
- It tries `server/discover` first and falls back to `initialize` (`mcp/client.go:320-418`).
- It sends client capabilities in `_meta` on every request (`:425, :523-547`).
- It accepts our own `HTTPClient`, and `DisableStandaloneSSE` (`mcp/streamable.go:1966-1991`).
- It has the wire fields for multi-round-trip requests (`mcp/protocol.go:229-235, :307-318`).
- It never fulfils input requests itself, which leaves them to §5.

**Runtime discovery is rejected.** It would need a parallel channel through call_llm, capabilities,
placement and filter expansion (`call_llm.go:2850-2918`, `registry.go:502`). It would also let a
vendor change our tool surface without review.

**`internal/mcp` is not reused.** It imports `os/exec` and is built around the daemon's lifecycles.

### 3.2 `serverclient` API (pinned)

```go
package serverclient // internal/mcp/serverclient

type Authorizer interface{ Apply(*http.Request) error } // httpaction.Credential satisfies it

type Endpoint struct {
    URL                       string
    Elicitation               bool          // advertise {"elicitation":{"form":{}}}
    Timeout                   time.Duration
    MaxResponseBytes          int64
    ClientName, ClientVersion string        // "Reliant", build version (Google shows the name)
    AcceptLanguage            string
}

type InputResponse struct {
    Action  string         // accept | decline | cancel
    Content map[string]any // {"approval_choice": "ALLOW_ONCE"} on accept
}

type CallRequest struct {
    Tool           string
    Arguments      map[string]any
    RequestState   string
    InputResponses map[string]InputResponse
}

type InputRequest struct { // one entry of inputRequests
    Key     string         // e.g. "approval_choice"
    Mode    string         // "form"
    Message string         // markdown
    Schema  map[string]any // requestedSchema
}

type Result struct {
    Text         string
    Structured   map[string]any
    IsError      bool
    InputNeeded  []InputRequest // non-empty when the server paused for input
    RequestState string
    Truncated    bool
}

// Choice is one value of a single required string-enum form property (every
// Google approval); ParseFormChoice extracts them, labels from enumNames or oneOf[].title.
type Choice struct{ Value, Label string }
func ParseFormChoice(schema map[string]any) (key, title string, choices []Choice, ok bool)

type Client struct{ base http.RoundTripper }
func New(base http.RoundTripper) *Client
func (c *Client) Call(ctx context.Context, ep Endpoint, auth Authorizer, req CallRequest) (*Result, error)
func (c *Client) ListTools(ctx context.Context, ep Endpoint, auth Authorizer) ([]*mcp.Tool, error)

// Error is a transport or protocol failure with what §3.4 needs to classify it.
type Error struct {
    Status     int           // HTTP status, 0 if none
    RPCCode    int           // JSON-RPC error code, 0 if none
    Message    string
    BodyPrefix string        // at most 2 KiB, for classification only
    RetryAfter time.Duration
    AuthHeader string        // WWW-Authenticate
}
```

**`Call`, step by step:**
1. Build an `http.Client` over `authTransport{base, auth}`.
   - It clones each request and calls `auth.Apply`, which enforces the credential's host pin
     (`resolver.go:170-178`).
   - It caps the response body.
   - It records the status, `Retry-After`, `WWW-Authenticate`, and a prefix of the body.
   - `base` is `ExecutorCall.Runner.Client().Transport`: the netguard transport, which refuses
     private addresses after DNS (`executor.go:176-177`).
2. `mcp.NewClient(&mcp.Implementation{Name, Version}, opts)`.
3. Connect with `StreamableClientTransport{Endpoint, HTTPClient, DisableStandaloneSSE: true,
   MaxRetries: 0}`. No standalone GET is sent, because Google answers GET with 405.
4. `CallTool` under the timeout, then `Close`.

**There is one session per call**, so no state or credential outlives a call. Session reuse is out
of scope.

### 3.3 Result conversion

The conversion lives in `serverclient/convert.go`.

| Content | Becomes |
|---|---|
| text | text |
| embedded text resource | its URI plus the text |
| blob | `[binary <mime>, <n> bytes omitted]` |
| resource link | `<name>: <uri>` |
| image or audio | an omission marker |

- An object `structuredContent` is returned as `Structured`.
- Text is truncated at httpaction's 30,000-character bound (`httpaction.go:32, :862-876`). That
  helper is exported as `httpaction.Truncate`.
- When `isError` is set, the server's text passes through unchanged.

### 3.4 Errors

`mcpaction` classifies them.

**The executor contract** (`executor.go:86-89`):
- A failed call is returned as a `Result{IsError}`.
- A Go error means the call could not be attempted.
- A credential problem is an `*httpaction.CredentialError`, which implements `svcerr.Classed`
  (`credential.go:124-138`).

| Signal | Mapping |
|---|---|
| 401 | `RejectableCredential.Rejected`, retry the call **once**; a second 401 → `CredentialError{needs_reauth}` |
| 403 insufficient scope (`ACCESS_TOKEN_SCOPE_INSUFFICIENT`, `insufficientPermissions`, `error="insufficient_scope"`) | `CredentialError{failed_precondition, Reason: missing_scopes}`, "Reconnect <provider> and allow access" |
| 403 body starting `{"result":{"tools":` (Google MCP service not enabled) | Go error, server class; log only the prefix |
| other 403, 404 | `Result{IsError}` with the vendor's message |
| 405, other protocol 4xx | Go error, server class |
| 429, 5xx, timeout, reset | `Result{IsError, Retryable}`; 429 sets `RateLimited` and honours `Retry-After` (`httpaction.go:62-66`) |
| `-32021` MissingRequiredClientCapability | `Result{IsError}` "<Provider> requires a confirmation Reliant could not show" (defence: release 1 always advertises form elicitation to Google) |
| `-32602`, unknown tool | `Result{IsError}` with the message |
| `InputNeeded`, `elicitation: form`, parseable choice | `Result{InputRequired: toolinput.InputRequired{…}}` (§5) |
| `InputNeeded` with any other form, or with `elicitation: none` | `Result{IsError}` "<Provider> asked for input Reliant cannot show" |
| `isError: true` | `Result{IsError}` |

Every string returned passes through `cred.Scrub` (`httpaction.go:100-106`). Tests assert that the
token never leaks.

### 3.5 Import hygiene

The SDK's `mcp` package links `os/exec` itself, through `CommandTransport`. So the guard is a test
that parses `serverclient`'s own source files. It fails if they:
- import `os/exec` directly; or
- use `mcp.CommandTransport`, `mcp.StdioTransport` or `mcp.IOTransport`.

This enforces TOOL_PLACEMENT.md §4.2.

### 3.6 Wiring

- `mcpaction` registers `go:mcp` in `init()`, as `gmail/executors.go:37-40` does.
- It is linked into the worker by a blank import in `internal/app/providers_worker.go`. The boot
  check at `:224` proves the executor is registered.
- `internal/connections` imports `serverclient` directly, for the `mcp_oauth` identity probe (§7.6),
  which runs on the api server.
- Nothing runs on the daemon.

## 4. Tool surfacing

### 4.1 Agent tools

**Registration.** `integrationToolDefinitions` registers `google_drive__search_files`,
`google_docs__update_doc`, `attio__search_records` and the rest, all with `placement: server`.
`NeedsMachine` is false for them, so they are offered in runs with no machine.

**Running a call.** `integrationTool.Run` (`:333-385`):
1. applies bindings and repairs the model's input;
2. applies the **confirm policy** (§5.3);
3. writes the ledger entry;
4. calls `RunAuthenticated`.

The runner validates the arguments against the snapshot schema (`httpaction.go:529-555`). The
executor drops the `connection` param before calling the vendor.

**Gating** (`:130-158`) passes each integration's `ConnectionSpec`, including `use`. With §6.3:
- Docs tools are absent until `documents` is granted.
- Drive tools are absent until `drive` is granted.
- Attio tools need an active `attio` connection.

**`mutates`** drives which tools are withheld from unattended runs (`capabilities.go:379-395`).

**UNVERIFIED:** whether invopop and the LLM providers accept the `$defs`/`$ref` in `update_doc` and
`update_file`. If they don't, expansion inlines the `$defs`.

### 4.2 Agent guidance

Mutating tools' curated descriptions end with Google's recommended instruction: "If the user
declines the confirmation, stop and acknowledge; do not retry or use another write tool unless
asked."

### 4.3 Workflow `action` nodes: refused (owner decision)

**Where the refusal happens.** The action resolver refuses any action derived from `mcp`, and so
does the workflow validator.
- The resolver is `internal/workflow/runtime/activities/handlers/action.go` and its catalog resolve.
- Validation happens wherever `uses:` is checked.

**The predicate** is `manifest.AgentOnly(m, a)`. The loader records which actions came from
expansion.

**The message:** "`<id>/<action>` is an agent tool; give an agent node the `<tool name>` tool
instead." The validator reports it as a load error, so a workflow that uses one never starts.

**Docs-coverage test.** `catalog/params_documented_test.go` exempts agent-only actions, using the
same predicate.

## 5. Approvals: vendor elicitation and Reliant confirmation (release 1)

### 5.1 The contract package: `internal/toolinput`

A new package, pure Go with no dependencies:

```go
package toolinput

const MetadataKey = "input_required"     // ToolResponse metadata key

type Source string
const (SourceVendor Source = "vendor"; SourceReliant Source = "reliant")

type Option struct {
    Value, Label, Description string
    Denies                    bool
}

// InputRequired is one paused call: what to show and what to echo on replay.
type InputRequired struct {
    Source       Source
    Integration  string // manifest id
    Tool         string // agent tool name
    Key          string // vendor input key ("approval_choice"); "confirm" for Reliant
    Title        string
    BodyMarkdown string
    Options      []Option
    RequestState string // vendor's opaque state, or Reliant's ArgsHash
}

type Decision struct {
    Action string // accept | decline | cancel
    Value  string
}

type Resume struct {
    Source       Source
    RequestState string
    Key          string
    Decision     Decision
    Round        int
}

func Encode(*InputRequired) map[string]any
func Decode(map[string]any) (*InputRequired, bool)
func WithResumes(ctx context.Context, byCallID map[string]*Resume) context.Context
func ResumeFor(ctx context.Context, toolCallID string) (*Resume, bool)
func ArgsHash(tool string, args map[string]any) string // sha256 of canonical JSON
func OptionsFromChoices(values, labels []string) []Option // Denies = HasPrefix(value, "DENY")
// DecisionFor maps an approval outcome to a Decision (table in §5.4).
func DecisionFor(opts []Option, approved bool, actionTaken string, timedOut bool) Decision
func ApprovalMetadata(*InputRequired) map[string]any // {"options": [...], "body_markdown": "..."}
```

**How a paused call travels through the system:**
1. The tool layer returns `input_required` in the tool response's metadata.
2. The workflow runs the approval.
3. The workflow puts the resume into the runtime context of the ExecuteTools activity.
4. The activity attaches it to the ctx with `toolinput.WithResumes`. This mirrors
   `automationpolicy.WithExecution` at `execute_tools.go:470`.
5. The tool or the executor reads it back with `ResumeFor`.

### 5.2 Vendor elicitation (Google)

**Google's protocol:**
1. `tools/call` returns `{resultType: "input_required", inputRequests: {approval_choice:
   {elicitation/create, mode: form, message, requestedSchema: {approval_choice: {enum, enumNames,
   title}}}}, requestState}`.
2. The client replays the call with the identical name and arguments, plus `requestState` and
   `inputResponses`. Google binds `requestState` to those arguments.

**What `mcpaction` does:**
- **First call** (no resume): it calls the vendor.
  - On `InputNeeded`, it parses the single string-enum form with `ParseFormChoice`.
  - It returns `Result.InputRequired` with:
    - Source vendor;
    - title `"<Display name>: <question title>"`;
    - body = Google's message;
    - **all** of Google's options, including `ALLOW_TOOL_ALWAYS`, `ALLOW_AUDIENCE_ALWAYS` and the
      like when Google sends them. Google stores those "always" choices per agent client.
- **Replay** (a vendor resume is present): it sends `CallRequest{RequestState, InputResponses:
  {Key: {Action, Content: {Key: Value}}}}`.
- **Further rounds** are allowed, up to 3 rounds in total.

### 5.3 Reliant confirmation (`confirm` policy; Attio)

This applies to any integration action whose resolved `ActionSpec.confirm` is `always`, whether
derived or hand-written. The logic lives in `integrationTool.Run`.

**No Reliant resume.** The tool returns `InputRequired` with:
- Source reliant and Key `confirm`;
- title `"<Display name>: <action display name>"`, plus `" (destructive)"` when the tool's
  snapshot has `destructive_hint` (whatever `trust_annotations` says: it only adds a warning);
- body: a markdown summary of the arguments, as a fenced JSON block of at most 2 KiB, with bound
  params included. When that cuts them, `Arguments` holds them in full (at most 64 KiB), stored
  in the approval's metadata (`arguments`) and shown on the card as `Approval.call_arguments`;
- options `ALLOW_ONCE` ("Allow once") and `DENY_ONCE` ("Don't allow");
- `RequestState = toolinput.ArgsHash(tool, args)`.

**A Reliant resume is present:**
- **The hash doesn't match the arguments:** a tool error. This should be unreachable, since the
  workflow replays the identical call.
- **Accept with `ALLOW_ONCE`:** the call proceeds. The vendor may still elicit, which adds a vendor
  round.
- **Anything else:** a tool error, "The user declined; do not retry."

There is no Reliant "always allow" option in release 1.

### 5.4 Workflow pause and replay

The code lives in `internal/workflow/runtime/mcp_input_flow.go` (new).

**Version gate.** The new path is behind `workflow.GetVersion("integration-input-required", …)`,
the same pattern as `unattendedApprovalChangeID` (`approval_flow.go:58-61`). Old histories replay
along the old path.

**The loop:**
1. After ExecuteTools, the agent loop finds the results whose metadata decodes as `InputRequired`.
2. For each, it runs `ApprovalCreate` with:
   - type `TOOL_CALL`;
   - the tool call id;
   - the title;
   - `toolinput.ApprovalMetadata` (options and body).

   Approvals are batched like activation approvals. `ApprovalCreate` persists that metadata in the
   approval's JSON metadata column, so **no migration** is needed.
3. It waits in `executeApprovalSignalFlow`.
4. It re-executes only the paused calls, with the same `ToolCall` id and input, through
   ExecuteTools with `rtx.InputResumes[callID]` set.

**Decision mapping** (`toolinput.DecisionFor`):

| Outcome | Decision |
|---|---|
| Approve with an allow value | accept with that value |
| Deny with a deny value | accept with that value (Google's `DENY_ONCE`) |
| Deny, no value | decline |
| Approve, no value (old client) | accept with the **first** non-denying option (Google lists `ALLOW_ONCE` first) |
| Timeout | cancel |
| Unattended run | **no card, no replay**: the result becomes the tool error "needs a person's approval"; never auto-allowed |

After 3 rounds for one call, the loop stops and returns a tool error.

`requestState` lives in workflow state only. It is never logged.

### 5.5 Handlers and UI

**Handlers:**
- `ListApprovalsByChat` fills `options` and `body_markdown` from the approval's metadata.
- When options exist, `Approve` and `Deny` refuse:
  - an `action_taken` that is not one of the option values;
  - a value whose `denies` flag does not match the RPC.
- Deciding stays owner-only (`internal/approvalkind`).

**Web:**
- The card renders `body_markdown` with the chat's markdown renderer.
- Options are grouped by prefix, as Google recommends (elic.md):
  - the allow group is the primary split button: its first option, plus a menu with the rest in
    enum order;
  - the deny group is secondary.
- Old clients still show approve/deny, mapped per the table in §5.4.

**Rejected alternative:** the `ask_user` question path. Any thread member may answer a question, and
a new message ends the wait. An approval must be the owner's decision.

## 6. The Google connection (pre-registered `oauth2`)

### 6.1 Shape

**The new `catalog/google/manifest.yaml`.** It owns the Google grant and has no actions (rule 10).
- `base_url`: `https://openidconnect.googleapis.com`.
- `oauth2`, configured as in `google_sheets/manifest.yaml:89-105`:
  - PKCE S256;
  - `access_type=offline`;
  - `prompt=consent`;
  - `include_granted_scopes=true`.
- Base scopes: `openid email`.
- Identity probe: OIDC userinfo, with `external_id: response.sub` and `label: response.email`.
- **No `revoke` block,** unless the live check (§11 item 5) proves revoking is safe. Revoking a token
  for the shared client may remove the user's whole grant, which would also break their gmail,
  sheets and calendar connections. So deleting the `google` connection only forgets the token, and
  the UI links to `myaccount.google.com/permissions`.

**Consumers:**
- `google_drive` needs `[…/auth/drive]`. The `drive.file` fallback is a one-line change.
- `google_docs` needs `[…/auth/documents]`. **UNVERIFIED:** whether `read_doc`/`update_doc` also need
  a drive scope. Phase 0 settles it.
- `drive` is a **restricted** scope. It is fine for test users, but requires CASA before a public
  launch. The owner tracks that.

**gmail, google_sheets and google_calendar keep everything they have today:** their own
connections, redirect URIs and env vars.

### 6.2 Incremental consent

The changes are in `internal/connections/oauth.go`. Here is what `Broker.Start` does when given
`integration_id: google_docs`:

1. **Owner provider.** A `use` manifest resolves to its owner's provider. So the flow row's
   integration is `google`, and the callback is `/integrations/oauth/google/callback`. `Complete`
   and `upsert` are unchanged.
2. **Scope union.** It requests `google`'s scopes ∪ the consumer's `use.scopes`. Google returns the
   cumulative grant, which `Complete` stores (`:511`; `ReauthorizeOwnedConnection` at
   `internal/store/connection_repo_ext.go:133`).
3. **Widen in place.** If a default `google` connection exists, it becomes the `reconnect_id`, so
   the grant is widened in place.
   - The account guard (`:535`) still applies.
   - `login_hint=<email>` is sent.

**ListIntegrations** gains `connects_through` and `required_scopes`. The connections page shows
"Uses your Google connection", with "Allow access" and "Needs access" states.

**Which scopes are compared.** Only the consumers' product scopes. Google reports `email` back as
`…/userinfo.email`, so the base scopes would not compare cleanly.

### 6.3 Resolution

The changes are in `internal/connections/resolver.go`, a new `internal/connections/use.go`, and
`internal/integrations/connauth/connauth.go`.

**New ref fields.** `Ref` gains `Via` and `RequiredScopes`. connauth fills them:
- from `CredentialRequest.Connection.GetUse()` (`credential.go:77`);
- in `UsableIntegrations` (`connauth.go:326-367`).

**`lookup`** (`:456-518`):
- It resolves the default connection, and checks the match, against `Via`.
- It then requires `RequiredScopes ⊆ conn.Scopes`. If not, it returns `missing_scopes`
  (`CodeFailedPrecondition`), **not** `needs_reauth`.

**Host pin comes from the consumer.**
- Auth and refresh use `google`'s provider.
- The allowed hosts are the consuming manifest's. So a `google_docs` credential reaches only
  `docsmcp.googleapis.com`.

**Org policy** admits the call by the consumer's id (`credential.go:185-194`). **UNVERIFIED:** that
the policy step reads only the ref's id.

### 6.4 Deploy

**In the control-plane repo:**
- `deploy/kcl/prod/config.k:777-799`: add `GOOGLE = {name = "reliant-gmail-oauth", key =
  "client_secret"}`, and add the new redirect URI to the comment.
- `deploy/kcl/prod/main.k:590-595`: add `RELIANT_OAUTH_GOOGLE_CLIENT_ID`.

**Owner, in the GCP console:**
- Add the redirect URI `https://api.reliantapi.com/integrations/oauth/google/callback`.
- Add `drive` and `documents` to the consent screen.
- Keep the Drive and Docs APIs enabled.

Without the env vars, the integration is listed as unavailable and boot does not fail
(`providers.go:160-163`).

## 7. `mcp_oauth`: MCP-spec OAuth for hosted MCP servers (Attio)

### 7.1 What Attio requires

Verified live on 2026-12-02.

**Unauthenticated request.** `POST /mcp` returns 401 with `WWW-Authenticate: Bearer
resource_metadata="https://mcp.attio.com/.well-known/oauth-protected-resource", scope="openid
offline_access mcp"`.

**Protected-resource metadata (PRM):**
- `resource=https://mcp.attio.com/mcp`;
- `authorization_servers=["https://app.attio.com"]`.

**Authorization-server (AS) metadata**, issuer `https://app.attio.com`:
- endpoints `/oidc/authorize`, `/oidc/token` and `/oidc/revoke`;
- `registration_endpoint` `/oauth/register`;
- S256 only;
- grants `authorization_code` and `refresh_token`; refresh needs the `offline_access` scope;
- token endpoint auth `none` or `client_secret_post`;
- **no CIMD support advertised**.

**Issuer quirk.** `mcp.attio.com` serves its own copy of the AS metadata, with issuer
`https://mcp.attio.com`. Discovery must follow the PRM and validate the issuer, so this decoy is
never used.

**Not documented:**
- RFC 8707 `resource`;
- token lifetime;
- whether a DCR client may use an https (non-loopback) redirect. It very likely may, since ChatGPT
  and Claude.ai connect this way.

**Workspace scoping.** A token is scoped to one `workspace_id`.

### 7.2 Flow

The Connections broker runs the whole flow.
- The callback is the existing `GET /integrations/oauth/attio/callback`. No localhost listener ever
  runs on a server. `Relay` is unchanged.
- The state handling, PKCE, the flow row, `Complete`, `upsert`, the vault-sealed secrets and the
  events are all reused.
- `mcp_oauth` changes only how three things are obtained: the endpoints, the client, and the
  `resource` parameter.

**The steps:**
1. **Start.**
   - `provider()` (`oauth.go:263-275`) accepts `mcp_oauth`. It is available whenever `PUBLIC_URL`
     is set.
   - It calls `mcpauth.Discover`, then `mcpauth.Registrar.Client`.
   - The authorize URL carries:
     - the discovered endpoint;
     - `client_id`;
     - the manifest scopes;
     - PKCE S256 (Start is refused if S256 is not advertised);
     - state;
     - `resource=<mcp.url>`, unless `resource: omit`;
     - `authorize_params`.
   - The flow row records `client_registration_id`.
2. **Complete.**
   - The token exchange goes to the registration's `token_endpoint`.
   - It uses that registration's client auth: `none`, or `client_secret_post`/`basic` as registered.
   - It sets `Extra: {resource}`.
   - Then it runs the probe (§7.6) and `upsert`, with `OAuthClient = client_id` and
     `auth_kind = oauth2`.
3. **Refresh.**
   - For an `mcp_oauth` provider, the endpoint and client come from the registration matching
     `(integration_id, conn.oauth_client)`.
   - `RefreshRequest.Extra` carries `resource`.
   - On `invalid_grant`: `needs_reauth`.
   - On `invalid_client`: `needs_reauth`, and the registration is invalidated.
4. **Apply.** The existing credential applies the token, host-pinned to the manifest's `base_url`
   (the MCP host).
5. **Delete.** A best-effort revoke at the registration's `revocation_endpoint`. A manifest can opt
   out with `revoke: false`.

### 7.3 Discovery and caching

The code lives in `internal/connections/mcpauth/discover.go`. Every fetch goes through the
netguard-guarded client: https only, 64 KiB cap, 10 s timeout.

1. **PRM.**
   - Send one unauthenticated `initialize` POST to `mcp.url`. Read `resource_metadata` (and `scope`)
     from `WWW-Authenticate`.
   - Otherwise try `/.well-known/oauth-protected-resource<path>`, then the root path.
   - Require that the PRM's `resource` equals `mcp.url` after normalisation.
2. **AS.**
   - Use the pinned `authorization_server`, which must appear in the PRM's list, or else
     `authorization_servers[0]`.
   - Try RFC 8414 discovery first, then OIDC discovery.
   - **Require that `issuer` equals the AS URL that was fetched.** This is stricter than forge's
     `DiscoverAuthorizationServer`, so `mcpauth` checks it itself.
   - Endpoints must be https, on the issuer's origin, and public.
3. **Validate** S256, the `authorization_code` grant, and `offline_access` when the manifest
   requests it.

**Caching:**
- In process: per resource, a 1h TTL, singleflight, and failures negative-cached for 1 min.
- Durably: the endpoints are stored on the registration row, so refresh and revoke never depend on
  discovery.
- Discovery runs again only on Start.

### 7.4 Client identity

**Order.** `[preregistered, cimd, dcr]`. The first one available wins.
- **Preregistered** reuses the `RELIANT_OAUTH_<ID>_*` env family, for a vendor that hands us a
  partner client.
- **CIMD is preferred whenever the AS advertises `client_id_metadata_document_supported`.** It is
  stateless, has no secret and needs no rotation.
- **DCR** is the fallback, and it is what Attio uses.

**The DCR request** is `POST registration_endpoint` with:
- `client_name`;
- `redirect_uris`: the integration's callback;
- `grant_types: [authorization_code, refresh_token]`;
- `response_types: [code]`;
- `token_endpoint_auth_method: none`, because we prefer a public client;
- `scope`, `client_uri` and `logo_uri`.

**Storage is a table.** The api server registers clients at runtime, and it cannot write deployment
secrets. The migration is `db/migrations/<ts>_oauth_client_registrations.up.sql`:

```sql
-- forge:backward-compatible — a new table and a new nullable column the previous release never reads.
CREATE TABLE oauth_client_registrations (
  id text PRIMARY KEY,
  integration_id text NOT NULL,
  issuer text NOT NULL,
  redirect_uri text NOT NULL,
  method text NOT NULL CHECK (method IN ('dcr', 'cimd')),
  client_id text NOT NULL,
  client_secret_sealed bytea,              -- vault-sealed, AAD = id + 'client_secret'
  token_endpoint_auth_method text NOT NULL,
  registration_access_token_sealed bytea,
  registration_client_uri text,
  authorization_endpoint text NOT NULL,
  token_endpoint text NOT NULL,
  revocation_endpoint text,
  client_secret_expires_at timestamptz,
  created_at timestamptz NOT NULL DEFAULT now(),
  invalidated_at timestamptz
);
CREATE UNIQUE INDEX oauth_client_registrations_active
  ON oauth_client_registrations (integration_id, issuer, redirect_uri) WHERE invalidated_at IS NULL;
CREATE UNIQUE INDEX oauth_client_registrations_client
  ON oauth_client_registrations (integration_id, client_id);
ALTER TABLE oauth_flows ADD COLUMN client_registration_id text;
```

**Lifecycle:**
- **Keyed by redirect URI.** The redirect URI contains `PUBLIC_URL` and the integration id. So a
  changed public URL gets a fresh registration, and two integrations never share one.
- **Registered once.** Inside a transaction:
  1. take `pg_advisory_xact_lock(hashtext(integration || issuer || redirect))`;
  2. re-select the active registration;
  3. register only if it is still missing. The HTTP call is bounded at 10 s.
- **Never deleted while referenced.** Refresh tokens are bound to the client that obtained them.
- **Invalidated** on `invalid_client` or an expired secret, by setting `invalidated_at`.
  - The next Start registers a new client.
  - Connections on the old client become `needs_reauth`, and reconnecting moves them over in place.
- **Lost.** The next Start registers again. The orphan at the AS holds no tokens, and no secret
  because we register as `none`.

**CIMD:**
- It is served at `GET /integrations/oauth/client-metadata.json` on the api server: public,
  cacheable, and built from config.
- `client_id` is its own absolute URL, `PUBLIC_URL + /integrations/oauth/client-metadata.json`. In
  prod that is `https://api.reliantapi.com/integrations/oauth/client-metadata.json`.
- It lists:
  - the callback of every `mcp_oauth` manifest as a redirect;
  - the grant and response types;
  - `token_endpoint_auth_method: none`.
- A CIMD client also gets a registration row, with no secret, so refresh looks clients up the same
  way for both methods.
- **OWNER REVIEW** before first use:
  - The URL must never change once vendors cache it.
  - The brand fields: `client_name: Reliant`, `client_uri: https://reliantlabs.io`, and a logo URL.

### 7.5 Resource indicator (RFC 8707)

- `resource=<mcp.url>` is sent on authorize, exchange and refresh, as the MCP spec requires.
- `resource: omit` is the per-manifest escape hatch, for an AS that answers `invalid_target`.
- Scopes come from the manifest. If it lists none, the `WWW-Authenticate` `scope` hint is used, then
  `scopes_supported`.

### 7.6 Identity

**The probe.** `IdentityProbe.mcp_tool` names a tool, `whoami` for Attio. `Complete` calls it with
the fresh token through `serverclient`, on the api server.

**For Attio:**
- `external_id` combines the workspace and the member, because one person may connect two
  workspaces.
- `label` shows the workspace, e.g. "Acme (alex@acme.com)".
- The exact CEL follows `whoami`'s output. **UNVERIFIED** until the live check.

**Fallback.** `id_token` claims (`openid` is requested). This would be a small additional probe
kind, added only if needed.

### 7.7 Tokens, generality, scope

- **Tokens** are stored and refreshed exactly like `oauth2` tokens, honouring `expires_in`. The
  agent never sees them.
- **New vendors.** Adding a spec-compliant vendor takes one catalog directory and a test.
- **Curated only.** User-added remote MCP servers are out of scope. Rule 11 refuses `mcp_oauth`
  without `TrustCurated`.

### 7.8 Security notes

- Every discovered URL must be https, and is fetched through netguard.
- The pinned `authorization_server` stops an MCP host from redirecting users to another AS.
- Issuer validation defeats lookalike metadata documents.
- The PKCE verifier and the client secret are sent only to the token endpoint on the issuer's
  origin.
- Registration responses are size-capped and validated: `client_id` must be non-empty, and the
  returned `redirect_uris` must include ours.

## 8. Tests

The rules from reliant.md apply:
- Use `task test:short -- ./<pkg>/...` while iterating.
- A test over 2 s calls `testkit.Slow`.
- Wait with `testkit.Eventually`, never `time.Sleep`.
- A test whose child process reads repo files skips under `-short`.
- DB tests use pgtest.
- Run `task test:flake` on each new test.

### Fakes

**`internal/mcp/serverclient/mcptest`:**
- `NewServer` wraps the SDK server (`mcp.NewStreamableHTTPHandler` with `Stateless: true`,
  `mcp/streamable.go:129-146`) in `httptest.NewTLSServer`. It records `Authorization`, `_meta` and
  the arguments of every request.
- `NewScripted` plays raw responses for the cases the SDK server won't produce:
  - `input_required`, then completion on a matching replay (identical arguments, echoed
    `requestState`);
  - `-32021`;
  - 401 then 200;
  - a missing-scope 403;
  - the tools-dump 403;
  - 405 on GET;
  - SSE framing;
  - a stall;
  - an oversized body;
  - 429 with `Retry-After`.

**`internal/connections/mcpauth/mcpauthtest`.** `NewAuthServer` serves:
- PRM, plus an optional decoy AS document on the MCP host (Attio's quirk);
- AS metadata, with an issuer-mismatch option;
- `/register`, counting calls;
- `/authorize`, which auto-consents and redirects;
- `/token`, which checks PKCE, `resource` and client auth, and can answer `invalid_client` or
  `invalid_target`;
- `/revoke`.

**TLS trust:** `httpaction.Runner.WithRootCAs` (`httpaction.go:78-82`), or the test server's own
client.

### What each package's tests cover

Owners are listed in Appendix A.

| Package | Covers |
|---|---|
| serverclient | the error table, conversion, `ParseFormChoice`, the import guard |
| mcpaction | the input-required mapping, the vendor replay |
| toolinput | the full `DecisionFor` table |
| manifest | every rule in §2.3, expansion goldens, `confirm` resolution |
| catalog | load-all, snapshot coverage, the agent-only exemption |
| connections | `use` resolution; `missing_scopes`; the consumer host pin; the Start scope union; `mcp_oauth` Start/Complete/refresh; registration concurrency (exactly one `/register` under 20 concurrent Starts); invalidation and re-registration; CIMD preference |
| mcpauth | discovery edge cases, caching |
| workflow | Temporal test-env pause → card → signal → replay for both sources; deny; timeout; unattended; GetVersion replay |
| handlers | `action_taken` validation |
| web | option buttons, markdown body |
| resolver and validator | agent-only refusal |

### End to end

1. A Drive/Docs tool test with no machine, including elicitation through `mcptest`.
2. Attio `mcp_oauth` through the real broker (pgtest) with `mcpauthtest` and `mcptest`, ending in a
   confirmed `attio__create_record`.

The migration must pass `forge lint --migration-safety`.

## 9. Release 1 and later

**Release 1** is Appendix A, waves 1-5.

**Phase 0** is live checks with real accounts, run by the owner or a developer in parallel with the
implementation. It settles §11, changes manifests only, and does not block the code waves.
- **Google** (`drive` + `documents`):
  - SDK `Connect`/`Close` against Google;
  - the quota cost of `server/discover`;
  - `update_doc`'s schema through a model;
  - revoke semantics.
- **Attio:**
  - a DCR registration with our https redirect;
  - `resource` handling;
  - `whoami`'s output;
  - token lifetime;
  - whether write tools elicit.

**Later, out of scope for release 1:**
- runtime `tools/list` drift detection;
- session reuse and pooling;
- binary content as attachments;
- more Google products via `use: google`;
- more `mcp_oauth` vendors;
- migrating gmail, sheets and calendar (since shipped: §9.1, §9.2);
- user-added remote MCP;
- a Google Picker.

Gmail and "binary content as attachments" since shipped; see §9.1. Sheets and Calendar followed; see
§9.2. More Google products via `use: google` since shipped too; see §9.3.

### 9.1 Gmail on Google's Gmail MCP server, and attachments by reference

The owner decided to move Gmail's agent tools to Google's hosted Gmail MCP server
(`gmailmcp.googleapis.com/mcp/v1`). The work added two generic manifest features, each additive
under semver v1.

**Gmail's manifest has both an `mcp:` block and its REST actions.**
- The MCP tools run on the existing `gmail` connection, which keeps its own oauth2 grant.
  - `gmail.modify` was added to its scopes, and `gmailmcp.googleapis.com` to `allowed_hosts`.
  - The shared `google` connection is not used: a `use` would orphan every saved gmail connection.
- The REST actions stay for workflow nodes, the polled `message.received` trigger and GTM.
- Three tools are excluded:
  - `create_filter`, because it needs `gmail.settings.basic`;
  - the two `apply_sensitive_*_label` tools, which Google's own descriptions say to avoid.
- A connection made before `gmail.modify` was requested gets Google's 403 insufficient scope. go:mcp
  maps that 403 to "Reconnect Gmail and allow access".

**`tool.deprecated` (on `ToolSpec`) retires an agent tool without breaking it.**
- A deprecated tool is never handed out through a group:
  - a tag,
  - a glob,
  - `loadable_tools: ["*"]`,
  - load_tool's listing or search.
- A `tools` / `loadable_tools` list that names it exactly still gets it.
- The action is unaffected as a workflow node.
- The seven REST Gmail tools are deprecated, so by default an agent sees one Gmail tool set. A
  saved workflow naming `gmail__message_send` keeps working, and that is also the way to send as a
  "Send mail as" alias, which Google's server cannot do.
- Rejected alternatives:
  - `tool.expose: false` would unregister names that saved workflows use.
  - Leaving both sets exposed gives the model two overlapping tool sets.
  - Removing the tools waits for a major release.

**`mcp.tools.<tool>.params` rewrites a vendor tool's input.**
- The map is keyed by a path into the inlined input schema, for example `attachments[].content`.
- Its first source, `from_attachment`, replaces a base64 property with a chat `attachment_id`:
  - The loader rewrites the agent's schema.
  - At call time, go:mcp opens the attachment through `httpaction.CallSite.Attachments`, as the
    chat's owner, under read_attachment's access rule.
  - go:mcp then writes the encoded bytes and fills the filename and MIME siblings when they are
    empty.
- An optional `path_param` adds a second agent property beside `attachment_id` that names a file on
  the chat's machine (Gmail: `attachments[].path`). The agent passes one of the two, so the vendor
  property leaves `required`. go:mcp reads the file through `httpaction.CallSite.Files`, which the
  agent tool binds to the chat's daemon (the servers never see the user's disk), under the daemon's
  per-chat path policy. A call with no daemon (a machineless workflow) refuses a path and points at
  `attachment_id`.
- There is a 25 MiB budget per call, shared by attachments and files.
- The replay hash covers the agent's ids and paths, not the bytes; a replay reads a path again.
- Rejected alternatives:
  - Gmail-specific code in mcpaction would not generalise to the next vendor that takes bytes.
  - A Reliant-side wrapper action per send tool would duplicate the vendor schemas and drift from
    the snapshot.
  - Base64 through the model is expensive and corrupts easily.

**Reading attachments.** No Gmail MCP tool downloads bytes. The REST action `gmail/attachment.get`
(`messages.attachments.get`) stores the file as a chat attachment and returns its `attachment_id`.
That id can then go to read_attachment, save_attachment, or the send tools above. Its optional
`save_to` also writes the file through `CallSite.Files.Create`, the chat's daemon's exclusive create
(never replacing a file), as generate_image's `save_to` does. The action does not mutate, but
`tool.file_write_params: [save_to]` makes a call that sets it ask for approval, since it writes the
user's disk.

### 9.2 Sheets and Calendar on Google's MCP servers

Google Sheets and Google Calendar moved the way Gmail did (§9.1), with no new manifest feature.

- Each manifest gained an `mcp:` block (`sheetsmcp.googleapis.com/mcp/v1`,
  `calendarmcp.googleapis.com/mcp/v1`, `elicitation: form`, every snapshot tool) on its existing
  oauth2 connection, and the MCP host joined `allowed_hosts`. `use: google` was rejected for the
  same reason as Gmail's: it would orphan every saved connection.
- No scope was added. Google's MCP reference lists, per tool, the scopes any one of which
  authorises it: `spreadsheets` covers all nine Sheets tools, and `calendar.events` plus
  `calendar.calendarlist.readonly` cover every Calendar tool, `suggest_time` included (the REST
  `freeBusy.query` does not accept `calendar.events`). Not yet checked against an authenticated
  account.
- **Calendar's MCP tools are read-only.** Its four write tools (`create_event`, `update_event`,
  `delete_event`, `respond_to_event`) are excluded: their `notificationLevel` defaults to `ALL`,
  so Google emails every guest when the agent omits it, and the approval card shows only the
  arguments the agent passed. An approval would read like a quiet edit. Agents write with the REST
  actions instead, whose `send_updates` defaults to `none` and is always sent, so who is emailed
  is a visible argument of the approved call. The MCP writes come back once go:mcp can send a
  manifest-set `notificationLevel` explicitly and the card names who is notified (caught in
  review of #4778).
- Every REST action stays for workflow nodes. Their tools are deprecated where an MCP tool
  covers them, each naming its replacement: the three Calendar read tools, and seven of the eight
  Sheets tools (`sheet.add` points at `update_spreadsheet`'s `addSheet`). `spreadsheet.create`
  and Calendar's `event.create`, `event.update` and `event.delete` stay undeprecated.
- `update_spreadsheet`'s ~20,700-character vendor description is curated under the 4,096 cap, the
  way `update_doc`'s is.
- The owner enables the "Google Sheets MCP API" and "Google Calendar MCP API" in the GCP project
  of the shared Google OAuth client. Until then only the agent tools fail.

### 9.3 More Google products through `use: google`

Three more products connect through the shared `google` grant exactly as Drive and Docs do: a
manifest with `connection.use: {integration: google, scopes: [...]}`, an `mcp:` block with
`elicitation: form` and `include: ["*"]`, and a checked-in snapshot. No new machinery, client ids
or KCL: the shared client already backs them.

| id | Server | Scopes requested | Tools |
|---|---|---|---|
| `google_slides` | slidesmcp | `presentations` | all 4; `update_presentation`'s ~29k-char description curated like `update_doc` |
| `google_tasks` | tasksmcp | `tasks` | all 12 |
| `google_chat` | chatmcp | `chat.spaces.readonly`, `chat.spaces.create`, `chat.messages.readonly`, `chat.messages.create`, `chat.messages.reactions.create`, `chat.memberships`, `chat.users.readstate`, `chat.users.spacesettings` | all 14 |

- **Chat** takes the least scope set that covers every tool, never `chat.spaces` or `chat.messages`
  (edit and delete). The one input that would need `chat.spaces`, `create_conversation`'s
  `historyOn`, is ruled out by a curated description. Google documents that Chat's write tools
  need a Chat app configured in the client's GCP project; reads do not.
- **Workspace search** (`workspacemcp`, `search_corpus`) is not an integration yet: Google offers
  it as a Workspace Developer Preview, which fails unless the client's GCP project is enrolled in
  the Developer Preview Program.
- Keep (`keepmcp`) and Meet (`meetmcp`) list no tools, and Forms, People and Contacts have no MCP
  server, so none of them is an integration yet.

Unverified (§11):
- whether Slides needs a drive scope beside `presentations` (as item 8 for Docs);
- which Chat tools fail without a configured Chat app.

## 10. Recovery (roll forward)

**Schema.** Every proto change is a new field. The only migration (a new table and a nullable
column) is backward-compatible.

**A broken backend is contained to its manifest.** The fix-forward is a catalog change:
- exclude a tool;
- set `elicitation: none`;
- set `resource: omit`;
- narrow `client_registration`;
- set `confirm: always`;
- fall back to `drive.file`.

**A broken registration self-heals.** Setting `invalidated_at` makes the next Start register a new
client.

**The workflow step** is behind `GetVersion`, so in-flight runs keep their old behaviour.

## 11. Unverified

Phase 0 or the named task resolves each of these.

1. **What full `drive` unlocks:** search and read across all of the user's files. `drive.file` is
   the documented fallback.
2. **SDK against Google.** Do `Connect` and `Close` work? Google answers GET and DELETE with 405.
   A raw `server/discover` without `_meta` returned `-32602`.
3. **Quota.** Does `server/discover` count against Google's 5k/day quota?
4. **Schemas.** How invopop and the LLM providers handle `$defs`/`$ref`.
5. **Revoke.** Does revoking via `oauth2.googleapis.com/revoke` remove the whole shared-client
   grant? The `google` manifest ships without `revoke` until this is disproven.
6. **Org policy.** Does the policy step of `Resolver.lookup` read only the ref's id?
7. **Consent screen.** Does the shared client's consent screen and verification cover `drive`
   (restricted; needs CASA) and `documents` (sensitive)?
8. **Docs scopes.** Does `google_docs` need a drive scope in addition to `documents`?
9. **Attio:**
   - Is a DCR https redirect accepted?
   - How is `resource` handled?
   - What is the token lifetime?
   - What does `whoami` return?
   - Do writes elicit? If they do, `confirm: mutating` would prompt twice; set `confirm: never`
     per tool.
   - Does the SDK work past auth?
10. **forge and spec:** whether `resource` is a reserved key in forge `pkg/oauth2` `Extra`, and the
    MCP 2025-11-25 wording on CIMD versus DCR.

## 12. Owner decisions (final, 2026-12-02)

1. **Agent-only.** MCP tools are agent tools only in v1. Using one as a node is refused clearly
   (§4.3).
2. **Google is not held back:**
   - it uses `/mcp/v1`;
   - form elicitation through the extended approvals ships in release 1;
   - scopes default to `drive` + `documents`, with CASA before a public launch, and `drive.file` as
     a one-line fallback;
   - every Drive and Docs tool is exposed;
   - Google's "always allow" choices are offered when Google supplies them.
3. **`drive.file`** is accepted only as a fallback. A Google Picker is out of scope.
4. **Attio:**
   - `mcp_oauth` with DCR, in the same release;
   - Reliant-side confirmation through the same card, via a manifest or per-tool `confirm` policy;
   - SQL, delete and merge tools are excluded in v1.
5. **Out of scope:** moving gmail, sheets and calendar to MCP; user-added remote MCP servers;
   runtime drift detection. The snapshot task stays.
6. **Revoke, CIMD, URL:**
   - Revoke on delete is skipped if it would kill the shared grant.
   - CIMD is preferred when the server advertises it.
   - The CIMD URL is `/integrations/oauth/client-metadata.json` on `PUBLIC_URL`, pending **owner
     review** before first use.

**Still with the owner:**
- confirming full `drive` (asked);
- the timing of CASA;
- reviewing the CIMD URL and branding.

---

## Appendix A. Implementation waves

### Rules for every task
- Work only in your owned files.
- Run no generator unless your task says so. That means `reliant forge generate`,
  `task generate:forge`, buf, and `go generate`.
  - Only W1-1 runs proto and store generation.
  - Only W2-1 runs the manifest schemagen.
- If you need a proto, migration or store change, stop and report it. Don't make it.
- Iterate with `task test:short -- ./<your pkgs>/...` and `reliant forge lint --scope <path>`.
- Never `git commit` or push. The orchestrator lands the work.
- The interfaces named below are pinned in §3.2, §5.1 and §7.

### Wave 1: foundation, plus new packages that are safe beside it

Only W1-1 touches `gen/`, `internal/store` or the protos. W1-2 to W1-6 are new packages or another
repo, and run no generator.

#### W1-1 Foundation

All the proto changes, the migration and the store, with one generate run.

**Owns:**
- `proto/reliant/v1/integration.proto`: everything in §2.1.
  - `IntegrationManifest.mcp=12`;
  - McpBackend (including `confirm=10`);
  - McpToolOverride (including `confirm=9`);
  - McpToolSnapshot and McpToolAnnotations;
  - `ActionSpec.mcp_tool=15` and `ActionSpec.confirm=16`;
  - `ConnectionSpec.use=11` and ConnectionUse;
  - `AuthMethod.mcp_oauth=5` and McpOAuthAuth;
  - `IdentityProbe.mcp_tool=10`.
- `proto/reliant/v1/connection.proto`: `Integration.connects_through=9` and `required_scopes=10`.
- `proto/reliant/v1/approval.proto`: `Approval.options=25`, `body_markdown=26` and ApprovalOption.
- The migration (§7.4): created with `task db:migration NAME=oauth_client_registrations`, annotated
  `forge:backward-compatible`.
- `internal/store/oauth_client_registration_repo_ext.go` (new), with:
  - `InsertOAuthClientRegistration`;
  - `ActiveOAuthClientRegistration(ctx, integrationID, issuer, redirectURI)`;
  - `OAuthClientRegistrationByClient(ctx, integrationID, clientID)`;
  - `InvalidateOAuthClientRegistration(ctx, id)`;
  - `LockOAuthClientRegistration(ctx, tx, key)`, an advisory transaction lock.
- `internal/store/oauth_flow_repo_ext.go`: read and write `client_registration_id`.
- `internal/db/core/oauth_client_registration.go`, plus the matching field on the core flow struct.
- All regenerated output:
  - `gen/**`;
  - the web proto TS;
  - the generated `internal/store` code;
  - `internal/integrations/manifest/schema/*.schema.json`. Run its `go generate` once, so the schema
    test stays green.

**Run, once, at the end:** `task generate:forge` and `reliant forge generate`.

**Tests:**
- Store tests (pgtest) for every new query, including the active-unique index and invalidation.
- `task generate:check` is clean.
- `forge lint --migration-safety` passes.
- `go build ./...` passes.

#### W1-2 serverclient and mcptest

**Owns:** `internal/mcp/serverclient/**` (new), including `mcptest/`.

**Implements:**
- exactly the §3.2 API: `Client`, `New`, `Call`, `ListTools`, `Endpoint`, `CallRequest`,
  `InputResponse`, `InputRequest`, `Result`, `ParseFormChoice` and `Error`;
- the `authTransport`;
- conversion (§3.3);
- the import guard (§3.5).

**Imports:** the SDK and the standard library only. No `internal/integrations`, no proto.

**mcptest exposes:**
- `NewServer(t, tools ...mcptest.Tool) *Server`;
- `NewScripted(t, steps ...Step) *Server`;
- on each server: `.URL`, `.Client()` (which trusts its TLS) and `.Requests()`.

**Tests:**
- every scripted case in §8;
- `ParseFormChoice` against Google's real schema;
- the import guard.

#### W1-3 mcpauth: discovery, DCR, CIMD

**Owns:** `internal/connections/mcpauth/**` (new), including `mcpauthtest/`.

**Exposes:**
- `type Metadata struct{Resource, Issuer, AuthorizationEndpoint, TokenEndpoint,
  RevocationEndpoint, RegistrationEndpoint string; CIMDSupported bool; TokenAuthMethods,
  ScopesSupported []string; ScopeHint string}`
- `NewDiscoverer(c *http.Client, ttl time.Duration) *Discoverer`
- `(*Discoverer).Discover(ctx, resourceURL, pinnedIssuer string) (*Metadata, error)`
- `type Registration struct{ID, IntegrationID, Issuer, RedirectURI, Method, ClientID string;
  ClientSecret vault.Secret; TokenAuthMethod, AuthorizationEndpoint, TokenEndpoint,
  RevocationEndpoint string; SecretExpiresAt *time.Time}`
- `type Store interface{Active(ctx, integrationID, issuer, redirectURI string) (*Registration,
  error); ByClientID(ctx, integrationID, clientID string) (*Registration, error); Create(ctx,
  *Registration) error; Invalidate(ctx, id string) error; Locked(ctx, key string, fn
  func(context.Context) error) error}`
- `NewRegistrar(s Store, c *http.Client) *Registrar`
- `(*Registrar).Client(ctx, ClientRequest{IntegrationID, RedirectURI string; Meta *Metadata; Order
  []string; CIMDURL, ClientName, ClientURI, LogoURI string; Scopes []string}) (*Registration,
  error)`
- `CIMDDocument(CIMDConfig{URL, ClientName, ClientURI, LogoURI string; RedirectURIs []string})
  ([]byte, error)`
- `mcpauthtest.NewAuthServer(t, opts)`, as described in §8.

**Tests:**
- issuer mismatch;
- the Attio decoy document;
- a pinned issuer that is absent;
- non-https endpoints;
- a `resource` mismatch;
- no S256;
- caching and singleflight;
- CIMD preferred when advertised;
- exactly one registration under concurrency, using an in-memory `Store` fake;
- `invalid_client`.

#### W1-4 toolinput contract

**Owns:** `internal/toolinput/**` (new, standard library only).

**Implements** everything in §5.1:
- `MetadataKey`, `Source`, `Option`, `InputRequired`, `Decision`, `Resume`;
- `Encode`/`Decode` and `WithResumes`/`ResumeFor`;
- `ArgsHash`: canonical JSON with sorted keys;
- `OptionsFromChoices`;
- `DecisionFor`: the §5.4 table;
- `ApprovalMetadata`, with keys `options` ([{value, label, description, denies}]) and
  `body_markdown`.

**Tests:**
- the Encode/Decode round trip;
- `ArgsHash` is unaffected by key order;
- every row of `DecisionFor`.

#### W1-5 Snapshot tool and the Google snapshots

**Owns:**
- `tools/mcpsnapshot/**` (new);
- the `integrations:mcp-snapshot` target in `Taskfile.yml`. `ID=` reads `mcp.url` from the manifest
  once manifests exist; `URL=`/`OUT=` works now;
- the new files `internal/integrations/catalog/google_drive/mcp_tools.yaml` and
  `catalog/google_docs/mcp_tools.yaml`, generated from `/mcp/v1`.

**Behaviour:**
- POST `tools/list`, sending `MCP_SNAPSHOT_BEARER` when it is set.
- Normalise to the McpToolSnapshot YAML fields `name`, `title`, `description`, `input_schema`,
  `output_schema` and `annotations{read_only_hint, …}`.
- Sort by name, keep property order, and add a "generated: do not edit" header.
- `--oauth` is W3-1's job.

**Tests:** normalisation of a fixture served through `httptest`. The test runs no child process, so
it is `-short`-safe.

#### W1-6 control-plane KCL (other repo)

**Owns:**
- `control-plane/deploy/kcl/prod/config.k`: `GOOGLE` in `oauth_client_secrets`, plus the redirect
  URI comment.
- `control-plane/deploy/kcl/prod/main.k`: `RELIANT_OAUTH_GOOGLE_CLIENT_ID` in
  `_reliant_oauth_client_ids`.

**Verify:** `reliant forge env render prod` in control-plane.

**Land:** it lands as a separate control-plane PR, listing the owner's GCP console steps (§6.4) in
the body.

### Wave 2: core implementation

Wave 2 needs W1-1 to W1-4.

#### W2-1 Manifest loader

**Owns:**
- `internal/integrations/manifest/mcp.go` and `mcp_test.go` (new);
- `manifest.go`: the parseNode hook, rule 10, and the `use` cross-check in `LoadFS`;
- `auth.go`: the `mcp_oauth` method kind and rule 11;
- `manifest/testdata/mcp/**`;
- `manifest/schema/rules.go`, then rerun the manifest schemagen.

**Exposes:** `manifest.AgentOnly(m, a) bool`, `manifest.MaxMcpToolDescription` and
`manifest.AuthMcpOAuth`.

**Tests:**
- every rule in §2.3, each as a failing-first case;
- expansion goldens, using Google's real snapshot and an Attio-style fixture with hyphenated names;
- `confirm` resolution;
- refusal of user-trust manifests.

#### W2-2 mcpaction executor

**Owns:**
- `internal/integrations/mcpaction/**` (new);
- `internal/integrations/httpaction/httpaction.go`: add `Result.InputRequired
  *toolinput.InputRequired` and export `Truncate`;
- one blank import in `internal/app/providers_worker.go`.

**Behaviour:**
1. Registers `go:mcp`.
2. Builds the `Endpoint` from `call.Manifest.GetMcp()` and `call.Action.GetMcpTool()`.
3. Strips `connection`.
4. Calls `serverclient` with the credential as the `Authorizer`, retrying once with `Rejected` on
   401.
5. Maps errors per §3.4.
6. Maps `InputNeeded` to `InputRequired` (§5.2) through `toolinput.OptionsFromChoices`.
7. On a vendor resume (`toolinput.ResumeFor(ctx, callID)`), replays with `RequestState` and
   `InputResponses`. The call id comes from the `CallSite`, which is threaded into the executor.

**Tests**, against `mcptest`:
- the §3.4 table;
- the replay echo;
- the token never leaks;
- `connection` is stripped.

#### W2-3 Connections: shared `use` resolution

**Owns** these files and their tests:
- `internal/connections/resolver.go`;
- `internal/connections/use.go` (new): owner resolution, consumer hosts, the scope check;
- `internal/connections/service.go`;
- `internal/integrations/connauth/connauth.go`;
- `internal/handlers/connection/rpc_list_integrations.go`.

**Implements:**
- `Ref.Via` and `Ref.RequiredScopes`;
- the `missing_scopes` result;
- the host pin taken from the consumer;
- filling `connects_through` and `required_scopes`.

**Tests:**
- the resolution order (pgtest);
- a `google_docs` credential refuses `drivemcp`;
- the gmail, sheets and calendar tests are untouched and still green.

#### W2-4 Connections: broker, tokensource, providers

This task covers the `use` Start path and `mcp_oauth`.

**Owns** these files and their tests:
- `internal/connections/{oauth.go, tokensource.go, providers.go, http.go}`;
- `internal/connections/registrations.go` (new): the `mcpauth.Store` adapter, which seals secrets
  with the vault;
- `internal/connections/probe_mcp.go` (new): `IdentityProbe.mcp_tool` through `serverclient`.

**Implements:**
- for `use` Start: the owner provider, the scope union, the default `reconnect_id`, and
  `login_hint`;
- §7.2's Start, Complete, refresh and revoke for `mcp_oauth`;
- the CIMD route.

**Tests**, using pgtest with `mcpauthtest` and `mcptest`:
- exactly one `/register` under 20 concurrent Starts;
- `resource` sent, and omitted when configured;
- `invalid_client`, then re-registration;
- refresh uses the registration's client;
- the probe's identity.

#### W2-5 Tool side: confirm policy and input_required

**Owns:** `internal/llm/tools/integration_tools.go`, plus the new
`internal/llm/tools/integration_confirm.go`, and their tests.

**Implements:**
- §5.3: `ActionSpec.GetConfirm()`, `toolinput.ArgsHash` and `ResumeFor`;
- copying `Result.InputRequired` into the response metadata under `toolinput.MetadataKey`;
- passing `call.ID` into the runner's `CallSite`.

**Tests:**
- with no resume, the tool returns a Reliant `InputRequired`;
- an `ALLOW_ONCE` resume proceeds;
- a denial returns a tool error;
- a hash mismatch is refused;
- a vendor `InputRequired` passes through.

#### W2-6 Workflow pause and replay

**Owns:**
- `internal/workflow/runtime/mcp_input_flow.go` (new);
- the hook in `internal/workflow/runtime/workflow.go`, next to `executeWithActivationApprovals`
  (`:5127`);
- `approval_flow.go`;
- `activities/types/runtime_context.go`: `InputResumes map[string]*toolinput.Resume`;
- `activities/handlers/execute_tools.go`: `toolinput.WithResumes` beside `:470`;
- `activities/handlers/approval.go`: persist `ApprovalMetadata`.

**Implements:** §5.4, gated by `GetVersion`.

**Tests** (Temporal test env, with a fake tool):
- the vendor source and the Reliant source;
- deny;
- timeout → cancel;
- unattended → no card;
- the 3-round cap;
- replaying an old history.

### Wave 3: surfaces and catalog

Wave 3 needs wave 2.

#### W3-1 Catalog manifests

**Owns:**
- `internal/integrations/catalog/{google, google_drive, google_docs, attio}/**`;
- `catalog/params_documented_test.go`: the `manifest.AgentOnly` exemption;
- `tools/mcpsnapshot/**`: add `--oauth`, a loopback `mcp_oauth` sign-in through `mcpauth`, for a
  developer's own account.

**Manifests**, per §2.2 and §6.1:
- `google` without `revoke`;
- Drive with `drive` and `include: ["*"]` on `/mcp/v1`, with form elicitation;
- Docs with `documents`;
- Attio with `confirm: mutating` and the five exclusions;
- curated descriptions where the vendor's are too long (`update_doc`), plus the guidance sentence
  (§4.2).

The Attio snapshot needs a developer to run `task integrations:mcp-snapshot ID=attio -- --oauth`.

**Tests:** catalog load-all, plus per-manifest tests for scopes, tool counts and exclusions.

#### W3-2 Approval handlers

**Owns:** `internal/handlers/approval/**`.

**Implements:**
- options and body read from metadata in `ListApprovalsByChat`;
- `action_taken` validation in Approve/Deny and in the batch RPCs.

**Tests:** valid, invalid and missing values, and the `denies` flag.

#### W3-3 Approval card UI

**Owns:**
- `frontends/web/src/components/Chat/{PermissionsPanel,ApprovalCardView,ApprovalBatchConfirm}.tsx`;
- `frontends/web/src/lib/approvalCard.ts`;
- their tests.

**Implements:**
- the markdown body;
- the allow and deny groups (a primary split button, and a secondary deny), which send
  `action_taken`.

**Tests** (vitest): 2-option and 4-option sets, and an old approval with no options.

#### W3-4 Connections UI

**Owns:** the connections page and the integration card components that render `ListIntegrations`,
under `frontends/web/src/components/`, with their tests. Locate them yourself, and don't touch
`Chat/`.

**Implements:**
- "Uses your Google connection";
- "Allow access" and "Needs access", through `StartOAuth` with the consumer's id;
- the Attio sign-in;
- the workspace label.

**Tests:** vitest.

#### W3-5 Agent-only node refusal

**Owns:**
- `internal/workflow/runtime/activities/handlers/action.go`;
- the catalog resolve it calls;
- the workflow validator's `uses:` check. Locate it; it is outside `mcp_input_flow.go`.

**Implements:** §4.3, using `manifest.AgentOnly`.

**Tests:**
- a workflow using `google_drive/search_files@1` fails validation with the message;
- the action activity refuses it as well.

### Wave 4: end to end

Wave 4 needs wave 3.

#### W4-1 Google and confirm, end to end

**Owns:** `internal/llm/tools/integration_mcp_test.go` (new).

**Setup:** a fake `CredentialSource`, `mcptest` and `UseIntegrationRunner`.

**Checks:**
- the placement is server, and `NeedsMachine` is false;
- Docs is withheld without `documents`;
- elicitation produces `input_required`, and the replay succeeds;
- `attio__create_record` asks for confirmation first.

#### W4-2 Attio `mcp_oauth`, end to end

**Owns:** `internal/connections/mcpoauth_e2e_test.go` (new).

**Path:** the real broker and resolver (pgtest), with `mcpauthtest` and `mcptest`:
1. Start;
2. consent;
3. Complete;
4. the resolved credential;
5. a tool call;
6. a refresh.

### Wave 5: the gate

One task, after everything else.

#### W5-1 Gate

Run once: `reliant forge generate && reliant forge lint && go build ./... && task test`.

Fix only mechanical fallout, and only in files whose owning task has finished. Report anything
substantive.
