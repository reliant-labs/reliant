// Copyright (c) 2026 Reliant Labs

/**
 * A service's release-health verdict and what reached it: the control
 * plane's judgement of the current promotion with forge's inference checks
 * (TTFT, inter-token and end-to-end latency, error rate, throughput, KV
 * cache), each pass, warn, fail or not evaluated. A check that was not
 * evaluated says so and why; it is never drawn as a pass. A server that sends
 * no checks (an older control plane, or a promotion nothing judged) gets no
 * table, only the verdict it did send.
 */

import Tooltip from "@/components/forge-ui/tooltip";
import { MlReleaseVerdict, type MlInferenceCheck, type MlInferenceService, type MlSubject } from "@/gen/controlplane/services/ml_early_access/v1/ml_early_access_pb";

import { Chip, fmtAgo, fmtTime, fmtUnit, has, NOT_COLLECTED, Panel, StatusDot, SubjectLink, tsMs, verdictOf } from "../kit";
import { checkStatusOf, checksSummary, fmtCheckLimit, fmtChecksSummary } from "./inferenceModel";

const GATING_HINT = "The environment's fail_on gates this check: it can fail the verdict, and when it is not evaluated the verdict is not proven";

/** A figure, or "not collected" (muted) when it is NaN. */
function Figure({ value, unit, muted }: { value: number; unit: string; muted?: boolean }) {
  if (!has(value)) return <span className="text-ink-muted">{NOT_COLLECTED}</span>;
  return <span className={muted ? "text-ink-muted" : undefined}>{fmtUnit(value, unit)}</span>;
}

/** The inference checks as a table; nothing at all when there is none. */
export function ChecksTable({ checks, testId = "ml-inference-checks" }: { checks: readonly MlInferenceCheck[] | undefined; testId?: string }) {
  if (!checks?.length) return null;
  const warnOnly = checks.some((c) => !c.gating);
  return (
    <div className="space-y-2">
      <table className="w-full text-ui" data-testid={testId}>
        <thead>
          <tr className="h-8 border-b border-border text-left text-meta text-ink-muted">
            <th className="font-medium">Check</th>
            <th className="pl-3 font-medium">Status</th>
            <th className="text-right font-medium">Before</th>
            <th className="text-right font-medium">After</th>
            <th className="text-right font-medium">Limit</th>
          </tr>
        </thead>
        <tbody>
          {checks.map((c) => {
            const st = checkStatusOf(c.status);
            return (
              <tr key={c.code} className="border-b border-border-subtle align-top last:border-0" data-testid={`${testId}-row-${c.code}`}>
                <td className="py-1.5">
                  <span className="inline-flex flex-wrap items-center gap-1.5">
                    {c.label || c.code}
                    {c.gating && (
                      <Chip title={GATING_HINT} tone={c.status === "fail" ? "danger" : c.status === "not_evaluated" ? "warning" : "neutral"}>
                        gating
                      </Chip>
                    )}
                  </span>
                  {c.detail && <p className="text-meta text-ink-muted">{c.detail}</p>}
                </td>
                <td className="py-1.5 pl-3">
                  <StatusDot tone={st.tone} label={st.label} />
                </td>
                <td className="py-1.5 text-right tabular-nums">
                  <Figure value={c.before} unit={c.unit} muted />
                </td>
                <td className="py-1.5 text-right tabular-nums">
                  <Figure value={c.after} unit={c.unit} />
                </td>
                <td className="whitespace-nowrap py-1.5 text-right tabular-nums text-ink-muted">{fmtCheckLimit(c)}</td>
              </tr>
            );
          })}
        </tbody>
      </table>
      {warnOnly && <p className="text-meta text-ink-muted">A check without the gating mark is warn-only: the environment&apos;s fail_on does not name it, so it cannot change the verdict.</p>}
    </div>
  );
}

/** "judged 25m ago" with the absolute time on hover; null when the server did not say. */
function CheckedAt({ ms, now }: { ms: number | null; now: number }) {
  if (!ms) return null;
  return <span title={fmtTime(ms)}>judged {fmtAgo(ms, now)}</span>;
}

type Verdicted = Pick<MlInferenceService, "verdict" | "verdictDetail" | "checks"> & { verdictCheckedAt?: MlInferenceService["verdictCheckedAt"]; verdictEvidence?: MlSubject };

/** The service page's release-health panel: verdict, when, what it judged, why, and the checks. */
export function ReleaseHealthPanel({ svc }: { svc: Verdicted }) {
  const now = Date.now();
  const v = verdictOf(svc.verdict);
  const at = tsMs(svc.verdictCheckedAt);
  const unjudged = svc.verdict === MlReleaseVerdict.UNSPECIFIED && !svc.verdictDetail;
  return (
    <Panel
      title="Release health"
      note={
        <span className="inline-flex flex-wrap items-center gap-x-2">
          <StatusDot tone={v.tone} label={v.label} />
          {at && (
            <>
              <span>·</span>
              <CheckedAt ms={at} now={now} />
            </>
          )}
          {svc.verdictEvidence?.id && (
            <>
              <span>·</span>
              <SubjectLink subject={svc.verdictEvidence} />
            </>
          )}
        </span>
      }
      testId="ml-inference-release-health"
    >
      <div className="space-y-3">
        {svc.verdictDetail ? (
          <p className="text-ui text-ink">{svc.verdictDetail}</p>
        ) : unjudged ? (
          <p className="text-ui text-ink-muted">No release-health check has judged this service&apos;s current promotion yet.</p>
        ) : null}
        <ChecksTable checks={svc.checks} />
      </div>
    </Panel>
  );
}

/** The list's verdict: a dot, with the checks' tally, when it was judged and why on hover. */
export function VerdictCell({ svc }: { svc: Verdicted }) {
  const v = verdictOf(svc.verdict);
  const dot = <StatusDot tone={v.tone} label={v.label} />;
  const tally = fmtChecksSummary(checksSummary(svc.checks ?? []));
  const at = tsMs(svc.verdictCheckedAt);
  if (!tally && !at && !svc.verdictDetail) return dot;
  return (
    <Tooltip
      tooltipClassName="max-w-sm"
      content={
        <span className="block space-y-1">
          {tally && <span className="block">Inference checks: {tally}</span>}
          {at && (
            <span className="block">
              Judged {fmtAgo(at, Date.now())} ({fmtTime(at)})
            </span>
          )}
          {svc.verdictDetail && <span className="block">{svc.verdictDetail}</span>}
        </span>
      }
    >
      {dot}
    </Tooltip>
  );
}
