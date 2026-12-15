// Copyright (c) 2026 Reliant Labs

/**
 * GTM › Positioning & facts › Recorded metrics: the numbers an org records by
 * hand (ListMetricSnapshots / UpsertMetricSnapshot) when its product does not
 * send product events to Reliant: MAU, signups, revenue, pipeline, any key.
 * The growth review and investor update read them when product analytics has
 * nothing, and say where each number came from.
 *
 * A person's record is verified by them; an agent's is unverified, names its
 * source and is badged with its chat until a person verifies it. Retiring a
 * wrong value keeps it out of every read and frees its period.
 */

import { BadgeCheck, Bot, Plus } from "lucide-react";
import { useMemo, useState } from "react";

import Badge from "@/components/forge-ui/badge";
import Button from "@/components/forge-ui/button";
import DataTable, { type DataTableColumn } from "@/components/forge-ui/data_table";
import EmptyState from "@/components/forge-ui/empty_state";
import Input from "@/components/forge-ui/input";
import Link from "@/components/forge-ui/link";
import Modal from "@/components/forge-ui/modal";
import Tag from "@/components/forge-ui/tag";
import Textarea from "@/components/forge-ui/textarea";
import { GtmActorKind } from "@/gen/reliant/v1/gtm_common_pb";
import { GtmMetricSnapshotStatus, type GtmMetricSnapshot } from "@/gen/reliant/v1/gtm_metrics_pb";
import { useListMetricSnapshots, useUpsertMetricSnapshot } from "@/hooks/gtm-service-hooks_gen";
import { chatPath } from "@/lib/paths";

import { useGtmOrgId } from "../shared/GtmShell";
import { PersonOnlyTag } from "../shared/PersonAction";
import { formatDay } from "../shared/ui";
import { useGtmWriteError } from "../shared/writes";

/** The most values the table lists (ListMetricSnapshotsRequest.page_size). */
const METRICS_PAGE = 200;

type MetricRow = GtmMetricSnapshot & Record<string, unknown>;

const STATUS: Partial<Record<GtmMetricSnapshotStatus, { label: string; variant: "success" | "warning" | "neutral" }>> = {
  [GtmMetricSnapshotStatus.VERIFIED]: { label: "Verified by a person", variant: "success" },
  [GtmMetricSnapshotStatus.UNVERIFIED]: { label: "Not verified", variant: "warning" },
  [GtmMetricSnapshotStatus.RETIRED]: { label: "Retired", variant: "neutral" },
};

const numberFmt = new Intl.NumberFormat(undefined, { maximumFractionDigits: 4 });

/** A value with its unit: "1,240 users", "4,200.5 USD", "3.2%". */
export function formatMetricValue(m: Pick<GtmMetricSnapshot, "value" | "unit">): string {
  const n = numberFmt.format(m.value);
  if (!m.unit) return n;
  return m.unit === "%" ? `${n}%` : `${n} ${m.unit}`;
}

/** The days a value covers: one day, or "2026-11-01 – 2026-11-30". */
export function formatPeriod(m: Pick<GtmMetricSnapshot, "periodStart" | "periodEnd">): string {
  return m.periodStart === m.periodEnd ? m.periodStart : `${m.periodStart} – ${m.periodEnd}`;
}

export function MetricsSection() {
  const orgId = useGtmOrgId();
  const metricsQ = useListMetricSnapshots({ orgId, pageSize: METRICS_PAGE }, { enabled: !!orgId });
  const [recording, setRecording] = useState(false);
  const [verifying, setVerifying] = useState<GtmMetricSnapshot | null>(null);
  const [retiring, setRetiring] = useState<GtmMetricSnapshot | null>(null);
  const metrics = useMemo(() => metricsQ.data?.snapshots ?? [], [metricsQ.data]);

  const columns: DataTableColumn<MetricRow>[] = useMemo(
    () => [
      {
        key: "metricKey",
        header: "Metric",
        stackTitle: true,
        render: (_, row) => (
          <span className="block whitespace-normal py-1">
            <span className="block font-mono text-ink">{row.metricKey}</span>
            <span className="block text-xs text-ink-muted">{formatPeriod(row)}</span>
          </span>
        ),
      },
      {
        key: "value",
        header: "Value",
        width: "160px",
        render: (_, row) => <span className="tabular-nums text-ink">{formatMetricValue(row)}</span>,
      },
      {
        key: "source",
        header: "Source",
        width: "260px",
        render: (_, row) => (
          <span className="block whitespace-normal text-ink-muted">
            {row.source || "No source given"}
            {row.notes && <span className="mt-0.5 block text-xs">{row.notes}</span>}
            {row.recordedByKind === GtmActorKind.AGENT && (
              <span className="mt-1 flex flex-wrap items-center gap-1.5 text-xs" data-testid="gtm-metric-recorded-by-agent">
                <Tag icon={<Bot className="size-3" aria-hidden="true" />}>Recorded by agent</Tag>
                {row.recordedChatId && (
                  <Link href={chatPath(row.recordedChatId)} className="underline underline-offset-2">
                    the chat
                  </Link>
                )}
              </span>
            )}
          </span>
        ),
      },
      {
        key: "status",
        header: "Verified by a person",
        width: "200px",
        render: (_, row) => {
          const s = STATUS[row.status];
          return (
            <span className="flex flex-col items-start gap-1">
              {s && <Badge label={s.label} variant={s.variant} size="sm" dot />}
              {row.status === GtmMetricSnapshotStatus.VERIFIED && row.verifiedBy && (
                <span className="text-xs text-ink-muted">
                  {row.verifiedBy}, {formatDay(row.verifiedAt)}
                </span>
              )}
            </span>
          );
        },
      },
      {
        key: "actions",
        header: "Actions",
        srHeader: true,
        interactive: true,
        width: "180px",
        render: (_, row) => (
          <span className="flex flex-wrap gap-1.5">
            {row.status === GtmMetricSnapshotStatus.UNVERIFIED && (
              <Button variant="outline" size="xs" leftIcon={<BadgeCheck />} aria-haspopup="dialog" aria-label={`Verify: ${row.metricKey} ${formatPeriod(row)}`} onClick={() => setVerifying(row)}>
                Verify
              </Button>
            )}
            <Button variant="ghost" size="xs" aria-haspopup="dialog" aria-label={`Retire: ${row.metricKey} ${formatPeriod(row)}`} onClick={() => setRetiring(row)}>
              Retire
            </Button>
          </span>
        ),
      },
    ],
    [],
  );

  return (
    <section aria-labelledby="gtm-metrics" className="space-y-3" data-testid="gtm-metrics">
      <div className="flex flex-wrap items-baseline justify-between gap-2">
        <div className="space-y-1">
          <h2 id="gtm-metrics" className="text-base font-semibold text-ink">
            Recorded metrics
          </h2>
          <p className="max-w-prose text-sm text-ink-muted">
            Numbers you record by hand (MAU, signups, revenue, pipeline) when your product doesn't send events to Reliant. The growth review and investor update read them when
            product analytics has nothing, and say they were recorded, by whom, and whether a person verified them.
          </p>
        </div>
        <Button variant="secondary" size="sm" leftIcon={<Plus />} onClick={() => setRecording(true)} disabled={!orgId}>
          Record a value
        </Button>
      </div>
      {metricsQ.isError ? (
        <EmptyState title="Couldn't load the metrics" description="Something went wrong reading this org's recorded metrics." actionLabel="Try again" onAction={() => void metricsQ.refetch()} />
      ) : (
        <DataTable
          columns={columns}
          data={metrics as MetricRow[]}
          loading={metricsQ.isPending}
          getRowKey={(row) => row.id}
          layout="fixed"
          stacked
          ariaLabel="Recorded metrics"
          emptyMessage="No metrics recorded. Record a value, or give the agent an export and ask it to record the numbers; a person verifies what an agent records."
        />
      )}
      {metricsQ.data?.nextPageToken ? (
        <p className="text-xs text-ink-muted" data-testid="gtm-metrics-truncated">
          Showing the latest {METRICS_PAGE} values.
        </p>
      ) : null}
      {recording && <RecordMetricDialog onClose={() => setRecording(false)} />}
      {verifying && (
        <MetricStatusDialog
          key={verifying.id}
          metric={verifying}
          status={GtmMetricSnapshotStatus.VERIFIED}
          title="Verify this value"
          confirm="Mark verified"
          explain="Verifying records you as the person who checked this number against its source. Reviews and updates then show it without the unverified label."
          onClose={() => setVerifying(null)}
        />
      )}
      {retiring && (
        <MetricStatusDialog
          key={retiring.id}
          metric={retiring}
          status={GtmMetricSnapshotStatus.RETIRED}
          title="Retire this value"
          confirm="Retire"
          explain="A retired value is kept for its history but no review or update reads it again. Record the right number for the same period afterwards."
          onClose={() => setRetiring(null)}
        />
      )}
    </section>
  );
}

/** Record a value: yours, so it is verified by you. */
function RecordMetricDialog({ onClose }: { onClose: () => void }) {
  const orgId = useGtmOrgId();
  const [metricKey, setMetricKey] = useState("");
  const [periodStart, setPeriodStart] = useState("");
  const [periodEnd, setPeriodEnd] = useState("");
  const [value, setValue] = useState("");
  const [unit, setUnit] = useState("");
  const [source, setSource] = useState("");
  const [notes, setNotes] = useState("");
  const onError = useGtmWriteError();
  const upsert = useUpsertMetricSnapshot({ onSuccess: onClose, onError });
  const number = Number(value);
  const valid = metricKey.trim() !== "" && periodStart !== "" && periodEnd !== "" && periodEnd >= periodStart && value.trim() !== "" && Number.isFinite(number);

  return (
    <Modal
      open
      onClose={onClose}
      size="md"
      sheetOnMobile
      title="Record a metric value"
      description="One metric for one period, as your source states it."
      footer={
        <div className="flex w-full justify-end gap-2">
          <Button variant="secondary" size="sm" onClick={onClose} disabled={upsert.isPending}>
            Cancel
          </Button>
          <Button
            variant="primary"
            size="sm"
            loading={upsert.isPending}
            disabled={!valid}
            onClick={() =>
              upsert.mutate({
                orgId,
                metricKey: metricKey.trim(),
                periodStart,
                periodEnd,
                value: number,
                unit: unit.trim(),
                source: source.trim(),
                notes: notes.trim(),
              })
            }
          >
            Record
          </Button>
        </div>
      }
    >
      <div className="grid gap-3 text-sm sm:grid-cols-2" data-testid="gtm-record-metric">
        <label className="block space-y-1.5 sm:col-span-2" htmlFor="gtm-metric-key">
          <span className="block font-medium text-ink">
            Metric <span className="font-normal text-ink-muted">(mau, signups, revenue_usd, pipeline_usd)</span>
          </span>
          <Input id="gtm-metric-key" value={metricKey} onChange={(e) => setMetricKey(e.target.value)} placeholder="mau" />
        </label>
        <label className="block space-y-1.5" htmlFor="gtm-metric-start">
          <span className="block font-medium text-ink">From</span>
          <Input id="gtm-metric-start" type="date" value={periodStart} onChange={(e) => setPeriodStart(e.target.value)} />
        </label>
        <label className="block space-y-1.5" htmlFor="gtm-metric-end">
          <span className="block font-medium text-ink">To (included)</span>
          <Input id="gtm-metric-end" type="date" value={periodEnd} onChange={(e) => setPeriodEnd(e.target.value)} />
        </label>
        <label className="block space-y-1.5" htmlFor="gtm-metric-value">
          <span className="block font-medium text-ink">Value</span>
          <Input id="gtm-metric-value" inputMode="decimal" value={value} onChange={(e) => setValue(e.target.value)} placeholder="1240" />
        </label>
        <label className="block space-y-1.5" htmlFor="gtm-metric-unit">
          <span className="block font-medium text-ink">
            Unit <span className="font-normal text-ink-muted">(optional)</span>
          </span>
          <Input id="gtm-metric-unit" value={unit} onChange={(e) => setUnit(e.target.value)} placeholder="users, USD, %" />
        </label>
        <label className="block space-y-1.5 sm:col-span-2" htmlFor="gtm-metric-source">
          <span className="block font-medium text-ink">Source</span>
          <Input id="gtm-metric-source" value={source} onChange={(e) => setSource(e.target.value)} placeholder="Stripe dashboard, December 1" />
        </label>
        <label className="block space-y-1.5 sm:col-span-2" htmlFor="gtm-metric-notes">
          <span className="block font-medium text-ink">
            Notes <span className="font-normal text-ink-muted">(optional: how it is counted, what it excludes)</span>
          </span>
          <Textarea id="gtm-metric-notes" value={notes} onChange={(e) => setNotes(e.target.value)} rows={2} />
        </label>
        <p className="text-xs text-ink-muted sm:col-span-2">You record it as yours: it is verified by you.</p>
      </div>
    </Modal>
  );
}

/** Verify or retire a value: a person's act, recorded against them. */
function MetricStatusDialog({
  metric,
  status,
  title,
  confirm,
  explain,
  onClose,
}: {
  metric: GtmMetricSnapshot;
  status: GtmMetricSnapshotStatus;
  title: string;
  confirm: string;
  explain: string;
  onClose: () => void;
}) {
  const orgId = useGtmOrgId();
  const onError = useGtmWriteError();
  const upsert = useUpsertMetricSnapshot({ onSuccess: onClose, onError: (e) => (onClose(), onError(e)) });
  return (
    <Modal
      open
      onClose={onClose}
      size="md"
      sheetOnMobile
      title={title}
      description={`${metric.metricKey}, ${formatPeriod(metric)}: ${formatMetricValue(metric)}`}
      footer={
        <div className="flex w-full justify-end gap-2">
          <Button variant="secondary" size="sm" onClick={onClose} disabled={upsert.isPending}>
            Cancel
          </Button>
          <Button variant="primary" size="sm" loading={upsert.isPending} onClick={() => upsert.mutate({ orgId, id: metric.id, expectedRevision: metric.revision, status })}>
            {confirm}
          </Button>
        </div>
      }
    >
      <div className="space-y-4 text-sm text-ink">
        <div className="flex items-center gap-2">
          <PersonOnlyTag />
          <span className="text-ink-muted">Agents cannot do this.</span>
        </div>
        <p>{explain}</p>
        {metric.source && <p className="text-ink-muted">Source: {metric.source}</p>}
      </div>
    </Modal>
  );
}
