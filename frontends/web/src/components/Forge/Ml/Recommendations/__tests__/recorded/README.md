# ListMlFindings responses

`realFindings.render.test.tsx` serves `list_ml_findings.json` (the protojson of
a `controlplane.v1.MlEarlyAccessService/ListMlFindings` response) and renders
the Recommendations inbox over it.

**It is a real recording.** control-plane's `e2e/ml_fleet` writes it on branch
`ml/b3-recommendations`, through the real handler, from the k3d cluster
`ml-fleet-e2e` (fake-gpu-operator, KWOK, a synthetic DCGM exporter and
node-problem-detector). Findings are computed on read with forge's rule ids
(`<rule>/<cluster>[/<scope>]`): `bad-accelerator` and `xid-drain-node` on the
Xid-79 node (COMMAND `kubectl cordon <node>`), `accel-throttled`,
`accel-unallocated`, and the coverage gaps `dcgm-profiling-off`,
`accel-interconnect-off` and `dcgm-nvlink-off` (COMMAND
`reliant forge ml discover --context <cluster>`). There is no price sheet, so
every `usdPerDay` is `"NaN"`. Do not edit it by hand.

Regenerate in control-plane (needs docker and k3d), then copy it here:

```bash
cd ../control-plane
ML_FLEET_E2E=1 go test -tags e2e ./e2e/ml_fleet/ -run TestMLFleet -update
cp e2e/ml_fleet/testdata/recorded/list_ml_findings.json \
  ../reliant/frontends/web/src/components/Forge/Ml/Recommendations/__tests__/recorded/
```
