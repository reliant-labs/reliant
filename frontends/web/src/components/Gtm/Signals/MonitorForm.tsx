// Copyright (c) 2026 Reliant Labs

/**
 * Create or edit a signal monitor (UpsertSignalMonitor): its name, a brief
 * for the scorer, the Hacker News queries (one per line), excluded words,
 * the least score worth a person's time, and an optional campaign. An edit
 * names the revision it read; a new monitor starts PAUSED until the person
 * turns it on.
 */

import { create } from "@bufbuild/protobuf";
import { useState } from "react";

import Button from "@/components/forge-ui/button";
import Input from "@/components/forge-ui/input";
import Modal from "@/components/forge-ui/modal";
import Textarea from "@/components/forge-ui/textarea";
import {
  GtmSignalMonitorStatus,
  GtmSignalQueryListSchema,
  type GtmSignalMonitor,
  type UpsertSignalMonitorRequest,
} from "@/gen/reliant/v1/gtm_signals_pb";
import {
  useListCampaigns,
  useUpsertSignalMonitor,
} from "@/hooks/gtm-service-hooks_gen";

import { useGtmOrgId } from "../shared/GtmShell";
import { useGtmWriteError } from "../shared/writes";
import { HN_KEY, hnQueries, linesOf } from "./signals";

const SELECT =
  "h-9 w-full rounded-md border border-border-strong bg-surface px-2.5 text-sm text-ink focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring";

type MonitorFields = Pick<
  UpsertSignalMonitorRequest,
  "name" | "briefMd" | "excludeTerms" | "campaignId" | "status"
> & { hn: string[]; minScore: number };

/** An UpsertSignalMonitor for `monitor` (on the revision read) with `changes` over its current fields. */
export function upsertOf(
  orgId: string,
  monitor: GtmSignalMonitor | undefined,
  changes: Partial<MonitorFields>,
) {
  const f: MonitorFields = {
    name: monitor?.name ?? "",
    briefMd: monitor?.briefMd ?? "",
    excludeTerms: monitor?.excludeTerms ?? [],
    campaignId: monitor?.campaignId ?? "",
    status: monitor?.status ?? GtmSignalMonitorStatus.PAUSED,
    hn: monitor ? hnQueries(monitor) : [],
    minScore: monitor?.minScore ?? 0.5,
    ...changes,
  };
  return {
    orgId,
    id: monitor?.id ?? "",
    expectedRevision: monitor?.revision ?? 0,
    name: f.name,
    briefMd: f.briefMd,
    queries: { [HN_KEY]: create(GtmSignalQueryListSchema, { queries: f.hn }) },
    excludeTerms: f.excludeTerms,
    minScore: f.minScore,
    campaignId: f.campaignId,
    status: f.status,
  };
}

export function MonitorForm({
  monitor,
  onClose,
}: {
  monitor?: GtmSignalMonitor;
  onClose: () => void;
}) {
  const orgId = useGtmOrgId();
  const campaignsQ = useListCampaigns(
    { orgId, pageSize: 200 },
    { enabled: !!orgId },
  );
  const [name, setName] = useState(monitor?.name ?? "");
  const [brief, setBrief] = useState(monitor?.briefMd ?? "");
  const [queries, setQueries] = useState(
    (monitor ? hnQueries(monitor) : []).join("\n"),
  );
  const [exclude, setExclude] = useState(
    (monitor?.excludeTerms ?? []).join("\n"),
  );
  const [minScore, setMinScore] = useState(String(monitor?.minScore ?? 0.5));
  const [campaignId, setCampaignId] = useState(monitor?.campaignId ?? "");
  const onError = useGtmWriteError();
  const upsert = useUpsertSignalMonitor({ onSuccess: onClose, onError });

  const hn = linesOf(queries);
  const excludeTerms = linesOf(exclude);
  const score = Number(minScore);
  const problems = [
    !name.trim() && "a name",
    hn.length === 0 && "at least one Hacker News query",
    hn.length > 10 && "at most 10 queries",
    (minScore.trim() === "" || !(score >= 0 && score <= 1)) &&
      "a min score from 0 to 1",
  ].filter(Boolean) as string[];

  const save = () =>
    upsert.mutate(
      upsertOf(orgId, monitor, {
        name: name.trim(),
        briefMd: brief,
        hn,
        excludeTerms,
        minScore: score,
        campaignId,
      }),
    );

  return (
    <Modal
      open
      onClose={onClose}
      size="lg"
      sheetOnMobile
      title={monitor ? "Edit monitor" : "New monitor"}
      description={
        monitor
          ? monitor.name
          : "A new monitor starts paused: turn it on when it looks right."
      }
      footer={
        <div className="flex w-full flex-wrap items-center justify-between gap-3">
          <p className="text-xs text-ink-muted">
            {problems.length ? `Needs ${problems.join(", ")}.` : ""}
          </p>
          <div className="flex gap-2">
            <Button
              variant="secondary"
              size="sm"
              onClick={onClose}
              disabled={upsert.isPending}
            >
              Cancel
            </Button>
            <Button
              variant="primary"
              size="sm"
              onClick={save}
              loading={upsert.isPending}
              disabled={problems.length > 0}
            >
              {monitor ? "Save" : "Add monitor"}
            </Button>
          </div>
        </div>
      }
    >
      <div className="space-y-4 text-sm" data-testid="gtm-monitor-form">
        <label className="block space-y-1.5">
          <span className="font-medium text-ink">Name</span>
          <Input
            value={name}
            onChange={(e) => setName(e.target.value)}
            maxLength={200}
          />
        </label>
        <label className="block space-y-1.5">
          <span className="font-medium text-ink">Brief</span>
          <Textarea
            value={brief}
            onChange={(e) => setBrief(e.target.value)}
            rows={3}
            maxLength={4000}
            placeholder="Who we help and what a good thread asks for."
          />
        </label>
        <label className="block space-y-1.5">
          <span className="font-medium text-ink">Hacker News queries</span>
          <Textarea
            value={queries}
            onChange={(e) => setQueries(e.target.value)}
            rows={4}
            placeholder={"One per line"}
          />
          <span className="block text-xs text-ink-muted">
            One per line, up to 10. Monitors search Hacker News only.
          </span>
        </label>
        <label className="block space-y-1.5">
          <span className="font-medium text-ink">Excluded words</span>
          <Textarea
            value={exclude}
            onChange={(e) => setExclude(e.target.value)}
            rows={2}
            placeholder={"One per line"}
          />
        </label>
        <div className="grid gap-4 sm:grid-cols-2">
          <label className="block space-y-1.5">
            <span className="font-medium text-ink">Min score</span>
            <Input
              type="number"
              min={0}
              max={1}
              step={0.05}
              value={minScore}
              onChange={(e) => setMinScore(e.target.value)}
            />
            <span className="block text-xs text-ink-muted">
              0 to 1: below it a signal is kept out of the inbox.
            </span>
          </label>
          <label className="block space-y-1.5">
            <span className="font-medium text-ink">Campaign (optional)</span>
            <select
              className={SELECT}
              value={campaignId}
              onChange={(e) => setCampaignId(e.target.value)}
            >
              <option value="">No campaign</option>
              {(campaignsQ.data?.campaigns ?? []).map((c) => (
                <option key={c.id} value={c.id}>
                  {c.name}
                </option>
              ))}
            </select>
          </label>
        </div>
      </div>
    </Modal>
  );
}
