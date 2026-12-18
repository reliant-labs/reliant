"""
DORA: what counts as a failed change, and what restores service, per env.

    delivery_policy = forge.DeliveryPolicy {
        dora = forge.DoraPolicy {count_as_failure = ["rollback", "obs_check_regressed"]}
    }

The control plane's delivery figures (deployment frequency, lead time,
change failure rate, time to restore) are an environment's, never one
service's, so the definition of a failure is the env's too: prod's bar
differs from dev's. It is attached to `DeliveryPolicy.dora`, beside the
controls that gate a promotion, and rides the same record (the release
shape's `delivery_policy.dora`). Unlike those controls it blocks nothing: it
says how the env's promotions are COUNTED.

UNSET is today's definition: a deployment is a failed change when a rollback
follows it within 24h, and time to restore is measured from the release
ledger and the platform's `DeployFailed` alert. Load
`deploy/delivery-policy/dora`.
"""

import regex

# The failure signals besides `alert:<RuleName>`. Mirrored by pkg/release's
# DoraFailureSignals.
DORA_FAILURE_SIGNALS: [str] = ["rollback", "obs_check_regressed", "issue_regressed", "issue_new_critical"]
# The restore sources besides `alert:<RuleName>`.
DORA_RESTORE_SOURCES: [str] = ["release_ledger"]

# `alert:<RuleName>`: an alert rule of the env by its name (AlertRule.alert's
# rule), or a platform alert such as DeployFailed.
_DORA_ALERT_RE = r"^alert:[a-zA-Z_][a-zA-Z0-9_]*$"
# Whole s, m or h groups ("24h", "90m", "1h30m"): what Go's
# time.ParseDuration reads, so forge and the control plane agree.
_DORA_DURATION_RE = r"^([0-9]+[smh])+$"
# failure_window's bound, in seconds: a week. A rollback or a regression later
# than that is a new change's failure, not this one's.
_DORA_MAX_FAILURE_WINDOW_SECS = 168 * 3600

_dora_secs = lambda d: str -> int {
    sum([int(p[:-1]) * {"s": 1, "m": 60, "h": 3600}[p[-1:]] for p in regex.findall(d, r"[0-9]+[smh]")])
}
_dora_unknown = lambda vals: [str], known: [str] -> [str] {
    [v for v in vals if v not in known and not regex.match(v, _DORA_ALERT_RE)]
}
_dora_dupes = lambda vals: [str] -> [str] {
    sorted({v: 0 for i, v in vals if v in vals[:i]})
}

schema DoraPolicy:
    """What counts as a failed change, and what restores service, in THIS
    env's DORA figures. Set on `DeliveryPolicy.dora`.

        dora = forge.DoraPolicy {
            count_as_failure = ["rollback", "obs_check_regressed", "alert:CheckoutErrors"]
            failure_window = "48h"
        }

    `count_as_failure` names the signals that make a deployment a failed
    change when one follows it within `failure_window` (a duration, at most
    168h):

      * `rollback`             a promotion back to a release the env ran before
      * `obs_check_regressed`  the release's `forge obs check` verdict is FAIL
      * `issue_regressed`      an issue the release regressed
      * `issue_new_critical`   a new critical issue first seen in the release
      * `alert:<RuleName>`     the env's alert rule of that name fired

    `restore_sources` are where time to restore is measured from:
    `release_ledger` (a failed change until the promotion that replaced it)
    and `alert:<RuleName>` (that alert firing until it resolved).
    `exclude_from_dora = True` keeps the env out of the org's blended figures
    (an e2e or preview env).

    Recorded in the release shape; the control plane computes the env's
    figures by it once it reads the policy. Until then every env is counted
    by the default. Load `deploy/delivery-policy/dora`.
    """
    count_as_failure: [str] = ["rollback"]
    failure_window: str = "24h"
    restore_sources: [str] = ["release_ledger", "alert:DeployFailed"]
    exclude_from_dora: bool = False

    check:
        len(count_as_failure) > 0, \
            "DoraPolicy.count_as_failure is empty: name at least one signal (\"rollback\" is the default)"
        len(_dora_unknown(count_as_failure, DORA_FAILURE_SIGNALS)) == 0, \
            "DoraPolicy.count_as_failure names ${_dora_unknown(count_as_failure, DORA_FAILURE_SIGNALS)}: a signal is one of ${DORA_FAILURE_SIGNALS} or alert:<RuleName>"
        len(_dora_dupes(count_as_failure)) == 0, \
            "DoraPolicy.count_as_failure names ${_dora_dupes(count_as_failure)} twice"
        regex.match(failure_window, _DORA_DURATION_RE), \
            "DoraPolicy.failure_window '${failure_window}' is not a duration: write it as 24h, 90m or 1h30m"
        not regex.match(failure_window, _DORA_DURATION_RE) or 0 < _dora_secs(failure_window) <= _DORA_MAX_FAILURE_WINDOW_SECS, \
            "DoraPolicy.failure_window '${failure_window}' must be more than 0 and at most 168h"
        len(restore_sources) > 0, \
            "DoraPolicy.restore_sources is empty: name at least one (\"release_ledger\" measures a failed change until the promotion that replaced it)"
        len(_dora_unknown(restore_sources, DORA_RESTORE_SOURCES)) == 0, \
            "DoraPolicy.restore_sources names ${_dora_unknown(restore_sources, DORA_RESTORE_SOURCES)}: a source is release_ledger or alert:<RuleName>"
        len(_dora_dupes(restore_sources)) == 0, \
            "DoraPolicy.restore_sources names ${_dora_dupes(restore_sources)} twice"
