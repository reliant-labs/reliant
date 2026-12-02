# B2 ML fleet responses (DCGM and NPD health)

`b2Health.render.test.tsx` serves these files through a router transport and
renders Fleet, Pool, Node, GPU and Setup over them. Each file is the protojson
of a `controlplane.v1.MlEarlyAccessService` response.

**They are real recordings.** control-plane's `e2e/ml_fleet` writes them on
branch `ml/b2-dcgm-npd-health`, through the real B2 handlers, from the k3d
cluster `ml-fleet-e2e`: fake-gpu-operator plus KWOK, a synthetic DCGM exporter
(power 310/400 W, 62 °C, HBM 70 °C, SM 1410 MHz; dev0 Xid 79, dev1 an ECC DBE
increase, dev2 the 0x40 HW thermal clock event, dev3 row remap pending) and
node-problem-detector (a `GPUProblem` condition, reason `GPUXid79`, on agent 0).
GPUs only fake-gpu-operator reports have NaN power and temperature. Do not edit
these files by hand.

- `get_ml_node_faulty.json`: the NPD node.
- `get_ml_device_xid.json`: the Xid-79 GPU with its score inputs.
- The rest: `get_ml_fleet`, `get_ml_pool`, `get_ml_node`, `get_ml_device`, `get_ml_stack`.

Regenerate in control-plane (needs docker and k3d), then copy all seven here:

```bash
cd ../control-plane
ML_FLEET_E2E=1 go test -tags e2e ./e2e/ml_fleet/ -run TestMLFleet -update
cp e2e/ml_fleet/testdata/recorded/get_ml_{fleet,pool,node,node_faulty,device,device_xid,stack}.json \
  ../reliant/frontends/web/src/components/Forge/Ml/Fleet/__tests__/recorded-b2/
```
