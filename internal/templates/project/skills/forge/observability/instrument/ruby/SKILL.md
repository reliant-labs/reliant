---
name: observability/instrument/ruby
description: Instrument a Ruby app (Rails, Sinatra, Rack, Sidekiq) for `forge obs` — opentelemetry-sdk + opentelemetry-exporter-otlp + opentelemetry-instrumentation-all in an initializer with the obs init variables, logs over OTLP with opentelemetry-logs-sdk + opentelemetry-exporter-otlp-logs (explicit emission, no Logger bridge), a Rails.error subscriber that writes ERROR records with exception.* and code.function.name, service.version, product events, and verification.
emit: both
applies: any
---

# Ruby and Rails

The contract and the tiers are in `observability/instrument`. Estimate: 20-40
minutes for a Rails app, most of it tier 1.

## Tier 0: traces

```ruby
# Gemfile (pin exact versions in Gemfile.lock like any dependency)
gem "opentelemetry-sdk"
gem "opentelemetry-exporter-otlp"
gem "opentelemetry-instrumentation-all"
```

```ruby
# config/initializers/opentelemetry.rb (Rails), or before the app boots elsewhere
require "opentelemetry/sdk"
require "opentelemetry/exporter/otlp"
require "opentelemetry/instrumentation/all"

OpenTelemetry::SDK.configure do |c|
  c.use_all   # Rack, Rails (Action Pack, Active Record, Active Job), Sidekiq, Net::HTTP, pg, redis, ...
end
```

```bash
OTEL_EXPORTER_OTLP_ENDPOINT=...   OTEL_EXPORTER_OTLP_HEADERS=...   # from forge obs init: the header is a secret
OTEL_EXPORTER_OTLP_PROTOCOL=http/protobuf
OTEL_SERVICE_NAME=storefront
OTEL_RESOURCE_ATTRIBUTES=deployment.environment.name=prod,service.namespace=shop,service.version=$GIT_SHA
```

The Rack and Action Pack instrumentations give one SERVER span per request
named by the route; read them in `forge obs traces <env> --service storefront`.
Give Sidekiq its own `OTEL_SERVICE_NAME` (`storefront-worker`): it is a second
deployable. Under Puma in cluster mode or Unicorn, check that spans arrive with
more than one worker; if they stop, configure the SDK in the server's
after-fork hook instead of the initializer.

## Tier 1: issues

Logs go over OTLP with the logs SDK and **explicit emission only**:

```ruby
gem "opentelemetry-logs-sdk"
gem "opentelemetry-exporter-otlp-logs"
```

```ruby
# the same initializer, before OpenTelemetry::SDK.configure
require "opentelemetry-logs-sdk"
require "opentelemetry/exporter/otlp_logs"
```

With the logs SDK loaded, `OpenTelemetry::SDK.configure` sets up an OTLP logs
exporter from `OTEL_LOGS_EXPORTER` (default `otlp`, over `http/protobuf`).
Do not install or enable `opentelemetry-instrumentation-logger` with this recipe
(it is not part of `opentelemetry-instrumentation-all`). That bridge exports
`Rails.logger` exception output as well as the subscriber below, creating two
issues for one failure. If already installed, remove or disable it before using
`c.use_all`. `Rails.logger` remains local; export desired non-exception logs
explicitly with `on_emit`, as in tier 3 below.

Use Rails' error reporter as the only issue-emission path (Rails 7.1+, which
also receives unhandled request and job exceptions):

```ruby
# config/initializers/error_issues.rb
class ForgeIssueSubscriber
  def initialize
    @logger = OpenTelemetry.logger_provider.logger(name: "rails.error")
  end

  def report(error, handled:, severity:, context:, source: nil)
    frame = error.backtrace_locations&.find { |l| l.path.start_with?(Rails.root.to_s) }
    attributes = {
      "exception.type" => error.class.name,
      "exception.message" => error.message.to_s[0, 1024],
      "exception.stacktrace" => Array(error.backtrace).first(50).join("\n"),
    }
    attributes["code.function.name"] = frame.label if frame
    attributes["error.group"] = context[:error_group] if context[:error_group]
    @logger.on_emit(
      severity_number: severity == :warning ? 13 : 17,
      severity_text: severity == :warning ? "WARN" : "ERROR",
      body: error.class.name,
      attributes: attributes,
    )
  end
end

Rails.application.config.after_initialize do
  Rails.error.subscribe(ForgeIssueSubscriber.new)
end
```

`Rails.error.report(err, context: {error_group: "billing.ledger_drift"})`
pins a caught error's group; `Rails.error.handle { … }` reports and swallows.
The body is the class name on purpose: the message often carries ids, which
would split one bug into many issues. Outside Rails, call the same
`on_emit` from a `rescue` in a Rack middleware or the job's error handler.

Only one log path: if stdout is also collected into the same env, stop it.

## Tier 2: release health

`service.version` from CI in `OTEL_RESOURCE_ATTRIBUTES` (Heroku-style
platforms expose the commit as an env var; Kamal and Capistrano know the SHA
at deploy time). Then `forge obs check <env> --wait`; `forge release record`
after the deploy makes the marker exact (`deploy/record`).

## Tier 3: product events

```ruby
EVENTS = OpenTelemetry.logger_provider.logger(name: "product")
EVENTS.on_emit(
  severity_number: 9, severity_text: "INFO", body: "order placed",
  attributes: { "event.name" => "product.order_placed", "product.items" => order.items.size, "user.id" => current_user.id.to_s },
)
```

## Verify

`observability/instrument`, "Verify". Specifically: raise in one controller
action on purpose; `forge obs issues <env> --service storefront` lists it once,
titled by the exception class, with `code.function.name` naming the action.
