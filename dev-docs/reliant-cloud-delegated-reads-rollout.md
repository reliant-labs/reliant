# Reliant Cloud delegated reads: rollout check and rollback

## Post-deploy check

The release operator runs this check through an **actual deployed Reliant worker**
before continuing the dependent rollout. Local HTTP fakes do not establish the
live authorization contract. This is a plan, not a record of a passed check.

Before deploying, record the target environment, the current known-good server
release and artifact identity, and the normal deployment procedure used to
restore it. After deploying, record the candidate release and artifact identity,
confirm the API servers and workers run it, and record the worker's configured
control-plane destination (`RELIANT_CONTROL_PLANE_URL`, not credentials). Do not
assume that a public default endpoint is the deployment's control plane.

Use disposable test identities and organizations with explicitly recorded grants:

- Organization A: a controlled run owner with `deploy:read`, `obs:read` and
  `tests:read`; separate deploy-only and tests-only owners.
- Organization B: fixtures distinguishable from A, with no membership for A's
  owners; also use an owner with no membership in A.
- Record the expected organization, project, environment IDs and known issue
  fixture for each allowed check. Use non-sensitive fixtures so that returned
  records can be compared against a known inventory, rather than treating an
  empty successful response as evidence of correct routing or isolation.

Run workflow action steps using the `reliant_cloud` integration. Do not name an
explicit saved connection; use identities without a saved connection so fallback
cannot mask failed delegation. Capture run IDs and which deployed worker handled
execution. Keep steps independent so an expected denial does not skip later checks.

| Run owner / target | Action | Expected result |
| --- | --- | --- |
| Full-grant owner / A | `environment.list`, `issue.list` | Success; known fixtures from A on the configured control plane only. |
| Deploy-only owner / A | `environment.list` | Success with A's expected environment fixtures. |
| Deploy-only owner / A | `issue.list`, `flaky.list` | Denied: neither observability nor tests access was granted. |
| Tests-only owner / A | `flaky.list` | Success with A's known test fixtures. |
| Tests-only owner / A | `environment.list`, `issue.list` | Denied: neither deploy nor observability access was granted. |
| A's owner / B | `environment.list`, `issue.list` | Denied; no B data returned. |
| Non-member / A | `environment.list`, `issue.list` | Denied; no A data returned. |
| Owner with `vuln:read` / A | `vulnerability.list` | Success with A's known findings. |
| Owner without `vuln:read` / A | `vulnerability.list` | Denied, naming `vuln:read`; no empty list. |

Also verify live membership enforcement with a cached credential: run an allowed
read as the full-grant owner in A to populate the worker's delegated credential
cache. Remove that disposable owner's membership in A, then repeat reads for the
same owner/org on the **same worker**, before the cached credential expires. Do
not restart the worker or clear the cache between calls. Confirm denial and no
organization data returned, even though the credential was cached. Record timing
and worker identity; if cache reuse cannot be established, mark this check
unverified rather than passing it. Restore only disposable test membership if a
repeat is needed.

For every case, record UTC time, release, environment, run ID, owner/org,
preconditions/grants, expected outcome, observed status and sanitized fixture
identifiers. Verify results against the inventory of the deployment's configured
control plane. Never print or store tokens, authorization headers or secrets.
Unexpected success outside a scope, cross-org access, or access after membership
removal is a failed check. Any failure or unverified case stops the dependent
rollout; unexpected cross-org access requires rollback immediately.

## Rollback

1. Stop the smoke runs and dependent rollout; retain sanitized run IDs and
   observations for investigation.
2. Restore the **previously recorded known-good server release and artifacts** in
   the recorded target environment through the normal deployment procedure. Do
   not guess a version or roll back only the worker.
3. Confirm both workers and API servers actually run that release, and that no
   candidate worker continues handling these runs.
4. Verify existing connected `vulnerability.found` trigger behavior still works:
   use a disposable explicit saved connection with `vuln:read`, confirm polling
   succeeds, and confirm a controlled new finding reaches its test workflow
   without duplicate delivery. The first poll establishes a baseline, not a new
   finding. Record the observed result and run ID; do not claim success if no
   controlled finding was exercised.
5. Record the restored release and verification results. Keep the delegated-read
   rollout stopped pending investigation and a fresh successful smoke check.

No schema rollback is needed for this additive change. Revoke disposable test
credentials and remove fixtures after collecting sanitized evidence.

## Execution record

Not executed by this documentation change. The release operator must attach the
observations above to the rollout record and obtain review before proceeding.
Request a fresh documentation review of this runbook with the PR.
