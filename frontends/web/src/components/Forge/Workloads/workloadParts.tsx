// Copyright (c) 2025 Reliant Labs

/**
 * The small pieces the Overview and the workload page share: the health
 * verdict as a dot and a word, the release a workload runs (and how that is
 * known), a usage meter against the limit. (The toolbar chips are
 * forge-ui/filter_bar, the console's one filter-bar standard.)
 */

import Link from "@/components/forge-ui/link";
import Modal from "@/components/forge-ui/modal";
import Status from "@/components/forge-ui/status";
import Tag from "@/components/forge-ui/tag";
import type { ResourceUsage, Workload, WorkloadJob } from "@/services/controlPlane/observability/types";
import { cn } from "@/lib/utils";
import { shortDigest, type ForgeHostedWorkload } from "@/services/forge/topology";

import { formatPercent } from "../Observability/format";
import { Ago, BUTTON_PRIMARY, BUTTON_SECONDARY, INK_LINK } from "../Releases/releaseParts";
import { shortVersion } from "../Releases/releaseModel";
import { healthStatusOf } from "./health";
import { causeNote, healthDetailText, healthLine } from "./plainHealth";

/** When a Job or CronJob's run happened: "ran 3h ago", or "running since 2m ago" for one in progress. */
export function RunWhen({ run, className }: { run: Pick<WorkloadJob, "result" | "startedAtMs" | "finishedAtMs">; className?: string }) {
  const running = run.result === "running";
  const at = running ? run.startedAtMs : (run.finishedAtMs ?? run.startedAtMs);
  return (
    <span className={className} data-testid="run-when">
      {running ? "running since " : "ran "}
      {at ? <Ago at={new Date(at).toISOString()} /> : "at an unknown time"}
    </span>
  );
}

/** The share of the limit at which a meter turns to the warning tone (the mockup's 85%). */
export const USAGE_HOT = 0.85;

/** The server's verdict, as a dot and a word; the reason on hover. The word is tinted only when it is not fine. */
export function HealthStatus({
  workload,
  withReason = false,
}: {
  workload: Pick<Workload, "health" | "healthReason"> & Partial<Pick<Workload, "healthCause" | "healthDetail">>;
  withReason?: boolean;
}) {
  const status = healthStatusOf(workload);
  const line = healthLine(workload);
  // The plain sentence on hover; the raw machinery only when it is asked for, and
  // never in the cell. A fault that is ours says so beside the verdict.
  const detail = healthDetailText({ healthDetail: workload.healthDetail ?? "" });
  const note = causeNote({ health: workload.health, healthCause: workload.healthCause ?? "none" });
  return (
    <span className="inline-flex min-w-0 items-center gap-2" title={line || undefined} data-health={workload.health} data-cause={workload.healthCause ?? "none"}>
      <Status tone={status.tone} label={status.label} />
      {note && (
        <span className="shrink-0 text-meta font-medium text-info" data-testid="health-platform-note">
          {note}
        </span>
      )}
      {withReason && line && <span className="truncate text-meta text-ink-muted">{line}</span>}
      {withReason && detail && (
        <details className="shrink-0 text-xs text-ink-muted" data-testid="health-details">
          <summary className="cursor-pointer select-none">Details</summary>
          <span className="mt-1 block max-w-[48ch] break-words font-mono">{detail}</span>
        </details>
      )}
    </span>
  );
}

/**
 * The release a workload runs, linked to it. A release established from the
 * newest promotion rather than an observed digest is DECLARED, not verified,
 * and says so on hover — the two must never read alike.
 *
 * DRIFT WINS. When the platform observed a digest that is not the one the
 * published release asks for (GetStatus `drifted`), the workload runs the
 * WRONG VERSION: the server's release join cannot see that (an unmatched
 * digest falls back to the promotion basis), so this says it from the hosted
 * observation, and never "declared".
 */
export function WorkloadRelease({
  workload,
  releaseHref,
  hosted,
}: {
  workload: Pick<Workload, "releaseVersion" | "releaseBasis" | "serviceVersion">;
  releaseHref: (version: string) => string;
  /** The platform's observation of this workload, for a hosted environment. */
  hosted?: ForgeHostedWorkload | null;
}) {
  const drifted = hosted?.drifted === true;
  if (!workload.releaseVersion) {
    return (
      <span className="text-ink-muted" title="Reliant could not tell which release this runs">
        {workload.serviceVersion || "unknown"}
      </span>
    );
  }
  const declared = workload.releaseBasis === "promotion" && !drifted;
  return (
    <span className="inline-flex items-center gap-1.5">
      <Link
        href={releaseHref(workload.releaseVersion)}
        className={cn(INK_LINK, "relative z-10")}
        title={
          declared
            ? `${workload.releaseVersion}: the newest promotion that moved this workload. No image digest was observed, so it is declared, not verified.`
            : `${workload.releaseVersion}: the running image digest is the one this release pinned.`
        }
      >
        {shortVersion(workload.releaseVersion)}
      </Link>
      {declared && <span className="text-meta text-ink-muted">declared</span>}
      {drifted && <DriftTag workload={hosted!} />}
    </span>
  );
}

/** The platform observed a digest other than the one the published release asks for. */
export function DriftTag({ workload }: { workload: Pick<ForgeHostedWorkload, "observed_digest" | "desired_digest"> }) {
  return (
    <Tag
      tone="danger"
      title={`Running ${shortDigest(workload.observed_digest) || "an unknown digest"}, but the published release asks for ${shortDigest(workload.desired_digest) || "an unknown digest"}.`}
    >
      <span data-drifted="true">wrong version</span>
    </Tag>
  );
}

/**
 * A confirm dialog for a workload action that names its environment.
 * The confirm button is the primary action, never a status colour: the
 * consequence is in the words, not in amber.
 */
export function ActionDialog({
  open,
  title,
  description,
  detail,
  warning,
  confirmLabel,
  pending,
  onConfirm,
  onCancel,
  testId,
}: {
  open: boolean;
  title: string;
  description: string;
  /** A second, smaller line in the body: where the action is recorded. */
  detail: string;
  /** What this person should know before they confirm. */
  warning?: string | null;
  confirmLabel: string;
  pending: boolean;
  onConfirm: () => void;
  onCancel: () => void;
  testId?: string;
}) {
  return (
    <Modal
      open={open}
      // Nothing closes the dialog while the request is in flight: its answer lands here.
      onClose={() => {
        if (!pending) onCancel();
      }}
      closeOnOverlay={!pending}
      title={title}
      description={description}
      size="sm"
      footer={
        <div className="flex justify-end gap-2" data-testid={testId}>
          <button type="button" className={BUTTON_SECONDARY} onClick={onCancel} disabled={pending}>
            Cancel
          </button>
          <button type="button" className={BUTTON_PRIMARY} onClick={onConfirm} disabled={pending} data-testid={testId ? `${testId}-confirm` : undefined}>
            {pending ? "Working…" : confirmLabel}
          </button>
        </div>
      }
    >
      {warning && <p className="mb-2 text-sm text-warning-ink">{warning}</p>}
      <p className="text-xs text-ink-muted">{detail}</p>
    </Modal>
  );
}

/** Which bound a usage is measured against: the limit, else the request. */
function boundOf(usage: ResourceUsage): { share: number | null; bound: number | null; against: "limit" | "request" | null } {
  if (usage.limitUtilizationLatest !== null || usage.limit !== null) return { share: usage.limitUtilizationLatest, bound: usage.limit, against: "limit" };
  if (usage.requestUtilizationLatest !== null || usage.request !== null) return { share: usage.requestUtilizationLatest, bound: usage.request, against: "request" };
  return { share: null, bound: null, against: null };
}

/**
 * Latest use against the limit (or the request): a short bar and the share,
 * in ink, turning to the warning tone at 85%. Without a limit or a request
 * there is nothing to measure against, and it says so instead of drawing an
 * empty bar.
 */
export function UsageMeter({ usage, format, what }: { usage: ResourceUsage | null; format: (value: number) => string; what: string }) {
  if (!usage) return <span className="text-xs text-ink-muted">not reported</span>;
  const { share, bound, against } = boundOf(usage);
  const hot = share !== null && share >= USAGE_HOT;
  const text = bound !== null ? `${format(usage.latest)} of ${format(bound)} ${against}` : format(usage.latest);
  const label = against ? `${what}: ${text}${share !== null ? `, ${formatPercent(share)}` : ""}; p95 ${format(usage.p95)}` : `${what}: ${text}, no limit or request set; p95 ${format(usage.p95)}`;
  if (share === null) {
    return (
      <span className="text-xs tabular-nums text-ink-muted" title={label} data-testid="usage-meter" data-hot="false">
        {format(usage.latest)}
        {against === null && " · no limit"}
      </span>
    );
  }
  return (
    <span className="inline-flex items-center gap-2" title={label} data-testid="usage-meter" data-hot={hot ? "true" : "false"}>
      <span className="relative block h-1 w-14 overflow-hidden rounded-full bg-border/70" aria-hidden="true">
        <span className={cn("absolute inset-y-0 left-0 rounded-full", hot ? "bg-warning" : "bg-ink-muted")} style={{ width: `${Math.min(share, 1) * 100}%` }} />
      </span>
      <span className={cn("text-xs tabular-nums", hot ? "text-warning-ink" : "text-ink-muted")}>{formatPercent(share)}</span>
      <span className="sr-only">{label}</span>
    </span>
  );
}

/** A table's loading rows, at the table's own row height so nothing shifts when the data lands. */
export function SkeletonRows({ columns, rows = 4 }: { columns: number; rows?: number }) {
  return (
    <>
      {Array.from({ length: rows }).map((_, i) => (
        <tr key={i} className="border-t border-border/70 first:border-t-0">
          <td colSpan={columns} className="p-0">
            <span className="sr-only">Loading…</span>
            <div aria-hidden="true" className="flex h-10 items-center gap-4 px-4">
              <div className="h-3 w-40 animate-pulse rounded bg-ink/5 motion-reduce:animate-none" />
              <div className="h-3 w-20 animate-pulse rounded bg-ink/5 motion-reduce:animate-none" />
              <div className="h-3 flex-1 animate-pulse rounded bg-ink/5 motion-reduce:animate-none" />
            </div>
          </td>
        </tr>
      ))}
    </>
  );
}
