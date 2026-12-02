# B2 ML fleet responses (DCGM and NPD health)

`b2Health.render.test.tsx` serves these files through a router transport and
renders Fleet, Pool, Node, GPU and Setup over them. Each file is the protojson
of a `controlplane.v1.MlEarlyAccessService` response.

**These are hand-written stand-ins, not recordings yet.** They follow the shape
control-plane's B2 handlers send: the B1 recordings in `../recorded/` plus a
synthetic DCGM exporter on agent 0 (main-branch and legacy names), Xid 79 on
GPU 0, an ECC DBE increase with row remap pending on GPU 1, HW thermal slowdown
on GPU 2, and a node-problem-detector `GPUProblem` condition on the node. A
double that was not collected is `"NaN"`; a field that was not collected
carries `ML_COLLECTION_NOT_COLLECTED` and `missingSource`.

Replace them with control-plane's `e2e/ml_fleet` recordings once that e2e
records B2 (same file names, plus `get_ml_pool.json`):

```bash
cd ../control-plane
ML_FLEET_E2E=1 go test -tags e2e ./e2e/ml_fleet/ -run TestMLFleet -update
for n in get_ml_fleet get_ml_pool get_ml_node get_ml_device get_ml_stack; do
  cp e2e/ml_fleet/testdata/recorded/$n.json \
    ../reliant/frontends/web/src/components/Forge/Ml/Fleet/__tests__/recorded-b2/
done
```

The test reads the subject ids (node, Xid GPU) from the files, so a
re-recording with different normalised ids needs no test edit; the asserted
texts (Xid 79, NPD, HW thermal slowdown, the DBE alarm) are what the e2e
injects.
