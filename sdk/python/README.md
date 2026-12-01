# reliant-forge

forge's Python SDK. Today it holds one module, `reliant_forge.genai`: OpenTelemetry
span helpers that give an app's model calls, agent turns, tool calls and workflow runs
the shape of the [OpenTelemetry GenAI semantic conventions](https://opentelemetry.io/docs/specs/semconv/gen-ai/),
so forge's built-in AI dashboards (tokens, cost, latency, errors by model, agent,
tool and workflow) draw them with nothing else to configure. The ML track's training
callbacks join the same package as a module of their own.

It is the twin of forge's Go package `pkg/observe/genai` and of the TypeScript
subpath `@reliantlabs/forge-web-runtime/genai`: the same helpers, name for name, and
the same attributes (`gen_ai.*`, `forge.ai.*`). All three replay one set of golden
vectors (`pkg/observe/genai/testdata/sdk_vectors.json`) in their tests, so they
cannot drift.

The helpers are a thin layer over upstream OpenTelemetry, never a tracing library of
their own: every span goes to the global tracer provider. No helper records a prompt
or a completion: spans carry metadata only (models, tokens, timings, tool names,
errors).

Status: 0.x, until a design partner confirms the API. Not yet published to PyPI;
install from this directory (`pip install ./sdk/python`).

## Export

`forge obs init` prints the standard OpenTelemetry variables
(`OTEL_EXPORTER_OTLP_ENDPOINT`, `OTEL_EXPORTER_OTLP_HEADERS`,
`OTEL_EXPORTER_OTLP_PROTOCOL=http/protobuf`, `OTEL_SERVICE_NAME`,
`OTEL_RESOURCE_ATTRIBUTES`). Export them, then either:

```python
from reliant_forge import genai

genai.configure()  # needs the otlp extra: pip install 'reliant-forge[otlp]'
```

which builds a tracer provider from those variables with `KeepSampler`, or keep the
provider you already have and wrap its sampler:

```python
TracerProvider(sampler=genai.KeepSampler(ParentBased(TraceIdRatioBased(0.1))))
```

Under the `opentelemetry-instrument` agent, `OTEL_TRACES_SAMPLER=forge_genai_keep`
selects it (`OTEL_TRACES_SAMPLER_ARG` is the ratio for every other span).

`KeepSampler` keeps every AI span whatever the base sampler decides: they are few,
and every token total is a sum over them.

## Spans

```text
invoke_workflow <workflow>    start_workflow   one segment of a run
  workflow.node <node>        start_node
    invoke_agent <agent>      start_agent      one agent turn
      chat <model>            start_chat       one model call
      execute_tool <tool>     start_tool       one tool call
```

Every level is optional. Each helper is a context manager (`with` and `async with`)
and a decorator. Leaving the block ends the span with its outcome: an exception is a
failed call, a cancellation is not.

```python
from reliant_forge import genai

with genai.scoped({genai.ATTR_USER_ID: user.id}):
    with genai.start_agent(name="triager", conversation_id=chat_id):
        with genai.start_chat(provider="openai", model="gpt-5") as span:
            resp = client.chat.completions.create(model="gpt-5", messages=messages)
            genai.set_response(span, genai.Response(
                model=resp.model,
                id=resp.id,
                finish_reasons=[c.finish_reason for c in resp.choices],
                usage=genai.Usage(
                    input_tokens=resp.usage.prompt_tokens,
                    output_tokens=resp.usage.completion_tokens,
                ),
            ))

@genai.start_tool(name="grep", type="function")
def grep(pattern: str) -> list[str]:
    ...
```

For a streamed response call `genai.first_token(span)` when the first chunk arrives,
and `genai.retry_wait(span, genai.Retry(attempt=1, status_code=429, delay_ms=500))`
before each retry. `Response.cost_usd` is a cost the provider or gateway reported,
never an estimate.

## Develop

```sh
python3 -m venv .venv && .venv/bin/pip install -e '.[test]' && .venv/bin/pytest
```

`scripts/ci-python-sdk-test.sh` at the repository root does the same in CI.
