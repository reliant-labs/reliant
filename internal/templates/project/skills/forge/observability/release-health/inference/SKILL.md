---
name: observability/release-health/inference
description: How forge obs check judges inference servers — vLLM metrics, inference thresholds and fail_on opt-in, and inference_not_evaluated.
---

# Inference servers: `inference_*`, warn-only unless `fail_on` names one

A model server scraped by a `forge.Telemetry` (vLLM's Prometheus `/metrics`) is judged on its own metrics, per `service.name`, the after window at the release's `service.version` against the before window (the previous release in the same env):

| finding | judged | threshold (default) |
|---|---|---|
| `inference_ttft` | time-to-first-token p95 ratio | `inference_max_ttft_p95_ratio` (1.5) |
| `inference_itl` | inter-token latency p95 ratio | `inference_max_itl_p95_ratio` (1.5) |
| `inference_e2e_latency` | end-to-end latency p95 ratio | `inference_max_e2e_p95_ratio` (1.5) |
| `inference_error_rate` | `finished_reason="error"` share rose | `inference_max_error_rate_increase` (0.05), `inference_min_errors` (5) |
| `inference_throughput` | generated tokens per second of request time dropped | `inference_max_throughput_drop` (0.3) |
| `inference_kv_cache` | average KV-cache usage crossed the limit | `inference_max_kv_cache_usage` (0.9) |

A service needs `inference_min_requests` (50) requests in both windows. The thresholds are request-only (`--threshold inference_min_requests=20`). Metrics read: `vllm:time_to_first_token_seconds`, `vllm:inter_token_latency_seconds` (older: `vllm:time_per_output_token_seconds`), `vllm:e2e_request_latency_seconds`, `vllm:request_success_total`, `vllm:generation_tokens_total`, `vllm:kv_cache_usage_perc` (older: `vllm:gpu_cache_usage_perc`); `--json` carries the figures under `inference`. The KV-cache usage is the gauge's average over the window, every scrape alike. It is read separately with `avg_over_time`: if that read fails (an older control plane refuses the aggregation, it times out, the query quota is spent), KV-cache is unavailable, never approximated from bucket means, and `not_evaluated` says why, e.g. `inference: inference_kv_cache: not evaluated (the control plane refused the avg_over_time read (invalid_argument); it needs a newer control plane)`; `--json` also carries the reason on each window under `inference[].before.unread` / `after.unread`. The other inference figures remain readable. Warn-only, that entry is a note; with `inference_kv_cache` in `fail_on` it makes the check inconclusive until the read succeeds.

They warn by default and nothing about inference changes the exit code. List any of them in `fail_on` to opt in: a listed finding fails the release, and inference evidence that exists but was not judged (too few requests, another version, unreadable) makes a PASS INCONCLUSIVE, `reason_code` `inference_not_evaluated`, exit 2: a quiet env is not proven good.
