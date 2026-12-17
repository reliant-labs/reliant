# Engine slice 1: deployed canary and containment

Post-merge check for reliant#4160. The release operator runs this procedure;
this document does not authorize a production deployment. Do not enable customer
traffic until every check passes. Record results in the release record, not secrets
or session tokens in logs.

## Prerequisites and mixed versions

- Create a disposable, funded organization with no customer data, one dedicated
  service-account app and two end users, `U` and `V`. Only the canary backend holds
  its app key. Grant `runs:start`, `runs:read`, `runs:control`, `triggers:manage`
  and `billing:read`. Record the organization and app IDs and both internal end-user
  IDs returned by `endUsers.upsert`. No other caller may start runs in this org.
- Use the SDK built from this release (it is not yet published). Use the real
  deployed API URL via `new Engine({ baseUrl, apiKey })`; all session clients must
  use the same `baseUrl`. Deploy a public HTTPS receiver under the operator's
  control, using `sdk/ts/engine/examples/quickstart/webhook.ts`. Persist verified
  webhook IDs and event sequences; acknowledge with 204 only after persistence.
  Store the one-time endpoint secret securely, never in the release record.
- Before rollout, from the authorized deployment checkout, capture
  `reliant forge env status prod --history --limit 20` and
  `reliant forge release show prod <previous-version>` in the release record.
  Select the last **successfully applied** promotion, not merely a bound version;
  record its promotion ID, bundle/artifact digests and actual running workload
  versions, including any later scoped promotions. Refresh this snapshot immediately
  before rollout. The evidence at review time identified v1.58.1-rc.1 as applied;
  that is an example, not a permanent rollback target.
- Apply the additive migrations first. Confirm the app-project unique index is
  ready and valid using the query in its migration before starting a run. Keep all
  tables, attribution records and indexes on containment/rollback; do not run down
  migrations or drop tables.
- Upgrade the serving integration, usage/billing and LLM attribution support,
  Reliant API, workflow workers and webhook delivery workers before admission.
  Verify the deployed versions and readiness for **every replica**, not only the
  release binding. Older SDKs and existing non-Engine traffic must keep working.
  While versions are mixed, keep Engine callers stopped and the app key private;
  do not start Engine workflows on old workers. Unsupported RPCs or missing
  attribution support are a failed prerequisite, never permission to bypass auth,
  run unattributed, or fall back to a person's credential. If an Engine run already
  exists, retain compatible workers until it is terminal (see containment).

## Canary checks

Use `sdk/ts/engine/examples/quickstart/` for request shapes and
`internal/app/engine_e2e_test.go` for expected isolation/event behavior. That test
uses substitutes: passing it is **not** evidence for this procedure. All checks
below use deployed authentication, workers, billing, LLM gateway and delivery.
Record UTC start/end times, versions, run/approval/endpoint IDs, status/reason
codes, event sequences and redacted usage evidence. Set a 10-second deadline on
individual RPCs and poll at most every 5 seconds. On **any** mismatch or expired
window, stop expansion and execute containment below; do not retry to green.

1. **Publish and start (2 minutes).** Adapt `publish.ts` and `triage.yaml` to a
   unique workflow name for this canary. Keep its real `call_llm`, approval and
   final save-message nodes; use an available funded `fast` model. Publish with
   the app key and record the immutable version. Register a receiver using
   `webhook-endpoint.ts`, but omit `eventTypes` so all events are subscribed.
   Start for external end user `U`, with no machine, a unique idempotency key and
   harmless ticket input (`run.ts`). Repeat the identical start: require the same
   run ID, no second run. Require an approval pending within 2 minutes, with a
   real LLM draft and no external business side effects. Publication/start errors,
   duplicate runs or a missing approval fail this check.
2. **Automated decision denial (10 seconds).** Before any human decision, call
   `app.approvals.decide(approvalId, { decision: "approve" })` with the app key.
   Require `permission_denied` / `end_user_session_required` and confirm the same
   approval remains pending. Success, another error or a state change fails.
3. **Cross-user isolation (1 minute).** Mint separate U/V session tokens with
   `runs:read` and `approvals:decide`, TTL 60 seconds, as in `approve.ts`; refresh
   only if expired, keeping the same user identity. With V, `runs.get(Urun)` must
   return `not_found`; `runs.list` and `approvals.listPending` must expose no U
   items. A stream of U's run must yield zero events and end with `not_found` or
   `permission_denied`. Attempt to decide U's pending approval as V: require
   `not_found` or `permission_denied` and no change to the pending approval.
   A timeout or any leaked data/accepted decision fails, not just a wrong code.
4. **Owner approval and completion (2 minutes).** U's session must read its own
   run and see its pending approval. Decide approve with U (`approve.ts`);
   require success, then `completed` within 2 minutes. Repeat that same decision:
   require idempotent `replayed: true`. The app-key event stream must have strictly
   increasing sequences, with `run.started` before `approval.requested` before
   `run.completed`; the final event must be `run.completed` and the stream must
   close. Reconnect with `afterSeq` at an earlier recorded sequence: require only
   later events, ending at the same terminal sequence. Missing, reordered or
   nonterminal output fails.
5. **Real node and LLM attribution (5 minutes after completion).** Query
   `app.usage.get({ start, end, groupBy: ["run", "end_user", "engine_app"] })`
   over the recorded canary window (end exclusive). Correlate its run ID with U's
   internal ID and the app ID; require nonzero node executions, LLM calls and
   input/output tokens. Separately group by run/model to confirm the actual model.
   Through authorized production billing/telemetry views, correlate the same run
   and node IDs to accepted node charges and LLM usage, with the same organization,
   U and app attribution. Reconcile node counts with executed nodes (not skipped
   nodes), LLM counts/tokens with gateway records, and costs with the active tariff.
   V must receive no attribution from U's run. Empty results, missing identifiers,
   duplicate charges, wrong tenant/user/app or reconciliation differences fail;
   aggregate org spend alone cannot pass this check.
6. **Signed delivery (2 minutes after completion).** Using the deployed receiver's
   raw bodies and headers, require `verifyWebhook` success with the stored secret
   for every distinct streamed sequence, including the terminal completion.
   Deduplicate webhook IDs: delivery is at least once, arrival order is not a
   sequence guarantee. Match each event's run ID, type, sequence and payload to
   the stream; require the same unique sequence set and one unique completion
   event. `webhookEndpoints.listDeliveries(endpointId)` must report successful
   delivery for those events. Locally submit a modified captured body and a wrong
   secret to the receiver: each must return 400 with no processing. Missing events,
   signature failures, accepted tampering or unsuccessful delivery records fail.

After all six checks pass, observe another 15 minutes: no new Engine auth,
attribution or webhook failures, no canary usage growth after terminal closure,
and no regression in ordinary run start/read or browser approval smoke checks.
Only then may the release operator expand admission. Record pass/fail for each
numbered check and the deployed versions; no traffic is not a pass.

## Containment, in-flight runs and rollback

This is an explicit **disable procedure**, not a fictional Engine feature flag.
Invoke it immediately for any failed check above, unexpected customer admission,
tenant leak, automated approval, attribution mismatch, signature acceptance error,
or regression in existing traffic. Preserve evidence before cleanup.

1. Stop the canary backend/start loop and token-minting route; keep the app key
   unavailable to other clients. Suspend wider Engine admission. Inventory run IDs
   using the app key's `runs.listAll`, including pending/paused runs. Cancel each
   nonterminal canary run with `app.runs.cancel(runId)`. Cancellation is terminal
   and cannot be resumed; do not start replacement runs automatically.
2. Keep compatible workers and billing services running until every canary run is
   terminal and reports/charges are reconciled (5-minute bound). Observe final
   cancellation/completion events and delivery for up to 2 minutes. Disable the
   receiver subscription with
   `app.webhookEndpoints.update(endpointId, { enabled: false })`; read it back and
   require disabled. Do not delete delivery or usage evidence. If the receiver is
   unsafe, disable it immediately rather than waiting for delivery.
3. Have the organization administrator revoke **every key of the canary app**
   through the existing organization service-account key administration. Key
   revocation is supported by the serving platform (verified against control-plane).
   Probe `runs.list` with each revoked key: require unauthenticated denial within
   1 minute. Retain the disabled backend even after revocation; already minted
   sessions can live until their TTL expires. After 60 seconds, require session
   expiry denial too. Do not treat catalog deprecation as a disable: explicit
   version/label starts can still run deprecated versions.
4. If cancellations or usage reconciliation fail within 5 minutes, leave admission
   disabled, preserve the compatible worker and escalate to the release operator.
   Do **not** roll workers back beneath outstanding Engine histories. A code
   rollback does not undo LLM spend, decisions or external effects. Resolve each
   outstanding run/charge before retiring the compatible worker; never erase its
   history or replay it with an old worker.
5. The release operator may restore the exact known-good application artifacts
   captured before rollout through the established release procedure after drain.
   This runbook's immediate rollback is disabled Engine admission, so no unverified
   promotion command is needed. Retain additive schema and records throughout.
   Before declaring containment complete, verify disabled endpoint readback,
   revoked-key and expired-session denial, zero nonterminal canary runs and no
   new starts, charges or deliveries for 5 minutes after drain/disable. Run an
   ordinary non-Engine start/read and a browser-session approval against the
   serving release; both must work. If not, keep admission stopped and escalate.

Re-enabling requires a corrected release, refreshed known-good snapshot and all
canary checks again. No production execution was performed by adding this runbook.
