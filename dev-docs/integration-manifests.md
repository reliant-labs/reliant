# Authoring an integration manifest

An integration is data: `internal/integrations/catalog/<id>/`. The Go structs in
`internal/integrations/manifest` (`reliantv1.IntegrationManifest`, which the loader
decodes strictly) are the one definition of the format. Everything else about the
format is generated from them.

## One source of truth

| Fact | Authored once in | Derived from it |
|---|---|---|
| The manifest format | `proto/reliant/v1/integration.proto` + the rules in `internal/integrations/manifest` (patterns, enums, bounds) | `internal/integrations/manifest/schema/*.schema.json` |
| An integration (actions, events, schemas) | its YAML under `catalog/<id>/` | the catalog index, tool definitions, pickers |

The schema is published at `internal/integrations/manifest/schema/`:

- `manifest.schema.json`: a whole manifest (what the loader decodes, after fragments are joined).
- `action.schema.json`: one file of `actions/`.
- `event.schema.json`: one file of `events/`.

Regenerate with `go generate ./internal/integrations/manifest/schema` (`forge.yaml`'s
`manifest-schema` generate hook, so `task generate:forge` runs it too) after changing the proto or a rule in the
`manifest` package. `TestPublishedSchemasAreCurrent` fails when the checked-in files
are stale, and `TestCatalogManifestsSatisfyTheSchema` checks every catalog manifest
against them. Never edit the JSON by hand.

Every manifest file starts with a `yaml-language-server` comment so editors validate
and complete it:

```yaml
# yaml-language-server: $schema=../../manifest/schema/manifest.schema.json
```

(`actions/*.yaml`: `../../../manifest/schema/action.schema.json`; `events/*.yaml`:
`.../event.schema.json`; the path is relative to the file.)

## Layout

Small integrations are a single `manifest.yaml`. A large one is split:

```
catalog/github/
  manifest.yaml        id, connection, keywords, and the ordered lists below
  types.yaml           (optional) the value of the manifest's `types:` key
  actions/<id>.yaml    one action per file; the file name is the action id
  events/<id>.yaml     one trigger per file; the file name is the trigger id
  schemas/<name>.yaml  shared pieces, reached only through $ref
```

`manifest.yaml` lists its entries in the order they should appear:

```yaml
actions:
  - $ref: actions/user.get.yaml
  - $ref: actions/issue.create.yaml
triggers:
  - $ref: events/issue.opened.yaml
```

Order is meaningful (tool definitions and pickers list in it), so a manifest that
declares `actions:` or `triggers:` must name every file in its directory; an unlisted
file is a load error. A manifest with no `actions:` key takes the files in file-name
order. Entries may also be written inline.

## `$ref`

`{ $ref: ../schemas/owner.yaml }` stands for the content of that file, in place of the
whole mapping it appears in. It replaces YAML anchors, which cannot cross files.

- The path is relative to the file that contains it and must stay inside the
  integration's directory.
- A `$ref` takes no sibling keys, and a cycle is an error.
- Only a path ending in `.yaml`/`.yml` is a fragment reference. A JSON Schema
  `$ref: "#/$defs/x"` inside `params` or `data` is left alone.
- A file in `schemas/` that nothing references is an error.

## Value types

`types.yaml` (or `types:` in `manifest.yaml`) lists the value types an integration
defines; a workflow input or a trigger attribute names one as `<integration>.<id>`
(`github.repository`; inside the manifest a bare `repository` works too). A type is
data: nothing in Go knows what it is.

```yaml
- id: repository
  value: { type: string, pattern: "^[^/]+/[^/]+$", examples: [acme/app] }   # JSON Schema of ONE value
  options:                      # where a picker gets candidate values
    action: app.installation_repositories.list   # a read-only list action of this manifest
    params: { installation_id: "{{ has(scope.installation) ? dyn(int(scope.installation)) : dyn(null) }}" }
    search: client              # client, or param:<name> to pass the query to the action
    value: item.full_name       # CEL over one item of the action's output
    label: item.full_name
    annotations: { can_push: item.can_push }
    warnings:
      - when: "context.acting_identity == 'app' && !option.annotations.can_push"
        message: The bot cannot write here.
    scope: { installation: { type: installation } }   # other typed values the list depends on
```

Load checks everything that can be checked: the value schema compiles and its
examples are valid values; the action exists, does not mutate and runs on the
server; every projection compiles **and reads only fields the action's
`output.schema` declares**; `params` name params the action has and supply every
param it requires; `search`, `paging` and `scope` refer to real params, fields and
types; scopes do not form a cycle; and every attribute `type:` (and every scope type
naming another integration) resolves to a declared type. Projections see `item`
(one output item), and warnings also `option` and `context`; param templates see
`scope`, `query` and `page_token`, and may use the strings extension (`split`, ...).
A param template that renders to null leaves its param out.

`options.items` defaults to `output.items`, which is where a list action that
paginates returns its list.

### Actions that walk

Some listings are two calls deep (GitHub: your installations, then each one's
repositories). `request.fan_out` expresses that without code: the enclosing request
lists parents, and `fan_out.request` runs once per parent, its pages concatenated into
one list. The parent is `parent` in the per-parent templates and in `output.select`.
Both requests must paginate (even for one page), a walk is one level deep, more than
`max_items` parents (default 50) is an error rather than a silent cut, and a
non-retryable failure listed in `skip_status` drops that parent (it went away between
the two calls) while any other failure fails the action, so a partial list is never
returned as a complete one.

### Actions that write

A mutating action declares `repeatable`: whether sending the same request twice leaves
what sending it once does **and** notifies nobody twice. Setting a title or adding a
label is `true`; posting, creating, sending or spending something is `false`, and so is
anything you are unsure about. A workflow step whose write was cut off after it may have
gone out is sent again only when it is `true`. Only an action whose method the caller
chooses (`http/request`, `attio/request`) leaves it out. `TestWhichWritesAreHeldBack`
fails for a mutating action without it, and names every one that is `true`.

## Webhook events and their data schema

An event's `data:` is the JSON Schema of `trigger.payload.data`. For GitHub it is
**generated**, together with the Go that fills it, from one source:

```
internal/integrations/webhook/github/projection/
  provider.yaml            the pinned upstream schema, the caps, the envelope every event carries
  objects/<name>.yaml      a projected object several events share (user, pr, issue, ...)
  <trigger id>.yaml        one event: its catalog prose, attributes and data
tools/integrationgen/upstream/octokit-webhooks-schemas/schema.json   the vendored upstream schema
```

`go run ./tools/integrationgen` (`forge.yaml`'s `integrations` generate hook, so
`task generate:forge` runs it too) turns that into

| Output | Replaces |
|---|---|
| `webhook/github/zz_projection_generated.go`: the `mappings` table and one attrs and one data func per event | the hand-written projections in `data.go` |
| `catalog/github/events/<id>.yaml`: attributes and the closed `data` schema | the hand-written event fragments |
| `catalog/github/schemas/<object>_schema.yaml` | the hand-written object schemas |
| the `triggers:` list of `catalog/github/manifest.yaml` (a new event is appended) | |

Schema and parser come from the same lines of a spec, so they cannot drift. What
stays by hand: the parser's routing (`parse.go`: the envelope, access, revocations,
our own bot), the helpers the generated code is written in (`data.go`), the shared
attribute declarations (`schemas/attr_*.yaml`), and the named hooks (`hooks.go`).
`TestEmittedDataConformsToTheDeclaredSchema` still holds the emitted `Data` to the
schema, now as a check on the generator and on the fixtures.

### What a spec says

```yaml
# projection/pull_request.closed.yaml
id: pull_request.closed            # the trigger id; the file is named for it
event: pull_request.closed         # <X-GitHub-Event>.<action>, or the bare event (push)
display_name: Pull request closed
summary: A pull request was closed or merged.
description: >-
  Fires when a pull request is closed. Match merged: "true" for merges only.
keywords: [pr, merged, merge]
attributes:
  - { group: pr }                  # branch + base_branch, defined once in provider.yaml
  - { name: merged, description: '"true" when the pull request was merged.', example: "true", from: pull_request.merged, kind: boolean }
data:
  number: integer
  pull_request: { kind: object, object: pr }     # a shared objects/pr.yaml
```

The envelope (`repository`, `installation_id`, `sender`, `action` attributes; `action`,
`repository`, `sender` data) is added to every event; `omit: [action]` drops one.

**Field kinds** (`data:` and `objects/*.yaml`; a bare word is a kind):

| Kind | Emits |
|---|---|
| `string` | the text at `from:` (default: the field name); `cap: true` cuts it at `caps.text_bytes`; `lower: true`; `omit_empty: true` leaves it out when empty; `enum:` is schema-only |
| `integer` | the JSON number as an int64; `omit_empty: true` leaves it out when absent |
| `boolean` | `value == true` |
| `present` | true when the value is a JSON object (a marker such as `issue.pull_request`) |
| `names` / `integers` | the `pluck:` key of each element of a list, at most `caps.list_items` |
| `strings` | a list of strings, at most `caps.list_items` |
| `object` | `object: <name>` (a shared object) or inline `fields:`; `omit_empty: true` drops it when the source is not an object |
| `list` | `object: <name>` per element, at most `max: <caps.lists key>` |
| `markers` | the `<!-- name key=value ... -->` markers of the text at `from:`, read from the whole text before any cap, as `[{name, attrs: {key: value}}]`: at most 16, in order, none from a code block or span (`webhook/github/markers.go` has the grammar); `omit_empty: true` leaves out an empty list |

`optional: <why>` on a field excuses it from existing in every event's upstream
definition (a pull request in a review event is slimmer than a full one); it must
still exist in at least one. `unchecked: <why>` excuses a field from the upstream
check entirely.

**Attributes** are strings. `from:` is the payload path (several are tried in order);
`kind: boolean` or `hook: <name>` yield `"true"`/`"false"`; `lower:` and
`strip_prefix:` shape a string. `use: <name>` stands for a shared declaration in
`catalog/github/schemas/attr_<name>.yaml`. A hook is a `func(any) bool` in
`webhook/github/hooks.go` (`mentionsReliant`, `isObject`, `isSet`); logic that is
not a projection stays Go, named from the spec.

`shrink:` (push) says how an oversized payload is cut to `caps.data_bytes`: the list
loses the `drop` keys of each element, then elements from the end, and `flag` is set.

### Adding an event

1. Add the fixture: a recorded delivery as `webhook/github/testdata/<event>.<action>.json`
   (the file name starts with the `X-GitHub-Event` header).
2. Add `projection/<trigger id>.yaml` as above. Reuse `objects/` and the attribute
   groups; a new shared shape is a new `objects/<name>.yaml`.
3. `go run ./tools/integrationgen`. It fails, naming the file and the path, if a kept path
   does not exist in the event's upstream definition (`issues$opened`, `push$event`) or
   upstream types it differently than the kind can read.
4. `go test ./internal/integrations/...`: conformance requires the fixture to produce
   every declared property, so a field no fixture exercises is a gap to fill.

No Go, no catalog YAML and no manifest edit by hand.

### Bumping the upstream schema

The upstream schema is a check, not a source of types: nothing is copied out of it.
It pins what GitHub says the payload contains, so a bump surfaces every field the
projection keeps that moved.

1. Download the new `schema.json` over the vendored one (`npm pack @octokit/webhooks-schemas@<v>`)
   and update `upstream.version` and `upstream.sha256` in `provider.yaml` (the generator
   refuses a file whose hash is not the pinned one). Update the notice in `LICENSES.txt`.
2. `go run ./tools/integrationgen`. A renamed, removed or retyped field fails with the event,
   the spec and the path. Fix the spec (a rename is `from:`; a field GitHub dropped leaves
   the payload, which is a manifest `version` bump) and rerun. A new upstream event or field
   changes nothing until a spec asks for it.
3. `go test ./internal/integrations/...`: the conformance test runs the fixtures through the
   regenerated projection. Re-record fixtures if GitHub's shape changed.

`TestRepositoryGeneratedFilesAreCurrent` (and `go run ./tools/integrationgen -check`) fail
when a generated file differs from what the specs produce.

## Identity probe

`connection.probe` is one request that asks the provider which account a credential
acts as. It labels a new connection, gives an oauth2 connection its dedupe key, backs
Test connection, and, with `routes_events: true`, checks a pasted credential before
it is saved. The probe carries the connection's `default_headers` and its credential,
and only to `base_url`'s host or a declared `allowed_hosts` one. `ok`, `external_id`,
`label` and `sender_id` are CEL over `response`, the parsed body.

Most probes are a GET:

```yaml
probe:
  path: /user
  external_id: string(response.id)
  label: response.login
```

A provider whose "who am I" is a POST, such as a GraphQL API, declares a literal JSON
body:

```yaml
probe:
  method: POST
  path: /graphql
  body:
    query: "{ viewer { id name } organization { id name urlKey } }"
  ok: "!has(response.errors)"
  external_id: response.data.organization.id
  label: response.data.organization.name
  sender_id: response.data.viewer.id
```

- `method` is `GET` (the default) or `POST`, and `body` requires an explicit `POST`.
- `body` is a JSON object written as YAML, the same form as an action's
  `request.body`. It is sent encoded as compact JSON (`manifest.ProbeBody`), with
  `Content-Type: application/json`. That header overrides `default_headers`, and
  `probe.headers` may not declare it.
- The body is never templated. A probe runs before the connection is trusted, so a
  `{{` in any key or string is refused at load. The encoded body is at most 8 KiB.
- A probe without a body sends none, as before.

GraphQL reports errors with HTTP 200, an `errors` array and `data: null` or a null
field. The probe then fails anyway, because `external_id` reads a field that is absent.
Add `ok: "!has(response.errors)"` so that the failure is reported as a refused
credential, not an unreachable provider.

The error a failed probe returns names only a class (`unauthorized`, `unreachable`).
It never includes the provider's body or the credential.

## MCP-backed integrations

A curated manifest may back its actions with a vendor's hosted MCP server: an `mcp:`
block whose checked-in snapshot (`snapshot: {$ref: mcp_tools.yaml}`, written by
`task integrations:mcp-snapshot`) becomes one agent-only action per included tool.
The design is `dev-docs/design/integration-mcp-backend.md`; two rules are worth
knowing when you write one.

**A per-connection endpoint.** `mcp.url` may name declared connection params in its
path, never its host, query or fragment, so the host check against `base_url` and
`allowed_hosts` still holds:

```yaml
connection:
  base_url: https://app.cogny.com
  connection_params:
    - { name: workspace, display_name: Workspace id, pattern: "[A-Za-z0-9_-]{1,128}" }
mcp:
  url: "https://app.cogny.com/mcp/w/{{ connection.params.workspace }}"
```

Each connection's url is rendered with its own params (`manifest.McpURL`), for tool
calls, the MCP probe, OAuth discovery and the RFC 8707 resource alike. A templated
url has no endpoint of its own, so a snapshot refresh passes one connection's
endpoint with `-url`, or a saved `tools/list` answer with `-from-file`; `-source`
names the endpoint the file's header records (keep a tenant's id out of it). An MCP
probe sees `connection.params` beside `response`, so a server whose url names the
account may identify it by the param (`external_id: connection.params.workspace`).

**A generic call-tool.** Some vendors expose one tool that calls any other by name
(Cogny's `call_integration_tool`). Name the argument that carries the target with
`dispatch_param`:

```yaml
mcp:
  tools:
    call_integration_tool: { dispatch_param: tool }
    call_integration_write_tool: { dispatch_param: tool, confirm: always, mutates: true }
```

The action stays a write at load (a dispatcher on `read_tools`, or with
`mutates: false`, is refused), so its policy is `mcp.confirm`'s for a write. Per call,
it skips the confirmation card only when the argument names a snapshot tool this
backend classifies as a read (`manifest.McpCallReads`); an unknown tool, a write, a
missing or non-string argument, another dispatcher, or an override with
`confirm: always` keeps the card, and the card's title names the target. The argument
must be a string property of the tool's input schema. A dispatch target counts as a
read only when it is in the snapshot, so keep every tool `read_tools` names in it
even when it is not included.

## Reliant Cloud platform events: generated from control-plane's proto

`reliant_cloud`'s triggers beyond the hand-written `vulnerability.found` are
**generated** from control-plane's own catalog of event types: the vendored
`proto-vendor/controlplane/services/platform_events/v1/platform_events.proto`.
Each arm of `PlatformEvent.payload` names its type in the
`(controlplane.v1.platform_event_type)` option (extension 51801), and
`go run ./tools/integrationgen` (`tools/integrationgen/platform.go`, the same
`integrations` generate hook) writes, per arm:

| Output | What it holds |
|---|---|
| `catalog/reliant_cloud/events/<type>.yaml` | the trigger: prose from the proto comments; attributes (the envelope's project, environment, environment_id, environment_kind, workload, release_version, plus the payload fields in `platformRoutingAttributes`); `data` = the envelope's fields and the payload's, flattened, closed, typed as the delivery renders them (int64 a number, Timestamp RFC 3339, a field marked UNTRUSTED `x-untrusted: true`) |
| the `# BEGIN/END Generated` block of `catalog/reliant_cloud/manifest.yaml`'s `triggers:` | one `$ref` per arm, in the proto's order; the rest of the manifest is hand-written |

A new event type is a control-plane proto change: merge it there, re-vendor
(`task contract:controlplane:sync`), `task generate:forge`. The poller
(`internal/integrations/reliantcloud/platform.go`) delivers every type of the
same vendored proto (`reliantcloud.PlatformEventTypes`, read from the compiled
descriptor), so a re-vendor makes a new type both a trigger and delivered; a type
`reliantcloud.DeliversEvent` does not list would be refused at activation
(`triggers.PartialDelivery`) and its generated description would say so. The
routing attributes are one table, `reliantcloud.PlatformRoutingAttributes`,
read by the generator and the delivery alike.

Delivery. One cursor per trigger over the org's log (`ListPlatformEvents`,
stored beside the vulnerability feed's per-project cursors in the trigger's
registration cursor as `"e"`), with the trigger's event types and its
`match` on project, environment and workload sent as server-side filters (a
superset: the poll still routes every item). Item id
`<type>:<dedupe_key or event id>`. Control-plane's doorbell,
`POST /internal/triggers/platform-events/notify` `{"org_id": ...}`
(internal-service JWT, `internal/controlplaneroutes/platform_events_notify.go`), asks each
of that org's platform-event triggers' poll schedules for one poll now
(`reliantcloud.Doorbell`, coalesced per org, `triggers.Syncer.PollNow`); the
poll stays the source of truth, so a lost ring costs latency only. The generator refuses an arm without a
type, two arms of one type, a payload field that shadows an envelope field, and a
routing attribute that is not a singular string. Golden test:
`tools/integrationgen/testdata/platform` (`go test ./tools/integrationgen -run TestPlatform -update`).

## Checking a change

```
go generate ./internal/integrations/manifest/schema && go run ./tools/integrationgen
task test:short -- ./internal/integrations/... ./tools/integrationgen/...
```
