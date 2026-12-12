---
name: observability/instrument/php
description: Instrument a PHP app (Laravel, Symfony, Slim, plain PHP-FPM) for `forge obs` — the opentelemetry PECL extension + open-telemetry/sdk + open-telemetry/exporter-otlp + a framework auto-instrumentation package with OTEL_PHP_AUTOLOAD_ENABLED and the obs init variables, Monolog records exported through open-telemetry/opentelemetry-logger-monolog (an `exception` in the context becomes exception.*; the handler in `otel` attribute mode so error.group and event.name keep their names), a Laravel custom log channel, service.version, product events, and verification.
emit: both
applies: any
---

# PHP

The contract and the tiers are in `observability/instrument`. PHP's
auto-instrumentation needs a PHP extension, so it is an image change as well
as a Composer change. Estimate: 30-60 minutes for the first service.

## Tier 0: traces

```bash
pecl install opentelemetry        # in the image; then enable it: extension=opentelemetry.so
composer require open-telemetry/sdk open-telemetry/exporter-otlp \
  open-telemetry/opentelemetry-auto-laravel     # or -auto-symfony, -auto-slim, -auto-psr15, ...
```

The OTLP HTTP exporter needs a PSR-18 HTTP client and PSR-7/PSR-17
factories; if the app has none, add one (for example `guzzlehttp/guzzle`),
and `google/protobuf` or the `protobuf` extension for `http/protobuf`.

```bash
OTEL_PHP_AUTOLOAD_ENABLED=true       # the SDK configures itself from the environment
OTEL_TRACES_EXPORTER=otlp
OTEL_METRICS_EXPORTER=none           # PHP-FPM workers are short-lived; skip metrics at first
OTEL_LOGS_EXPORTER=otlp              # tier 1
OTEL_EXPORTER_OTLP_ENDPOINT=...   OTEL_EXPORTER_OTLP_HEADERS=...   # from forge obs init: the header is a secret
OTEL_EXPORTER_OTLP_PROTOCOL=http/protobuf
OTEL_SERVICE_NAME=storefront
OTEL_RESOURCE_ATTRIBUTES=deployment.environment.name=prod,service.namespace=shop,service.version=$GIT_SHA
```

Under PHP-FPM these must reach the worker's environment (`env[...]` in the pool
config, or `clear_env = no`), not only the container's. The framework package
creates one SERVER span per request; check names with
`forge obs traces <env> --service storefront` and expect the route, not the
raw path.

## Tier 1: issues through Monolog

```bash
composer require open-telemetry/opentelemetry-logger-monolog
```

The handler sends each Monolog record to the OpenTelemetry logger provider the
autoloaded SDK configured, with the channel as its scope. A record whose
context has an `exception` key holding a `Throwable` carries
`exception.type`, `exception.message` and `exception.stacktrace`. Build it in `otel` attribute mode: in the default
`psr3` mode the other context keys are exported prefixed
(`context.error.group`), which forge does not read; in `otel` mode
`error.group`, `event.name` and `product.*` arrive under their own names. Keep
context values scalar.

```php
use OpenTelemetry\API\Globals;
use OpenTelemetry\Contrib\Logs\Monolog\Handler;
use OpenTelemetry\Contrib\Logs\Monolog\HandlerConfiguration;
use Psr\Log\LogLevel;

$handler = new Handler(Globals::loggerProvider(), LogLevel::INFO, true, null,
    new HandlerConfiguration(Handler::MODE_OTEL));
$logger = new \Monolog\Logger('app', [$handler]);

$logger->error('charge failed', ['exception' => $e, 'order_id' => $order->id]);
$logger->error('ledger drift', ['error.group' => 'billing.ledger_drift']);   // pin the group
```

**Laravel.** Add a channel built by a small factory and put it in the stack:

```php
// app/Logging/OtelLogger.php
namespace App\Logging;

use Monolog\Logger;
use OpenTelemetry\API\Globals;
use OpenTelemetry\Contrib\Logs\Monolog\Handler;
use OpenTelemetry\Contrib\Logs\Monolog\HandlerConfiguration;

class OtelLogger
{
    public function __invoke(array $config): Logger
    {
        return new Logger('laravel', [new Handler(Globals::loggerProvider(), $config['level'] ?? 'info', true, null,
            new HandlerConfiguration(Handler::MODE_OTEL))]);
    }
}
```

```php
// config/logging.php, in 'channels'
'otel' => ['driver' => 'custom', 'via' => App\Logging\OtelLogger::class, 'level' => 'info'],
// and add 'otel' to the 'stack' channel's 'channels'
```

Laravel's exception handler reports an unhandled exception with
`['exception' => $e]` in the context, so it arrives as an issue unchanged.
The message is the exception's own message; when it carries ids, report the
exception class as a stable `error.group` in the handler's `context()`.

Only one log path: if a collector also reads the app's log files into the same
env, stop it.

## Tier 2: release health

`service.version` from CI in `OTEL_RESOURCE_ATTRIBUTES`. Then
`forge obs check <env> --wait`; `forge release record` after the deploy makes
the marker exact (`deploy/record`).

## Tier 3: product events

```php
$logger->info('order placed', [
    'event.name' => 'product.order_placed',
    'product.items' => count($order->items),
    'user.id' => (string) $user->id,
]);
```

## Verify

`observability/instrument`, "Verify". Specifically: throw in one route on
purpose; `forge obs issues <env> --service storefront` lists it once with the
exception class in its title.
