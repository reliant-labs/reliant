# Recorded ML Models and Inference responses

`realData.render.test.tsx` serves these files through a router transport and
renders the views over them. Each file is the protojson of a
`controlplane.v1.MlEarlyAccessService` response.

**They are real recordings.** control-plane's
`internal/handlers/ml_early_access/serving_integration_test.go` writes them: it
calls the real handlers over a real Postgres release ledger (a `forge.Model`
recorded as `model:<name>` / `modelcar:<name>` variant artifacts) and
vLLM 0.34.0-shaped metrics in the shared ClickHouse, read through the real
observability gate. Timestamps are normalised. Do not edit these files by hand.

Regenerate them in control-plane (needs docker), then copy them here:

```bash
cd ../control-plane
go test -tags integration ./internal/handlers/ml_early_access/ -run TestIntegrationServing -args -update
cp internal/handlers/ml_early_access/testdata/recorded/serving/{list_ml_models,get_ml_model,get_ml_model_version}.json \
  ../reliant/frontends/web/src/components/Forge/Ml/Models/__tests__/recorded/
cp internal/handlers/ml_early_access/testdata/recorded/serving/{list_ml_inference_services,get_ml_inference_service}.json \
  ../reliant/frontends/web/src/components/Forge/Ml/Inference/__tests__/recorded/
```

What they hold: one model, `shop.support-assistant`, with two versions. prod
serves v1 (carried by release v2); its vLLM metrics report TTFT, ITL, e2e,
errors, tokens and KV cache, and queue time is not collected. staging serves
v3 and reports nothing, so all its SLIs are `"NaN"`. SLO, cost, busy ratio,
accelerators, replicas, model card, files and lineage have no source yet.
Runs, evals and lineage rpcs stay Unimplemented.
