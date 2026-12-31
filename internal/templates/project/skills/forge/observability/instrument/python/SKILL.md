---
name: observability/instrument/python
description: Instrument a Python service (Django, Flask, FastAPI, Celery, a script) for `forge obs` — opentelemetry-distro + opentelemetry-exporter-otlp + opentelemetry-bootstrap, `opentelemetry-instrument` with the obs init variables (the distro defaults to grpc: set http/protobuf), stdlib logging exported through opentelemetry-instrumentation-logging (OTEL_PYTHON_LOG_CODE_ATTRIBUTES=true for code.function.name; logger.exception for exception.*), the removed SDK LoggingHandler, gunicorn/uvicorn workers, service.version, product events, and verification.
emit: both
applies: any
---

# Python

The contract and the tiers are in `observability/instrument`. Python's
zero-code agent covers tiers 0 and 1 with environment variables. Estimate:
15-30 minutes for the first service.

## Tier 0: traces

```bash
pip install opentelemetry-distro opentelemetry-exporter-otlp
opentelemetry-bootstrap -a requirements   # prints the instrumentation packages for what is installed
```

Add what `opentelemetry-bootstrap -a requirements` prints to the requirements
file (or `pyproject.toml`) at exact versions, so the image installs what was
reviewed; `-a install` installs them into the current environment instead.
Then start the app under the agent:

```bash
opentelemetry-instrument gunicorn myapp.wsgi    # or: uvicorn app:app, python manage.py runserver --noreload, celery -A proj worker
```

```bash
OTEL_EXPORTER_OTLP_ENDPOINT=...   OTEL_EXPORTER_OTLP_HEADERS=...   # from forge obs init: the header is a secret
OTEL_EXPORTER_OTLP_PROTOCOL=http/protobuf      # required: opentelemetry-distro defaults to grpc
OTEL_SERVICE_NAME=checkout-api
OTEL_RESOURCE_ATTRIBUTES=deployment.environment.name=prod,service.namespace=shop,service.version=$GIT_SHA
```

The distro defaults the traces, metrics and logs exporters to `otlp`. The
Django, Flask and FastAPI instrumentations name the SERVER span by the route
template (`GET /orders/{order_id}`); check it with `forge obs traces <env>
--service checkout-api`.

**Pre-fork servers.** gunicorn with workers (and uWSGI) fork after the agent
starts, and the exporters' background threads do not survive a fork. If
spans stop arriving with more than one worker, initialise the SDK per worker
in gunicorn's `post_fork` hook instead, as the OpenTelemetry Python
documentation for gunicorn shows; uvicorn without `--workers` is unaffected.

## Tier 1: issues

Standard-library `logging` records are exported over OTLP by
`opentelemetry-instrumentation-logging` (bootstrap includes it; it is on by
default, `OTEL_PYTHON_LOG_AUTO_INSTRUMENTATION=false` turns it off). Add:

```bash
OTEL_PYTHON_LOG_CODE_ATTRIBUTES=true    # code.function.name, code.file.path, code.line.number on every record
OTEL_PYTHON_LOG_HANDLER_LEVEL=info      # least severe level exported (optional)
```

`code.function.name` is the first key of forge's issue grouping, so with it two
failures logged from different functions are two issues. An error record gets
`exception.type`, `exception.message` and `exception.stacktrace` when it carries
`exc_info`:

```python
log = logging.getLogger(__name__)

try:
    charge(order)
except PaymentError:
    log.exception("charge failed", extra={"order_id": order.id})   # template message; ids in extra
    raise

log.error("ledger drift", extra={"error.group": "billing.ledger_drift"})  # pin the group
```

The record's scope is the logger name, and `extra` keys become attributes.
Django and Flask log unhandled view exceptions through `logging` with
`exc_info` (`django.request`, `flask.app`), so they arrive as issues with no
code. Celery task failures are logged by Celery's own logger the same way.

**Older guides set `OTEL_PYTHON_LOGGING_AUTO_INSTRUMENTATION_ENABLED=true`.**
That variable drove the SDK's own `LoggingHandler`, which opentelemetry-sdk
1.46 removed. Unset it; the logging instrumentation above replaces it.

Only one log path: if stdout is also collected into the same env, stop it.

## Tier 2: release health

`service.version` from CI in `OTEL_RESOURCE_ATTRIBUTES`. Then
`forge obs check <env> --wait` judges each new version; `forge release record`
after the deploy job makes the marker exact (`deploy/record`).

## Tier 3: product events

```python
log.info("order placed", extra={
    "event.name": "product.order_placed",
    "product.items": len(order.items),
    "user.id": str(user.id),
})
```

The logger must pass INFO through (`logging.basicConfig(level=logging.INFO)`
or the framework's `LOGGING` setting): a record the stdlib filters out is never
exported.

## Verify

`observability/instrument`, "Verify". Specifically: `forge obs logs <env>
'service:checkout-api' --severity error` shows a deliberate `log.exception`
with `code.function.name` and `exception.type` among its attributes, and
`forge obs issues <env> --service checkout-api` lists it once.
