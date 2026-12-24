---
name: observability/llm-migration
description: Move LLM and agent observability to forge from Langfuse, Helicone, OpenLLMetry/Traceloop or OpenInference/Phoenix — forge obs init and the OTLP endpoint and token, per-source setup, what the ingest conventions table adds (OpenInference, OpenLLMetry, renamed gen_ai names), how to check normalisation is live on your env, what the AI hub, the estimated-cost dashboard and release-health AI findings show, dual-running beside the old tool, pointing the Langfuse SDK at forge (LANGFUSE_BASE_URL, the ingest token as the secret key, Basic auth on /api/public/otel/v1/traces), opt-in content capture, and what is not built yet (the Vercel ai.* mapping, Langfuse prompt management, the playground and Langfuse's REST API).
applies: any
---

# Moving LLM observability to forge

A team that already traces its agents with Langfuse, OpenLLMetry (Traceloop) or OpenInference (Phoenix) does not rewrite anything to try forge. Those tools emit OpenTelemetry spans, forge's ingest is an OTLP endpoint, and the move is an endpoint, a token and a header. What forge adds beside the traces is the part the tracing tools do not own: the release that caused a regression, estimated cost per model, and a before/after verdict on every deploy. Sign-in is required; there is no anonymous path.

Helicone is a different shape: a proxy you point your SDK's base URL at, not a span exporter. Teams leaving it (it is in maintenance mode) swap the proxy for instrumentation, which is the same step as the OpenInference and OpenLLMetry rows below.

## What works today, and what does not

Read this before promising a migration to anyone. It separates what ships in forge from what the hosted platform has switched on, because the second can lag the first.

| Piece | State |
|---|---|
| `forge obs init`, the OTLP edge, ingest tokens, any language | Works. |
| AI hub dashboards (runs, calls, tokens, errors, tools by model, provider, workflow, user) | Works, from spans that carry the `gen_ai.*` names (`observability/ai`). |
| The conventions table (OpenInference, OpenLLMetry, Langfuse's `langfuse.*` span attributes, renamed `gen_ai.*` names onto the canonical keys) | Built and tested in forge (`pkg/observe/genai/conventions`). Whether your env's gateway applies it yet is something you **check**, below: until `forge.ai.convention` shows on your spans, your original attributes are all there is. |
| Estimated cost (the AI cost dashboard, priced from LiteLLM's table) | The table is built (`pkg/llmprice`). The dashboard is served only where your tenant has the price table loaded; where it does not, only reported cost shows. |
| Release-health AI findings in `forge obs check` | Works, warn-only. |
| Langfuse's OTLP path (`LANGFUSE_BASE_URL` pointed at forge) | The hosted edge serves `https://otlp.reliantapi.com/api/public/otel/v1/traces` with Basic auth, the ingest token as the secret key (Step 2). A `404` from that URL means the edge in front of your env is not updated yet: dual-run (below) until it answers. |
| Vercel AI SDK `ai.*` attribute mapping | **Not built.** The table has no `ai.*` rule: those spans show only for the `gen_ai.*` attributes they also carry. |
| Prompt and completion content | **Opt-in per env, off by default** (`forge.GenAIContent`; `observability/ai`, "Content capture"). |
| Scores, LLM-as-judge evaluators, offline datasets | Built, with different APIs from Langfuse's ("What has no equivalent yet"). |
| Prompt management, the playground | **Not built.** |

## Step 1: register the env and mint a token

```bash
forge login
forge obs init prod            # prints the OTEL_* variables and a token, once
forge obs init prod --json     # the same as a forge.obs.init/v1 document
```

It works in any repo and needs no forge.yaml: it writes `deploy/envs/prod.yaml` (commit it), asking first in a directory with no forge files (`--write-config` skips the question, `--no-write --project <name>` writes nothing). Set what it prints in the app's environment: `OTEL_EXPORTER_OTLP_ENDPOINT` (`https://otlp.reliantapi.com`), `OTEL_EXPORTER_OTLP_HEADERS` (`authorization=Bearer <token>`, a secret: store it in your secret manager, never the repo), `OTEL_EXPORTER_OTLP_PROTOCOL=http/protobuf`, and one `OTEL_SERVICE_NAME` per deployable. In `OTEL_RESOURCE_ATTRIBUTES` set `deployment.environment.name=<env>` (the env name you gave `init`) and `service.version=<git sha or tag>`: release health keys on `service.version`, and `langfuse.release` or `release` tags are not read. Tokens expire in 90 days at most; `forge obs tokens rotate <id> --grace 24h` rolls one without a gap. The per-language setup is `observability/monitoring-only`; this guide covers only what is specific to LLM tools.

## Step 2: change the exporter, by what you use today

**OpenInference (Phoenix, Arize).** Your instrumentors already write OpenTelemetry spans; only the exporter changes. Build the provider with the standard OTLP/HTTP exporter, which reads the variables above:

```python
from opentelemetry.sdk.resources import Resource
from opentelemetry.sdk.trace import TracerProvider
from opentelemetry.sdk.trace.export import BatchSpanProcessor
from opentelemetry.exporter.otlp.proto.http.trace_exporter import OTLPSpanExporter
from openinference.instrumentation.openai import OpenAIInstrumentor

provider = TracerProvider(resource=Resource.create())   # reads OTEL_SERVICE_NAME and OTEL_RESOURCE_ATTRIBUTES
provider.add_span_processor(BatchSpanProcessor(OTLPSpanExporter()))
OpenAIInstrumentor().instrument(tracer_provider=provider)
```

Drop the Phoenix `register(...)` call and its endpoint variable. Set `OPENINFERENCE_HIDE_INPUTS=true` and `OPENINFERENCE_HIDE_OUTPUTS=true` (see "Keep content off").

**OpenLLMetry (Traceloop).** `Traceloop.init` posts to `<api_endpoint>/v1/traces` over HTTP when the endpoint starts with `http`, with the headers you give it:

```python
Traceloop.init(app_name="checkout-agent", api_endpoint="https://otlp.reliantapi.com",
               headers={"Authorization": f"Bearer {os.environ['FORGE_OTLP_TOKEN']}"})
```

`TRACELOOP_BASE_URL` and `TRACELOOP_HEADERS` do the same from the environment. Traceloop also ships its metrics to that endpoint with the same headers. Set `TRACELOOP_TRACE_CONTENT=false` (it defaults to true).

**Langfuse SDK (v4 and later; Python v5, JS v6).** The SDK is OpenTelemetry under a thin layer and exports through its own span processor, always to `<LANGFUSE_BASE_URL>/api/public/otel/v1/traces` with HTTP Basic auth, `base64(<public key>:<secret key>)`. forge's edge serves that path as an alias of its own traces endpoint, so the switch is three variables and no code:

```bash
LANGFUSE_BASE_URL=https://otlp.reliantapi.com
LANGFUSE_SECRET_KEY=<the forge obs init token>   # the ingest token: a secret, store it as one
LANGFUSE_PUBLIC_KEY=prod                         # not read: any value, the env name by convention
```

The credential is `Authorization: Basic base64(<anything>:<ingest token>)`: the edge ignores the user name and verifies the password exactly as it verifies `Bearer <ingest token>` on `/v1/traces`, so the token decides the org and env (`langfuse.environment` and `langfuse.release` stay on the spans as attributes; set `service.version` for release health, Step 1). A wrong or missing token is a `401`, as it is with a bearer token. Basic auth works on that one path only: an exporter that sends to `/v1/traces` sends `authorization=Bearer <token>`. The `x-langfuse-ingestion-version` header is accepted and ignored. Anything that exports OTLP to Langfuse's path can use the same pair, for example a plain OpenTelemetry exporter:

```bash
OTEL_EXPORTER_OTLP_TRACES_ENDPOINT=https://otlp.reliantapi.com/api/public/otel/v1/traces
OTEL_EXPORTER_OTLP_TRACES_HEADERS="Authorization=Basic $(printf 'prod:%s' "$FORGE_OTLP_TOKEN" | base64 -w0)"
```

What carries over is the tracing. Traces only (Langfuse's endpoint takes no metrics or logs either), OTLP/HTTP with protobuf or JSON. The SDK's other calls are to Langfuse's REST API, which forge does not emulate: `get_prompt()`, `create_score()`, dataset calls and media uploads fail against forge, so a team that uses them keeps a Langfuse project for them and dual-runs (below). Spans Langfuse creates keep every `langfuse.*` attribute as sent. Where the gateway in front of your env applies the conventions table (v1.34.0 and later; "Check that it landed" shows a `langfuse` row once it does) they are mapped onto the `gen_ai.*` keys and show in the AI hub; until then they appear as traces but not in the hub; spans from an OpenInference, OpenLLMetry or GenAI instrumentor on the same provider carry the conventions below and do show. By default the SDK exports only Langfuse's own spans and known LLM instrumentation scopes (its default span filter), not your HTTP or database spans; pass `should_export_span=lambda span: True` (JS: `shouldExportSpan: () => true`) to send forge the whole trace. Turn off input and output capture: `LANGFUSE_OBSERVE_DECORATOR_IO_CAPTURE_ENABLED=false`, or `capture_input=False, capture_output=False` on `@observe` (see "Keep content off").

To dual-run without switching, leave Langfuse as it is and add a second span processor to the same provider: the SDK uses the already-registered global provider when there is one, so register yours first, then create `Langfuse()`; both receive every span.

**Helicone.** Remove the proxy base URL and `Helicone-*` headers from the client, then instrument the client with an OpenInference or OpenLLMetry instrumentor as above. A property you sent as `Helicone-Property-*` becomes a span attribute you set yourself, and the user and session ids become `user.id` and `session.id` (OpenInference's `using_user` and `using_session`). forge is not a proxy; for hosted apps the Reliant LLM gateway is the keyless route (`llm`, `deploy/llm`), and it is not a Helicone-compatible API.

**Vercel AI SDK.** Its `ai.*` span attributes are not mapped yet. Spans that also carry `gen_ai.*` show as they are.

## What normalises at ingest

One table in forge, `pkg/observe/genai/conventions` (`forge project libraries observe/genai/conventions`), compiled to OTTL for the collector. It is **additive**: it sets a canonical key only when the span lacks it, never overwrites or deletes, so your own queries over the original names keep working, and it stamps `forge.ai.convention` (`genai`, `openinference` or `openllmetry`) on each span it recognises. The rows below are single-attribute copies; a test in forge holds each against the table.

| From | Becomes |
|---|---|
| `llm.model_name` | `gen_ai.request.model` |
| `llm.response.model_name` | `gen_ai.response.model` |
| `llm.token_count.prompt` | `gen_ai.usage.input_tokens` |
| `llm.token_count.completion` | `gen_ai.usage.output_tokens` |
| `llm.token_count.prompt_details.cache_read` | `gen_ai.usage.cache_read.input_tokens` |
| `llm.cost.total` | `forge.ai.cost.usd` |
| `session.id` | `gen_ai.conversation.id` |
| `agent.name` | `gen_ai.agent.name` |
| `tool.name` | `gen_ai.tool.name` |
| `graph.node.id` | `forge.ai.node.id` |
| `traceloop.workflow.name` | `forge.ai.workflow.name` |
| `gen_ai.usage.prompt_tokens` | `gen_ai.usage.input_tokens` |
| `gen_ai.usage.completion_tokens` | `gen_ai.usage.output_tokens` |
| `gen_ai.system` | `gen_ai.provider.name` |

Some mappings are conditional, so they are prose. Langfuse's rows read only a span the Langfuse SDK started (it carries `langfuse.observation.type`): `langfuse.observation.type` becomes `gen_ai.operation.name` (`generation` is `chat`, `embedding` is `embeddings`, `agent` is `invoke_agent`, `tool` is `execute_tool`; `span`, `chain` and the other kinds stay as they are); `langfuse.observation.model.name` becomes `gen_ai.request.model`; the JSON in `langfuse.observation.usage_details` becomes the input, output, cache and reasoning token keys when its keys are the ones the table knows, and `langfuse.observation.cost_details` `total` becomes `forge.ai.cost.usd`; `langfuse.trace.name` becomes `forge.ai.workflow.name`, and the session and user ids (`session.id`, `langfuse.session.id`, `langfuse.user.id`) become `gen_ai.conversation.id` and `user.id`. Prompt links, `langfuse.release` and `langfuse.environment` stay unmapped. `openinference.span.kind` becomes `gen_ai.operation.name`: `LLM` is `chat`, `EMBEDDING` is `embeddings`, `AGENT` is `invoke_agent`, `TOOL` is `execute_tool`; `CHAIN`, `RETRIEVER` and the other kinds have no GenAI operation and stay as they are. Traceloop's `llm.request.type` and `traceloop.span.kind` map the same way (`workflow`, `agent`, `tool`). An OpenLLMetry workflow's run id is its trace id. Generic keys (`session.id`, `agent.name`) are read only on a span already identified as that convention, so a browser span's `session.id` never becomes a conversation. A few OpenLLMetry association-property names are marked unverified in the table's source; read its notes before depending on them.

Because it makes a span an AI span (`gen_ai.operation.name`), normalisation also keeps your LLM traces out of sampling: the gateway never drops them.

## Check that it landed

Send some traffic, then ask your env which conventions arrived and whether the table ran:

```bash
forge obs status prod          # is anything arriving
forge obs query prod --since 1h --sql-file - <<'SQL'
SELECT if(SpanAttributes['forge.ai.convention'] = '', '(not normalised)', SpanAttributes['forge.ai.convention']) AS convention,
       count() AS spans
FROM otel_traces
WHERE Timestamp >= {from:DateTime64(9)} AND Timestamp < {to:DateTime64(9)}
  AND (SpanAttributes['gen_ai.operation.name'] != '' OR SpanAttributes['openinference.span.kind'] != ''
       OR SpanAttributes['traceloop.span.kind'] != '' OR SpanAttributes['langfuse.observation.type'] != '')
GROUP BY convention ORDER BY spans DESC
SQL
```

A row named `openinference`, `openllmetry`, `langfuse` or `genai` means the gateway normalised those spans. If every row is `(not normalised)`, the table is not applied on your env yet: your spans arrive intact, and the hub shows those that already carry `gen_ai.*`. That is a platform rollout, not something wrong with your setup, so do not rename attributes in your code to work around it.

## What you see

The **AI** group of the console's dashboards fills in: AI overview, by workflow, models and providers, by user, errors and retries, tools (`observability/ai` has what each answers). Token totals and call counts appear as soon as spans carry usage. **Cost** is the cost your instrumentation reported (OpenInference's `llm.cost.total` becomes `forge.ai.cost.usd`) and otherwise an estimate: the AI cost dashboard prices a call from its token counts at LiteLLM's list rates (`pkg/llmprice`, the rates Reliant's own gateway bills with), labelled estimated. It applies base per-token rates with no tiers, a model it does not know has no cost rather than $0, and a call with no token counts is not priced (there is no tokenizer), so a Langfuse total computed from its own tokenizer can differ. It is not an invoice.

For release health, `forge obs check prod --wait --json` judges each service's model and tool calls across a deploy with findings that warn unless `release_health.fail_on` names them: `ai_error_rate`, `ai_latency` (model-call p95), `ai_tool_errors` and `ai_cost` (cost per trace, reported or estimated as above), plus `ai_score` and `ai_feedback` from the env's scores. A service needs 50 calls in each window (`--threshold ai_min_calls=20` lowers it), and the after window counts only the judged `service.version`, which is why setting it matters. No content goes into the verdict.

## Dual-run: compare before you switch

An OpenTelemetry Collector in front of both backends sends every span to both, so the team compares without a cutover. This works for any instrumentation that exports plain OTLP (OpenInference, OpenLLMetry, GenAI instrumentors), not for the Langfuse SDK's own processor, which has its own dual-run (above).

```yaml
exporters:
  otlphttp/forge:
    endpoint: https://otlp.reliantapi.com
    headers: {authorization: "Bearer ${env:FORGE_OTLP_TOKEN}"}
  otlphttp/langfuse:
    endpoint: https://cloud.langfuse.com/api/public/otel   # your Langfuse base URL + /api/public/otel
    headers:
      Authorization: "Basic ${env:LANGFUSE_BASIC_AUTH}"      # base64 of public:secret
      x-langfuse-ingestion-version: "4"
service:
  pipelines:
    traces: {receivers: [otlp], exporters: [otlphttp/forge, otlphttp/langfuse]}
```

Point the app at the collector with `OTEL_EXPORTER_OTLP_ENDPOINT=http://<collector>:4318`. Then compare the same hour in both: call counts, input and output token sums by model, and error counts. Differences in cost are expected (above); differences in call or token counts are a mapping gap worth reporting. Retire the second exporter when the team trusts the first. Importing history from Langfuse is not supported.

## Keep content off

Content capture is opt-in per env and off by default (`forge.Observability.genai_content`, see `observability/ai`, "Content capture"): the hosted gateway strips content an env did not opt in to, and keeps what it did in a separate store, redacted, readable only with `obs:content:read`. Until your env declares capture AND its control plane enforces it, do not send content. OpenInference, OpenLLMetry and the Langfuse SDK put message text on span attributes by default, which is why Step 2 sets `OPENINFERENCE_HIDE_INPUTS`, `OPENINFERENCE_HIDE_OUTPUTS` and `TRACELOOP_TRACE_CONTENT=false`. Turn them off at the source; the message-list attributes (`llm.input_messages.*`, `gen_ai.prompt.*`) are never mapped onto canonical keys.

## What has no equivalent yet

Prompt management (`get_prompt()`) and the playground are not in forge, and forge will not emulate Langfuse's REST API: the plan maps `get_prompt` to a Change, which does not ship today. The rest has a forge counterpart with its own API, not a drop-in one:

- **Scores and user feedback**: write a score with `genai.RecordScore` (forge), the control plane's `ScoresService.CreateScore`, or the `gen_ai.evaluation.result` event any SDK can emit; end-user feedback is the `ai_feedback` product event. Scores feed `ai_score` and `ai_feedback` release health (`observability/ai`).
- **LLM-as-judge evaluators**: declared in `evals.yaml`, off until a person turns them on in the control plane (`observability/ai`, "Online evaluators").
- **Datasets and experiments**: a versioned JSONL file with `forge evals dataset`, judged by `forge evals run` (`observability/ai/evals`). Not Langfuse's dataset API, and no history import.
- **Annotation queues**: the control plane's `ScoresService` has review queues whose reviewer decisions write human scores, and the console has a review pane; forge itself has no CLI or SDK for them, and they are not a Langfuse queue API.

A team that depends on prompt management or the playground keeps Langfuse for them during the dual-run, and adds forge for the deploy, cost and alert view.

## Related

`observability/ai` (the hub, the attribute contract, emitting spans from Go), `observability/monitoring-only` (per-language setup, tokens, receivers), `observability/check` (release health), `llm` (calling a model from a forge app), `adopt` (every way into forge for an existing repo).
