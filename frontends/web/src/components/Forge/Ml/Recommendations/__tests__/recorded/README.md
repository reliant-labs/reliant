# ListMlFindings responses

`realFindings.render.test.tsx` serves `list_ml_findings.json` (the protojson of
a `controlplane.v1.MlEarlyAccessService/ListMlFindings` response) and renders
the Recommendations inbox over it.

**It is a hand-written stand-in, not a recording yet.** It follows the shape
control-plane's B3 handler sends: findings computed on read from the fleet
snapshot with forge's rule ids, no price sheet (`usdPerDay: "NaN"`), COMMAND
fixes (`kubectl cordon <node>` for bad hardware, `reliant forge ml discover
--context <cluster>` for coverage gaps), EXPLAIN otherwise, BLIND_SPOT impact
for coverage, and evidence rows carrying subject ids.

Replace it with control-plane's `e2e/ml_fleet` recording once that e2e records
it:

```bash
cd ../control-plane
ML_FLEET_E2E=1 go test -tags e2e ./e2e/ml_fleet/ -run TestMLFleet -update
cp e2e/ml_fleet/testdata/recorded/list_ml_findings.json \
  ../reliant/frontends/web/src/components/Forge/Ml/Recommendations/__tests__/recorded/
```

The test picks its findings from the file by category (the first HEALTH and
COVERAGE findings) and asserts the texts the e2e injects (the Xid-79 GPU, the
cordon and discover commands). If the recording names other GPUs or counts,
adjust the few literal expectations in the test.
