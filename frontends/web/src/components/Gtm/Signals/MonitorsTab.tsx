// Copyright (c) 2026 Reliant Labs

/**
 * Signals › Monitors: what the Signal watch workflow searches Hacker News
 * for (ListSignalMonitors). An agent may draft one, always PAUSED; only a
 * person turns one on, pauses it or deletes it, because a monitor decides
 * what the watcher searches. New monitor and Edit open MonitorForm.
 */

import { Pause, Pencil, Play, Plus, Trash2 } from "lucide-react";
import { useState } from "react";

import Badge from "@/components/forge-ui/badge";
import Button from "@/components/forge-ui/button";
import ConfirmationDialog from "@/components/forge-ui/confirmation_dialog";
import DataTable, {
  type DataTableColumn,
} from "@/components/forge-ui/data_table";
import EmptyState from "@/components/forge-ui/empty_state";
import Tag from "@/components/forge-ui/tag";
import { GtmActorKind } from "@/gen/reliant/v1/gtm_common_pb";
import {
  GtmSignalMonitorStatus,
  type GtmSignalMonitor,
} from "@/gen/reliant/v1/gtm_signals_pb";
import {
  useDeleteSignalMonitor,
  useListSignalMonitors,
  useUpsertSignalMonitor,
} from "@/hooks/gtm-service-hooks_gen";

import { PersonOnlyTag } from "../shared/PersonAction";
import { useGtmOrgId } from "../shared/GtmShell";
import { useGtmWriteError } from "../shared/writes";
import { MonitorForm, upsertOf } from "./MonitorForm";
import { hnQueries, MONITOR_STATUS_LABEL, scoreLabel } from "./signals";

type MonitorRow = GtmSignalMonitor & Record<string, unknown>;

export function MonitorsTab() {
  const orgId = useGtmOrgId();
  const monitorsQ = useListSignalMonitors({ orgId }, { enabled: !!orgId });
  // undefined: closed; null: a new monitor; an id: editing that monitor, read live from the list.
  const [editing, setEditing] = useState<string | null | undefined>(undefined);
  const [deleting, setDeleting] = useState<GtmSignalMonitor | null>(null);
  const onError = useGtmWriteError();
  const upsert = useUpsertSignalMonitor({ onError });
  const del = useDeleteSignalMonitor({
    onSuccess: () => setDeleting(null),
    onError: (e) => (setDeleting(null), onError(e)),
  });
  const monitors = (monitorsQ.data?.monitors ?? []) as MonitorRow[];
  const editingMonitor =
    typeof editing === "string"
      ? monitors.find((m) => m.id === editing)
      : undefined;

  const toggle = (m: GtmSignalMonitor) =>
    upsert.mutate(
      upsertOf(orgId, m, {
        status:
          m.status === GtmSignalMonitorStatus.ACTIVE
            ? GtmSignalMonitorStatus.PAUSED
            : GtmSignalMonitorStatus.ACTIVE,
      }),
    );

  const columns: DataTableColumn<MonitorRow>[] = [
    {
      key: "name",
      header: "Monitor",
      stackTitle: true,
      render: (_, row) => (
        <span className="flex min-w-0 flex-wrap items-center gap-2">
          <span className="truncate font-medium text-ink" title={row.name}>
            {row.name}
          </span>
          {row.createdByKind === GtmActorKind.AGENT && (
            <Tag>Drafted by agent</Tag>
          )}
        </span>
      ),
    },
    {
      key: "queries",
      header: "Hacker News queries",
      render: (_, row) => (
        <span className="block whitespace-normal text-ink-muted">
          {hnQueries(row).join(" · ") || "None"}
        </span>
      ),
    },
    {
      key: "minScore",
      header: "Min score",
      width: "100px",
      render: (_, row) => (
        <span className="tabular-nums">{scoreLabel(row.minScore)}</span>
      ),
    },
    {
      key: "status",
      header: "Status",
      width: "100px",
      render: (_, row) => (
        <Badge
          label={MONITOR_STATUS_LABEL[row.status] ?? "Unknown"}
          variant={
            row.status === GtmSignalMonitorStatus.ACTIVE ? "success" : "neutral"
          }
          size="sm"
          dot
        />
      ),
    },
    {
      key: "actions",
      header: "Actions",
      srHeader: true,
      interactive: true,
      width: "260px",
      render: (_, row) => (
        <span className="flex flex-wrap gap-1">
          <Button
            variant="ghost"
            size="xs"
            leftIcon={
              row.status === GtmSignalMonitorStatus.ACTIVE ? (
                <Pause />
              ) : (
                <Play />
              )
            }
            onClick={() => toggle(row)}
            aria-label={`${row.status === GtmSignalMonitorStatus.ACTIVE ? "Pause" : "Turn on"} ${row.name}`}
          >
            {row.status === GtmSignalMonitorStatus.ACTIVE ? "Pause" : "Turn on"}
          </Button>
          <Button
            variant="ghost"
            size="xs"
            leftIcon={<Pencil />}
            onClick={() => setEditing(row.id)}
            aria-label={`Edit ${row.name}`}
            aria-haspopup="dialog"
          >
            Edit
          </Button>
          <Button
            variant="ghost"
            size="xs"
            leftIcon={<Trash2 />}
            onClick={() => setDeleting(row)}
            aria-label={`Delete ${row.name}`}
          >
            Delete
          </Button>
        </span>
      ),
    },
  ];

  return (
    <div className="space-y-4" data-testid="gtm-signals-monitors">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <p className="inline-flex flex-wrap items-center gap-2 text-sm text-ink-muted">
          An agent can draft a monitor; only you turn it on: a monitor decides
          what the watcher searches. <PersonOnlyTag />
        </p>
        <Button
          variant="primary"
          size="sm"
          leftIcon={<Plus />}
          onClick={() => setEditing(null)}
          aria-haspopup="dialog"
        >
          New monitor
        </Button>
      </div>
      {monitorsQ.isError ? (
        <EmptyState
          title="Couldn't load monitors"
          description="Something went wrong reading this org's monitors."
          actionLabel="Try again"
          onAction={() => void monitorsQ.refetch()}
        />
      ) : (
        <DataTable
          columns={columns}
          data={monitors}
          loading={monitorsQ.isPending}
          getRowKey={(row) => row.id}
          layout="fixed"
          stacked
          ariaLabel="Monitors"
          emptyMessage="No monitors yet. A monitor names what to search Hacker News for."
        />
      )}
      {editing === null && (
        <MonitorForm key="new" onClose={() => setEditing(undefined)} />
      )}
      {editingMonitor && (
        <MonitorForm
          key={`${editingMonitor.id}@${editingMonitor.revision}`}
          monitor={editingMonitor}
          onClose={() => setEditing(undefined)}
        />
      )}
      <ConfirmationDialog
        open={!!deleting}
        title={`Delete ${deleting?.name ?? "monitor"}?`}
        description="The watcher stops searching for it. Signals it found stay in the inbox."
        confirmLabel="Delete"
        loading={del.isPending}
        onCancel={() => setDeleting(null)}
        onConfirm={() => deleting && del.mutate({ orgId, id: deleting.id })}
      />
    </div>
  );
}
