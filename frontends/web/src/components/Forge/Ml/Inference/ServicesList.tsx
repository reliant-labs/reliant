// Copyright (c) 2026 Reliant Labs

/**
 * Inference › services (02-views §6.1): one row per serving endpoint with its
 * SLIs, saturation, cost per token and the newest revision's verdict, under
 * a header of the numbers that say whether serving is healthy.
 */

import { MlSubjectKind, type MlEvent, type MlInferenceService } from "@/gen/controlplane/services/ml_early_access/v1/ml_early_access_pb";

import { MlFrame, MlRead } from "../MlParts";
import {
  Chip,
  EmptyNote,
  eventKindOf,
  fmtAgo,
  fmtMs,
  fmtRps,
  fmtPct,
  fmtUsd,
  Grid,
  KpiStrip,
  Meter,
  mlHref,
  MlTable,
  Panel,
  Sparkline,
  StatusDot,
  SubjectLink,
  tail,
  tsMs,
  useMl,
  useMlAlerts,
  useMlEvents,
  MlAlertsTable,
  ORG_SUBJECT,
  has,
  NOT_COLLECTED,
  orNotCollected,
  type MlColumn,
} from "../kit";
import { isRayServe, kvTone, owningServiceId, servicesKpis, servingAlertBelongsToServices, sloTone } from "./inferenceModel";
import { VerdictCell } from "./VerdictChecks";

const SERVING_KINDS = new Set([MlSubjectKind.INFERENCE_SERVICE, MlSubjectKind.REVISION, MlSubjectKind.REPLICA]);
const isServing = (kind: MlSubjectKind | undefined) => kind !== undefined && SERVING_KINDS.has(kind);
const gpuName = (product: string) => product.replace(/^NVIDIA\s+/, "").replace(/\s+\d+GB.*$/, "");
/** "2×H100", or "not collected" when nothing reported the service's accelerators. */
const gpus = (s: MlInferenceService) => (s.accelerators > 0 ? `${s.accelerators}×${gpuName(s.acceleratorProduct)}` : NOT_COLLECTED);

export function ServicesList() {
  const list = useMl("listMlInferenceServices", {});
  return (
    <MlFrame view="inference">
      <MlRead query={list} what="inference services">
        {(data) => (data.services.length === 0 ? <NoServices /> : <ServicesBody services={data.services} />)}
      </MlRead>
    </MlFrame>
  );
}

function ServicesBody({ services }: { services: readonly MlInferenceService[] }) {
  const k = servicesKpis(services);
  const columns: MlColumn<MlInferenceService>[] = [
    {
      key: "service",
      header: "Service",
      render: (s) => (
        <span className="inline-flex items-center gap-2">
          <SubjectLink subject={{ kind: MlSubjectKind.INFERENCE_SERVICE, id: s.id }}>{s.name}</SubjectLink>
          {s.comparing && (
            <Chip title="A Changes comparison is running on this service" tone="neutral">
              A/B
            </Chip>
          )}
        </span>
      ),
      sort: (s) => s.name,
    },
    {
      key: "env",
      header: "Env",
      // A Ray Serve service is observed in a cluster, not promoted to an env: its namespace stands in.
      render: (s) => (isRayServe(s) && !s.env ? <span className="text-ink-muted" title={`Observed in cluster ${s.clusterId}, namespace ${s.project}: a RayService is not on the release ledger`}>{s.project}</span> : <span className="text-ink-muted">{s.env}</span>),
      sort: (s) => s.env || s.project,
    },
    {
      key: "model",
      header: "Model · rev",
      render: (s) =>
        isRayServe(s) ? (
          <span className="inline-flex items-center gap-1.5">
            <span className="text-ink-muted" title="A Ray Serve app serves its own code: no model on the ledger">no model</span>
            <span className="text-ink-muted">·</span>
            <SubjectLink subject={{ kind: MlSubjectKind.REVISION, id: s.revisionId }} mono>
              {s.release || tail(s.revisionId)}
            </SubjectLink>
          </span>
        ) : (
        <span className="inline-flex items-center gap-1.5">
          <SubjectLink subject={{ kind: MlSubjectKind.MODEL_VERSION, id: s.modelVersionId }} className="max-w-40 truncate">{`${s.modelId === s.name ? "" : `${tail(s.modelId)} `}${tail(s.modelVersionId)}`}</SubjectLink>
          <span className="text-ink-muted">·</span>
          <SubjectLink subject={{ kind: MlSubjectKind.REVISION, id: s.revisionId }} mono>
            {s.release}
          </SubjectLink>
        </span>
        ),
    },
    { key: "runtime", header: "Runtime", render: (s) => <span className="text-ink-muted">{s.runtime.replace(/^(vLLM \d+\.\d+)\.\d+$/, "$1")}</span> },
    {
      key: "rps",
      header: "rps",
      numeric: true,
      render: (s) => (
        <span className="inline-flex items-center justify-end gap-2">
          <Sparkline values={s.rpsSeries?.y ?? []} width={44} height={16} />
          <span className={has(s.rps) ? "w-7" : "text-ink-muted"}>{fmtRps(s.rps)}</span>
        </span>
      ),
      sort: (s) => (has(s.rps) ? s.rps : -1),
    },
    { key: "ttft", header: "TTFT p95", numeric: true, render: (s) => <NaCell value={s.ttftP95Ms} format={fmtMs} na={observed(s) && "no token generation"} />, sort: (s) => s.ttftP95Ms || 0 },
    { key: "itl", header: "ITL p95", numeric: true, render: (s) => <NaCell value={s.itlP95Ms} format={fmtMs} na={observed(s) && "no token generation"} />, sort: (s) => s.itlP95Ms || 0 },
    { key: "e2e", header: "e2e p95", numeric: true, render: (s) => <NaCell value={s.e2eP95Ms} format={fmtMs} />, sort: (s) => s.e2eP95Ms || 0 },
    { key: "err", header: "Err", numeric: true, render: (s) => <NaCell value={s.errorRatio} format={(v) => fmtPct(v, v < 0.01 ? 2 : 1)} />, sort: (s) => s.errorRatio || 0 },
    {
      key: "slo",
      header: "SLO",
      numeric: true,
      render: (s) => {
        if (!has(s.sloAttainment)) return <span className="text-ink-muted" title="No SLO is declared for this service">no SLO</span>;
        const tone = sloTone(s.sloAttainment, s.sloTarget);
        return (
          <span title={`Target ${fmtPct(s.sloTarget, 1)}`} className={tone === "danger" ? "text-danger-ink" : tone === "warning" ? "text-warning-ink" : undefined}>
            {fmtPct(s.sloAttainment, s.sloAttainment > 0.999 ? 2 : 1)}
          </span>
        );
      },
      sort: (s) => (has(s.sloAttainment) && has(s.sloTarget) ? s.sloAttainment - s.sloTarget : 1),
    },
    { key: "kv", header: "KV", numeric: true, render: (s) => <Meter ratio={s.kvCacheRatio} tone={kvTone(s.kvCacheRatio)} width={28} label={has(s.kvCacheRatio) ? undefined : <span className="text-ink-muted">{NOT_COLLECTED}</span>} />, sort: (s) => s.kvCacheRatio || 0 },
    { key: "gpus", header: "GPUs", numeric: true, render: (s) => <span className={s.accelerators > 0 ? undefined : "text-ink-muted"}>{gpus(s)}</span>, sort: (s) => s.accelerators },
    { key: "util", header: "Busy", numeric: true, render: (s) => <NaCell value={s.busyRatio} format={(v) => fmtPct(v)} />, sort: (s) => s.busyRatio || 0 },
    { key: "usd", header: "$/1M tok", numeric: true, render: (s) => <NaCell value={s.usdPerMillionTokens} format={fmtUsd} na={!!s.cost?.priced && "not priced per token"} />, sort: (s) => s.usdPerMillionTokens || 0 },
    {
      key: "verdict",
      header: "Verdict",
      render: (s) => <VerdictCell svc={s} />,
    },
  ];

  return (
    <div className="space-y-4">
      <KpiStrip
        items={[
          { label: "Services", value: k.services, sub: `${services.filter((s) => s.env === "prod").length} in prod` },
          { label: "Requests/s now", value: fmtRps(k.rps), sub: "across every service" },
          {
            label: "Worst SLO attainment",
            value: fmtPct(k.worstSlo?.sloAttainment, 1),
            tone: k.worstSlo ? sloTone(k.worstSlo.sloAttainment, k.worstSlo.sloTarget) : undefined,
            sub: k.worstSlo ? `${k.worstSlo.name} (${k.worstSlo.env}) · target ${fmtPct(k.worstSlo.sloTarget, 1)}` : undefined,
            href: k.worstSlo ? mlHref("inference", [k.worstSlo.id]) : undefined,
          },
          { label: "Worst TTFT p95 · 24h", value: fmtMs(k.worstTtft?.ttftP95Ms), sub: k.worstTtft ? `${k.worstTtft.name} (${k.worstTtft.env})` : undefined, href: k.worstTtft ? mlHref("inference", [k.worstTtft.id]) : undefined },
          { label: "Blended $/1M tokens", value: orNotCollected(k.blendedUsdPerMillion, fmtUsd), sub: k.priced ? `${fmtUsd(k.usd24h)} in 24h` : "no price sheet" },
          { label: "GPUs serving", value: k.gpus || NOT_COLLECTED, sub: has(k.busy) ? `${fmtPct(k.busy)} busy` : undefined },
        ]}
      />
      <Panel title="Services" note="24h SLIs; rps now. Click a row for its latency, engine, replicas and revisions." flush testId="ml-inference-services">
        <MlTable columns={columns} rows={services} rowKey={(s) => s.id} rowHref={(s) => mlHref("inference", [s.id])} testId="ml-inference-services-table" />
      </Panel>
      <Grid cols={2}>
        <ServingAlerts services={services} />
        <ServingEvents services={services} />
      </Grid>
    </div>
  );
}

/** Whether the service reported any traffic figure: then a missing one is not applicable, not uncollected. */
const observed = (s: MlInferenceService) => has(s.rps) || has(s.e2eP95Ms);

/**
 * A headline figure. NaN reads "n/a" when `na` names why the figure does not
 * apply (a service that serves without generating tokens), else "not
 * collected": nothing measured it.
 */
function NaCell({ value, format, na }: { value: number; format: (v: number) => string; na?: string | false }) {
  if (has(value)) return <>{format(value)}</>;
  if (na)
    return (
      <span className="text-ink-muted" title={`Not applicable: ${na}`}>
        n/a
      </span>
    );
  return <span className="text-ink-muted">{NOT_COLLECTED}</span>;
}

/** No service on the release ledger: how one gets there. */
function NoServices() {
  return (
    <Panel title="Services" testId="ml-inference-empty">
      <EmptyNote>
        No inference service yet. A service appears here when an environment runs a release whose <code className="font-mono text-code">forge.Manifests</code> group takes a model as a release input
        (<code className="font-mono text-code">{'release_inputs = {"input:<name>": "model:<name>"}'}</code>) and the model is declared with <code className="font-mono text-code">forge.Model</code>, or when the cluster collector reports a KubeRay RayService.
      </EmptyNote>
    </Panel>
  );
}

function ServingAlerts({ services }: { services: readonly MlInferenceService[] }) {
  const alerts = useMlAlerts(ORG_SUBJECT);
  const serviceIds = new Set(services.map((s) => s.id));
  return (
    <Panel title="Alerts on serving" note="Firing and pending; a regression halts promotion and notifies — Reliant never rolls back on its own" flush>
      <MlRead query={alerts} what="alerts">
        {(data) => {
          const rows = data.alerts.filter((a) => servingAlertBelongsToServices(a.labels, serviceIds));
          return <MlAlertsTable alerts={rows} now={Date.now()} showSubject empty={<EmptyNote>Nothing firing on serving.</EmptyNote>} />;
        }}
      </MlRead>
    </Panel>
  );
}

function ServingEvents({ services }: { services: readonly MlInferenceService[] }) {
  const events = useMlEvents(ORG_SUBJECT, { range: "7d" });
  const serviceIds = services.map((s) => s.id);
  return (
    <Panel title="Recent serving events" note="Releases, Changes ramps, restarts and findings" flush>
      <MlRead query={events} what="events">
        {(data) => {
          const now = Date.now();
          // Like the alerts: only events whose subject belongs to a listed service.
          const rows = data.events.filter((e) => isServing(e.subject?.kind) && owningServiceId(e.subject, serviceIds) !== null).sort((a, b) => (tsMs(b.at) ?? 0) - (tsMs(a.at) ?? 0));
          if (rows.length === 0) return <div className="px-4"><EmptyNote>No serving events.</EmptyNote></div>;
          const cols: MlColumn<MlEvent>[] = [
            { key: "when", header: "When", render: (e) => <span className="tabular-nums text-ink-muted">{fmtAgo(tsMs(e.at), now)}</span> },
            { key: "kind", header: "Kind", render: (e) => <StatusDot tone={eventKindOf(e.kind).tone} label={eventKindOf(e.kind).label} /> },
            { key: "title", header: "Event", render: (e) => <span className="block max-w-md truncate" title={e.detail}>{e.title}</span> },
          ];
          return <MlTable columns={cols} rows={rows} rowKey={(e) => e.id} rowHref={(e) => {
            // The event's owning service, matched against the known IDs (an ID may contain "/").
            const owner = owningServiceId(e.subject, serviceIds);
            return owner === null ? null : mlHref("inference", [owner]);
          }} maxRows={6} />;
        }}
      </MlRead>
    </Panel>
  );
}
