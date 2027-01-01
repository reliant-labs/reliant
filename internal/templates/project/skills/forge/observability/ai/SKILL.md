---
name: observability/ai
description: The built-in AI hub — LLM and workflow monitoring every hosted forge app gets from its OpenTelemetry GenAI spans (pkg/obsbuiltin's AI dashboards, the console's AI group) — runs, success, duration, model calls and tokens by workflow, node, agent, model, provider, user and org, errors and retries, tools; the attribute contract (gen_ai.* plus forge.ai.*), emitting it with pkg/observe/genai or its Python (reliant_forge.genai) and TypeScript (forge-web-runtime/genai) twins, why AI spans are never sampled, and what cost it shows (only a gateway-reported one).
keywords:
  - llm observability
  - token usage
  - llm cost
  - prompt tracing
  - agent tracing
---

# The AI hub

A forge app that calls models gets LLM and workflow monitoring in the console's
**AI** group, beside Product and Services, with nothing declared. Six built-in
dashboards (`pkg/obsbuiltin`, `AIDashboards`) read the OpenTelemetry **GenAI
semantic conventions** out of the environment's own traces (`otel_traces`):

| Dashboard | id | Answers |
|---|---|---|
| AI overview | `ai` | runs, run success rate, p50/p95 run duration, model calls, tokens, prompt-cache hit ratio, gateway-reported cost; runs by outcome, calls and tokens by day |
| AI by workflow | `ai-workflows` | per workflow: runs, success, p50/p95, calls and tokens per run, top model; runs per day; per node and per agent |
| AI models & providers | `ai-models` | tokens and calls by model per day; per provider × model: calls, error rate, p50/p95, time to first token, output tokens/s, cache hit, reported cost; calls served by another model |
| AI by user | `ai-users` | users per day; top users and orgs by tokens |
| AI errors & retries | `ai-errors` | call error rate, retries, failures by `error.type`, backoffs by status, failures by model, failed runs with their first failing call |
| AI tools | `ai-tools` | per tool: calls, error rate, p50/p95, where it ran; calls per day; run time in tools vs model calls; tools of failed runs |

They are hosted-only like the product dashboards (sql panels, which a local
HyperDX cannot draw) and ship in every release bundle. A static site gets none.
Override one with a same-named file (`deploy/observability/dashboards/<project>-ai-models.json`),
exactly as for any generated dashboard (`observability/dashboards`). An older
console lists the AI group under Custom.

## Where the numbers come from

Every panel is one read-only SELECT over raw spans; there is **no rollup**, so
the longest range a panel answers is the environment's trace retention (the
dashboards open on 7 days). Only the spans' attributes matter, so any emitter of
the conventions feeds them: forge's helpers below, Reliant, or another
language's instrumentation.

- **A model call** is a span with `gen_ai.operation.name` = `chat`,
  `text_completion`, `generate_content` or `embeddings`.
  The model is `gen_ai.response.model`, else `gen_ai.request.model`; the provider
  `gen_ai.provider.name`, else the older `gen_ai.system`.
- **Tokens** are `gen_ai.usage.input_tokens` / `output_tokens` as reported
  (input includes cache reads). Cache reads are
  `gen_ai.usage.cache_read.input_tokens` (the older
  `cache_read_input_tokens` is read too).
- **A run** is every span sharing `forge.ai.run.id`, across traces: a run that
  continues in a new trace (continue-as-new, resume) is still one run. Its
  duration is its first span's start to its last span's end, paused time
  included. Its outcome is its last `invoke_workflow` span's: `error.type`
  `canceled` is Cancelled, an error status Failed, else Succeeded; a run whose
  workflow span is not reported yet is In progress. Success rate is succeeded
  over succeeded + failed.
- **A failure** is an error status, except `error.type` = `canceled`: a
  cancellation is never an error.
- **Cost**: forge never prices a call. A figure appears only where the span
  carries the cost its provider or gateway **reported** (`forge.ai.cost.usd`,
  or Reliant's older `reliant.cost_usd`), labelled "reported"; a range with
  none shows no figure, never $0. It is not an invoice: billing is the
  control plane's.

## The attribute contract

`pkg/observe/genai` (`reliant forge project libraries observe/genai`) holds every
name as a constant. A semver-1 contract: a name is never renamed in place.

| Attribute | On | Meaning |
|---|---|---|
| `gen_ai.operation.name` | every AI span | `chat`, `invoke_agent`, `execute_tool`, `invoke_workflow`, ... |
| `gen_ai.provider.name`, `gen_ai.request.model`, `gen_ai.response.model`, `gen_ai.response.id`, `gen_ai.response.finish_reasons` | model call | |
| `gen_ai.usage.input_tokens`, `.output_tokens`, `.cache_read.input_tokens`, `.cache_creation.input_tokens`, `.reasoning.output_tokens` | model call | |
| `gen_ai.retries`, event `gen_ai.retry_wait` (`attempt`, `http.response.status_code`, `reason`, `delay_ms`), event `gen_ai.first_token` | model call | retries; one event per backoff; time to first token |
| `gen_ai.agent.name`, `gen_ai.agent.id`, `gen_ai.conversation.id` | agent turn (name and conversation flow down) | |
| `gen_ai.tool.name`, `gen_ai.tool.call.id`, `gen_ai.tool.type`, `forge.ai.tool.location` | tool call | location: `local`, `daemon`, `remote` |
| `forge.ai.workflow.name`, `forge.ai.run.id`, `forge.ai.root_run_id` | every span of a run | |
| `forge.ai.workflow.ref`, `forge.ai.workflow.trigger`, `forge.ai.parent_run_id` | workflow segment | |
| `forge.ai.node.id` (flows down), `forge.ai.node.type`, `forge.ai.node.iteration` | node | |
| `forge.ai.cost.usd` | model call | the REPORTED cost, never an estimate |
| `forge.change.key`, `forge.change.variant`, `forge.change.run` | every span under a Forge Change (a prompt shipped as a change), via the scope: `ChangeAttrs` | which prompt variant served the call (`observability/changes`) |
| `user.id`, `org.id` | any | opaque ids, the keys product analytics uses |
| `error.type` | any failed or cancelled span | `canceled` is not a failure |

The `forge.ai.*` names cover what the conventions do not name yet. When OTel
standardises one, forge emits both and reads both.

## Emitting it from Go

```go
import "github.com/reliant-labs/forge/pkg/observe/genai"

ctx = genai.WithScope(ctx, attribute.String(genai.AttrUserID, uid), attribute.String(genai.AttrOrgID, org))
ctx, wf := genai.StartWorkflow(ctx, genai.Workflow{Name: "triage", RunID: runID, Trigger: "schedule"})
defer func() { genai.End(wf, err) }()
ctx, node := genai.StartNode(ctx, genai.Node{ID: "classify"})
ctx, turn := genai.StartAgent(ctx, genai.Agent{Name: "triager", ConversationID: chatID})
client := anthropic.NewClient(option.WithoutOpenTelemetry()) // one span per call
ctx, span := genai.StartChat(ctx, genai.Chat{Provider: "anthropic", Model: model})
msg, err := client.Messages.New(ctx, params)
// SetResponse(span, Response{Model, ID, FinishReasons, Usage, CostUSD}), then
genai.End(span, err)
```

Each `Start*` puts what it names in the context, so the chat span three levels
down carries the workflow, run, node and agent without a join. Only what you
need: an app that calls a model once needs `StartChat` alone. The package doc
has the exact anthropic-go and openai-go usage mappings (Anthropic's
`input_tokens` excludes cache reads; add them). `genai.End` records a
cancellation as `error.type=canceled` with no error status.

**One span per call.** Anthropic's SDKs write a chat span of their own since
October 2026 (Go 1.81.0, Python 1.14.0, TypeScript 0.134.0). Beside yours, each
call, its tokens and its estimated cost count twice. Turn it off on the client:
`option.WithoutOpenTelemetry()` in Go, `open_telemetry=False` in Python,
`openTelemetry: false` in TypeScript, or `ANTHROPIC_OPEN_TELEMETRY=false` for
all three. The client then also stops sending trace headers. Leave it on where
you open no chat span yourself.

## One trace's steps

`reliant forge obs trace <trace-id> <env> --transcript` prints a trace's GenAI
steps as the console's GenAI lens shows them: workflow → node → agent → model
call / tool call, each with model, provider, tokens, reported cost, latency, time
to first token, retries and `error.type`, and the trace's totals; `--json` adds
the same as `transcript{}`. Metadata only, under the rules above, unless the
env captures content: on a hosted env a caller holding the env's
`obs:content:read` grant also gets each step's captured messages (`--json`:
`transcript.steps[].messages[]` `{kind, role, index, body, truncated}`; text:
indented under the step). Every content read is audited. `transcript.content`
says which case you got: `captured`, `not_captured` (nothing stored for this
trace, and always locally), `capture_off` (the env does not capture),
`no_permission` (ask an org admin for the env's `obs:content:read` grant) or
`unavailable` (the control plane could not serve the read). Content never fails
the command: the metadata transcript is printed in every case.

## Emitting it from Python and TypeScript

The same helpers, name for name and attribute for attribute, on upstream
OpenTelemetry; all three replay one set of golden vectors
(`pkg/observe/genai/testdata/sdk_vectors.json`), so they cannot drift.

- **Python:** the `reliant-forge` package (forge's `sdk/python`, 0.x; not on
  PyPI yet: install it from `sdk/python` in a clone of the forge repository), module
  `reliant_forge.genai`: `start_workflow`, `start_node`, `start_agent`,
  `start_chat`, `start_tool` as context managers and decorators, `set_response`,
  `first_token`, `retry_wait`, `scoped`. `genai.configure()` builds a tracer
  provider from the `OTEL_*` variables `reliant forge obs init` prints, with
  `KeepSampler`; under `opentelemetry-instrument`, `OTEL_TRACES_SAMPLER=forge_genai_keep`.
- **TypeScript (Node, edge):** `@reliantlabs/forge-web-runtime/genai`:
  `startChat(...)` returns `{ ctx, span }`, `inSpan(started, fn)` runs `fn` in it
  and ends the span; wrap the NodeSDK's sampler in `keepSampler(base)`.

## In release health

`reliant forge obs check <env>` judges each service's GenAI spans, what its
model calls cost, and the env's scores across a promotion (no content), with
findings that **warn** unless the env's `release_health.fail_on` lists them:

| Finding | Fires when |
|---|---|
| `ai_error_rate` | the share of failed model and tool calls rose by more than `ai_max_error_rate_increase` (0.05), with at least `ai_min_errors` (5) failures after; `error.type=canceled` is no failure |
| `ai_latency` | the model calls' p95 grew by more than `ai_max_p95_ratio` (1.5) |
| `ai_tool_errors` | one tool's error rate rose by more than `ai_tool_max_error_rate_increase` (0.1); names the tool |
| `ai_cost` | model-call cost per trace grew by more than `ai_max_cost_ratio` (1.5): the reported `forge.ai.cost.usd`, else the `pkg/llmprice` list price |
| `ai_score` | a score's mean fell by more than `ai_max_score_drop` (0.1) of it, or a boolean score's pass rate by ten points; names the score |
| `ai_feedback` | the `ai_feedback` thumbs-up rate fell by more than `ai_max_feedback_drop` (0.1) |

A service or tool needs `ai_min_calls` (50) calls in both windows; a thinner
one is listed under `not_evaluated` with the `ai:` prefix. A thin service, or
AI calls that could not be read, keeps the release from passing
(INCONCLUSIVE, `reason_code` `ai_not_evaluated`); a thin tool (its calls still
count in its service's error rate) and a service that made no AI call at all
are listed only. On a hosted env the
after window counts only the judged release's own `service.version`.

`ai_cost` skips a window where over a tenth of the model calls have neither a
reported cost nor a list price (the entry names the models: add a price
override). A score needs `ai_min_scores` (30) samples in both windows; scores
are read from Reliant Cloud's scores table (a local stack has none), per env,
not per version. These three change no verdict until `fail_on` names them:
until then their `not_evaluated` entries (`ai:`, `ai scores:`) end
"warn-only"; once named, a thin or unread one holds a pass INCONCLUSIVE.

The thresholds are `--threshold` overrides (`--threshold ai_min_calls=20`); the
JSON's `ai` array holds each service's figures (`cost` per window) and
`ai_scores` each score's.

## Default alerts

Every project with services gets four warning alerts on its GenAI spans
(`observability/alerts` has how to tune or disable a default):

| id | alert | fires when (default) |
|---|---|---|
| `ai-error-rate` | `AIErrorRateHigh` (10m) | over 10% of a service's model and tool calls fail over 15m, at least 50; cancellations excluded |
| `ai-tool-errors` | `AIToolErrorRateHigh` (10m) | one tool fails over 25% of its calls over 30m, at least 20; label `tool` |
| `ai-latency` | `AILatencyRegressed` (10m) | model-call p95 over 15m is over 2x its p95 of the 2h before, at least 50 calls in each |
| `ai-cost-spike` | `AICostSpike` (every 15m) | the last hour's input and output tokens are over 3x the hourly mean of the day before, at least 200,000 |

They read spans, never sampled (below); an app that calls no model costs the
rules nothing. Cost is counted in tokens: a rule also runs locally, with no
price table, so a move to a dearer model at the same tokens does not fire it.

## Spans from other SDKs (OpenInference, OpenLLMetry)

An app instrumented with OpenInference (Arize/Phoenix) or OpenLLMetry
(Traceloop), or one still on the GenAI names OTel renamed (`gen_ai.system`,
`gen_ai.usage.prompt_tokens`), needs no change: point its OTLP exporter at the
env (`reliant forge obs init <env>`). Reliant Cloud's gateway normalises at
ingest from one forge table, `pkg/observe/genai/conventions`: it ADDS the
canonical keys above where a span lacks them (`openinference.span.kind=LLM` →
`gen_ai.operation.name=chat`, `llm.token_count.prompt` →
`gen_ai.usage.input_tokens`, `session.id` → `gen_ai.conversation.id`, ...),
never overwrites or deletes, and stamps `forge.ai.convention` (`genai`,
`openinference`, `openllmetry`) so you can see where a span came from. The
original attributes stay queryable. An OpenLLMetry workflow's run is its trace
(`forge.ai.run.id` = the trace id). The rules, the names forge marks
unverified and the golden vectors are in the package
(`reliant forge project libraries observe/genai/conventions`). Message content
is never mapped: it is opt-in, per env (see "Content capture"). Moving from Langfuse, Helicone, OpenLLMetry or
OpenInference, step by step: `observability/llm-migration`.

## Never sampled

Token totals are sums over spans, so a sampled-away call is a missing cost.
`observe.Setup` wraps the trace sampler (still read from `OTEL_TRACES_SAMPLER`)
in `genai.KeepSampler`, which keeps every span that starts with
`gen_ai.operation.name` or a `forge.ai.*` attribute; every `Start*` sets them at
start. A process that builds its own tracer provider wraps its sampler itself:
`sdktrace.WithSampler(genai.KeepSampler(base))`. A gateway that tail-samples
must keep them too (the hosted platform's gateway policy).

## Content capture (opt-in, off by default)

Prompts, system instructions, completions and tool arguments and results are
CONTENT. forge's helpers never record it, and an env captures none unless it
declares so:

```kcl
observability = forge.Observability {
    genai_content = forge.GenAIContent {
        messages = "on"            # prompts, system instructions, completions
        tool_io = "off"            # tool arguments and results: a separate switch
        sample = 0.25              # (0, 1]: share of traces kept, by trace id (an errored span always)
        max_attribute_bytes = 65536
        retention_days = 14        # 1..400, at most the env's traces retention
        redact = ['(?i)ssn:\s*\d{3}-\d{2}-\d{4}']   # RE2, each match becomes [REDACTED]
    }
}
```

An env document says the same under `observability.genai_content`; for a monitoring-only env, `forge obs init` declares it to the control plane (re-run it after a change; a deployed env takes its declaration from its deploy).

- **Off by default, enforced at the gateway.** The hosted gateway deletes every
  content attribute (the table is `conventions.ContentKeys`, in KCL
  `forge.GENAI_CONTENT_*`) before storage unless the env's switch for its
  category is on. On a tool span (`execute_tool`) every content key counts as
  tool I/O. Any doubt (no fresh policy, an unknown env, an older control
  plane) means stripped.
- **The org's kill switch** turns capture off for every env at once,
  whatever they declare.
- **Redaction, then truncation.** Kept bodies go through the platform's secret
  patterns and your `redact` list, then are cut at `max_attribute_bytes`.
- **Its own store.** Kept content leaves the span for the env's GenAI content
  store with `retention_days`; the span keeps `forge.ai.content.captured` and
  `forge.ai.content.truncated` only. The trace tables never hold content.
- **Reading needs `obs:content:read`**, granted per env and not implied by
  `obs:read`; every read is audited, and an agent reads content only with a
  person's grant.

Capture is live only where the control plane enforces it; where it does not
yet, content is stripped (or, on a control plane that predates the gateway's
content step, stored like any attribute), so until your control plane
supports it keep content off at the SDK (`observability/llm-migration`,
"Keep content off").

## Online evaluators (LLM-as-judge)

Declare evaluators in `evals.yaml` at the project root; forge ships them in
every env's release shape (`evaluators`, bundle feature `shape-evaluators`):

```yaml
version: 1
evaluators:
  helpfulness:
    description: Is the reply helpful to a support customer?
    score: { name: helpfulness, type: numeric } # numeric (0..1) | boolean | categorical (+ categories)
    filter: { operation: chat, workflow: support } # optional: operation (default chat), workflow, agent, model
    judge:
      model: claude-haiku-4-5 # routed by the Reliant LLM gateway
      rubric: evals/rubrics/helpfulness.md # at most 16 KiB; its text ships in the shape
    sample_rate: 0.05 # the default the control plane starts from
```

The declaration is reviewed like code: its `version` (a sha256 over it and the
rubric) is on every score it writes. Whether it RUNS, its live sample rate and
its monthly judge budget are control-plane state, **off until a person turns it
on**; the judge calls bill the org's LLM wallet at the gateway's passthrough
price. A judge writes `llm_judge` scores into the same scores table as feedback
and the API, so they show in the lens and in `ai_score` release health. Code
evaluators stay in your code: write scores with `genai.RecordScore` or
`ScoresService.CreateScore`.

## Offline evals

`forge evals run / check / record` judge a release or a Change variant (a
prompt) on a versioned dataset against a baseline, per item, and the verdict's
`eval:<suite>` gate is shown on every promotion plan, blocking only where an
env names it in `required_gates`: load `observability/ai/evals`.

## Not yet

- Estimated cost is on the AI cost dashboard only (`ai-cost`), which the
  platform serves where your tenant has the price table: a call with no
  reported cost is priced at LiteLLM's list rates (`pkg/llmprice`, the rates
  the Reliant LLM gateway bills with; base per-token rates, no tiers), labelled
  estimated. A model the table does not know has no cost, never $0. The other
  hub dashboards show the reported cost only.
- Indexed message lists (`llm.input_messages.<i>.*`) are captured key by key,
  not reassembled into one conversation.
- No run explorer page yet; a trace id in Failed runs opens the trace.
