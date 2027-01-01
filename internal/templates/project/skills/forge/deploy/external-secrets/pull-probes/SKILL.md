---
name: deploy/external-secrets/pull-probes
description: Real-kubelet post-deploy verification and rollback for declared-mode registry pull probes. Use before promoting the CLI or when pull classification, restricted admission or probe cleanup fails.
---

# Real-kubelet pull-probe verification

Before promotion, use a disposable staging env with a real kubelet (envtest has
none). Retain the previous CLI binary/version. Set `CTX`, `NS`, `ENV` for staging;
use `secret_checks = "declared"`, an existing ServiceAccount and store-delivered
pull Secret. Use private digest-pinned images no live workload references and a
deployer login refused by their registry. Never export Secret data or change
production credentials. Enforce restricted admission and watch in another terminal:

```bash
kubectl --context "$CTX" label namespace "$NS" \
  pod-security.kubernetes.io/enforce=restricted --overwrite
kubectl --context "$CTX" -n "$NS" get pods \
  -l app.kubernetes.io/name=forge-pull-probe -w -o yaml
```

Require an admitted probe with the workload's ServiceAccount, pull references,
node selector/tolerations, UID 65534, RuntimeDefault seccomp, dropped capabilities,
no privilege escalation and the read-only emptyDir masking its command directory.
No image entrypoint should run. Save only pod spec/status and deploy diagnostics.

1. **Success:** with valid registry credentials in the pull Secret, run
   `forge env deploy "$ENV"`. Require `the cluster pulled it; proceeding`,
   a kubelet image ID or post-pull creation error, and successful workload rollout.
   Probe exec failure is expected. Run `forge obs check "$ENV" --wait --json`:
   0 proves good; 1 fails; 2 is not proven good by traffic (if serving, live and
   verified but too quiet to judge); 8 needs another check after the window.
2. **Denial:** point only the fixture at another private image and separate pull
   Secret with real registry credentials lacking access to that repository.
   Run `forge env deploy "$ENV"`. Require nonzero exit before workload apply,
   `the cluster could not pull it either`, and kubelet `ErrImagePull` or
   `ImagePullBackOff` reporting authorization denial. Admission, scheduling or
   network failure, or `the pull probe could not tell`, is not a pass.
3. **Cleanup:** after each case, and after cancelling a fresh pending probe,
   wait up to 60 seconds and run:

   ```bash
   kubectl --context "$CTX" -n "$NS" get pods \
     -l app.kubernetes.io/name=forge-pull-probe
   ```

   Require no remaining probe pods. The active deadline only stops containers;
   it is not pod deletion. Confirm the pre-existing namespace, ServiceAccount
   and pull Secret still exist without reading Secret data, and that no existing
   workload was changed by the denied or cancelled deploy.

## Rollback if any check fails

Stop promotion; retain non-secret diagnostics. Restore the fixture's known-good
image/pull reference in source and the previous CLI binary; verify its version,
redeploy the known-good configuration and repeat rollout/observability checks.
Do not bypass preflight or relax admission. Remove leftover probes:

```bash
kubectl --context "$CTX" -n "$NS" delete pods \
  -l app.kubernetes.io/name=forge-pull-probe --wait=true
```

Delete only disposable fixture resources and revoke test registry credentials
through their store after verification. Do not delete shared namespaces,
ServiceAccounts or pull Secrets: first-deploy prerequisites may have been created
by preflight and deliberately remain for apply. No CRD or Secret-data migration
rollback is needed; reverting the CLI does not undo a workload already applied,
so restore its last known-good configuration as above.
