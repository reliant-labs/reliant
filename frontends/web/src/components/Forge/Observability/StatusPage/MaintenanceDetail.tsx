// Copyright (c) 2026 Reliant Labs

/**
 * One maintenance window: its times, components and alert silence, and every
 * update, newest first (drafts, published, hidden and discarded ones, each
 * visibly what it is, with who wrote it: private, the console's only).
 *
 * What the reader may do follows GetStatusPage's answer, never a guess:
 *   can_draft    draft an update, edit or discard a draft; while the window
 *                is unpublished, edit it, end it or cancel it
 *   can_publish  publish a draft (the first one publishes the window), hide a
 *                published update; edit, end or cancel a published window
 * A window is cancelled only before it starts; one that started is ended now
 * (UpdateMaintenance with ends_at = now). When a cancel finds the window
 * started meanwhile (maintenance_started), the page refetches it and offers
 * "End now" beside the refusal. The demo console (obsReadOnly) shows the
 * controls disabled, with its reason.
 *
 * Every write names the window's revision (`newerIncident`: the write's own
 * answer, until the refetch catches up); a conflict says so and shows the
 * refetched window (hooks/status-queries.ts useStatusWrite).
 */

import { useState } from "react";
import { ArrowLeft } from "lucide-react";
import { timestampNow } from "@bufbuild/protobuf/wkt";

import Button from "@/components/forge-ui/button";
import Card from "@/components/forge-ui/card";
import ConfirmationDialog from "@/components/forge-ui/confirmation_dialog";
import Link from "@/components/forge-ui/link";
import Tag from "@/components/forge-ui/tag";
import { StatusMaintenanceStatus, type StatusMaintenance, type StatusPageComponent, type StatusUpdate } from "@/gen/controlplane/services/status/v1/status_pb";
import { useStatusWrite } from "@/hooks/status-queries";

import { useObsReadOnly } from "../obsReadOnly";
import { EditMaintenanceDialog } from "./MaintenanceDialogs";
import { FormError, MaintenanceStep, UpdateRow, When } from "./StatusBits";
import { HideDialog, PublishDialog, UpdateDialog, type UpdateDialogMode } from "./StatusDialogs";
import { componentNames, draftsOf, formatWindow, mayChangeMaintenance, newerIncident, PUBLIC_DELAY, tsMs } from "./statusModel";

export interface MaintenanceDetailProps {
  maintenance: StatusMaintenance;
  components: readonly StatusPageComponent[];
  canDraft: boolean;
  canPublish: boolean;
  backHref: string;
}

export function MaintenanceDetail({ maintenance: read, components, canDraft, canPublish, backHref }: MaintenanceDetailProps) {
  const [written, setWritten] = useState<StatusMaintenance>();
  const maintenance = newerIncident(read, written) ?? read;
  const { readOnly, reason } = useObsReadOnly();
  const draftable = canDraft && !readOnly;
  const mayChange = mayChangeMaintenance(maintenance, canDraft, canPublish);
  const changeable = mayChange && !readOnly;
  const lockTitle = readOnly ? reason : undefined;

  const [editing, setEditing] = useState<UpdateDialogMode | null>(null);
  const [publishing, setPublishing] = useState<StatusUpdate | null>(null);
  const [hiding, setHiding] = useState<StatusUpdate | null>(null);
  const [discarding, setDiscarding] = useState<StatusUpdate | null>(null);
  const [editingWindow, setEditingWindow] = useState(false);
  const [ending, setEnding] = useState(false);
  const [cancelling, setCancelling] = useState(false);
  const write = useStatusWrite("maintenance");
  const [notice, setNotice] = useState<string | null>(null);

  const done = (next: StatusMaintenance, message?: string) => {
    setWritten(next);
    setEditing(null);
    setPublishing(null);
    setHiding(null);
    setDiscarding(null);
    setEditingWindow(false);
    setNotice(message ?? null);
  };

  const discard = async () => {
    if (!discarding) return;
    const res = await write.run((calls) => calls.discardStatusDraft({ maintenanceId: maintenance.id, expectedRevision: maintenance.revision, updateId: discarding.id }));
    setDiscarding(null);
    if (res?.maintenance) done(res.maintenance, "Draft discarded. It stays in the window's history.");
  };

  const endNow = async () => {
    // The server takes a "now" a little behind its own as now (a client clock's skew).
    const res = await write.run((calls) => calls.updateMaintenance({ maintenanceId: maintenance.id, expectedRevision: maintenance.revision, endsAt: timestampNow() }));
    setEnding(false);
    if (res?.maintenance)
      done(res.maintenance, maintenance.publishedAt ? `Ended. The status page shows it completed ${PUBLIC_DELAY}; publish a Completed update to tell your users.` : "Ended.");
  };

  const cancel = async () => {
    const res = await write.run((calls) => calls.cancelMaintenance({ maintenanceId: maintenance.id, expectedRevision: maintenance.revision }));
    setCancelling(false);
    if (res?.maintenance) done(res.maintenance, maintenance.publishedAt ? `Cancelled. It leaves the status page ${PUBLIC_DELAY}.` : "Cancelled.");
  };

  const names = componentNames(components);
  const covered = maintenance.componentIds.map((id) => names.get(id) ?? id);
  const drafts = draftsOf(maintenance);
  const updates = [...maintenance.updates].reverse();
  const status = maintenance.status;
  const cancelled = status === StatusMaintenanceStatus.CANCELLED;
  const active = status === StatusMaintenanceStatus.SCHEDULED || status === StatusMaintenanceStatus.IN_PROGRESS;
  // A cancel that found the window started: "End now" moves beside the refusal that explains it.
  const endOffered = write.errorKind === "started" && mayChange && status === StatusMaintenanceStatus.IN_PROGRESS;

  return (
    <div className="space-y-4" data-testid="status-maintenance-detail">
      <Link href={backHref} className="inline-flex items-center gap-1 text-ui text-ink-muted hover:text-ink">
        <ArrowLeft className="h-3.5 w-3.5" aria-hidden="true" />
        Status page
      </Link>

      <Card padding="md">
        <div className="flex flex-wrap items-start justify-between gap-3">
          <div className="min-w-0 space-y-1">
            <h2 className="text-section text-ink">{maintenance.title}</h2>
            <div className="flex flex-wrap items-center gap-2 text-meta text-ink-muted">
              <MaintenanceStep maintenance={maintenance} />
              <Tag>{maintenance.public ? "On the public page" : "Not public"}</Tag>
              <span data-testid="status-maintenance-window">{formatWindow(tsMs(maintenance.startsAt), tsMs(maintenance.endsAt))}</span>
              {cancelled && <When ms={tsMs(maintenance.cancelledAt)} label="· Cancelled" />}
            </div>
            <p className="text-meta text-ink-muted" data-testid="status-maintenance-covers">
              {covered.join(", ")}
            </p>
            <p className="text-meta text-ink-muted">
              Scheduled by {maintenance.createdByKind === "agent" ? "an agent" : "a person"}
              {maintenance.createdBy ? ` (${maintenance.createdBy})` : ""}
            </p>
          </div>
          {(canDraft || mayChange) && !cancelled && (
            <div className="flex flex-wrap gap-2">
              {canDraft && (
                <Button variant="secondary" size="sm" disabled={!draftable} title={lockTitle} onClick={() => setEditing({ kind: "new" })} data-testid="status-draft-update">
                  Draft an update
                </Button>
              )}
              {mayChange && active && (
                <Button variant="secondary" size="sm" disabled={!changeable || write.pending} title={lockTitle} onClick={() => setEditingWindow(true)} data-testid="status-maintenance-edit">
                  Edit…
                </Button>
              )}
              {mayChange && status === StatusMaintenanceStatus.IN_PROGRESS && !endOffered && (
                <Button variant="secondary" size="sm" disabled={!changeable || write.pending} title={lockTitle} onClick={() => setEnding(true)} data-testid="status-maintenance-end">
                  End now
                </Button>
              )}
              {mayChange && status === StatusMaintenanceStatus.SCHEDULED && (
                <Button variant="ghost" size="sm" disabled={!changeable || write.pending} title={lockTitle} onClick={() => setCancelling(true)} data-testid="status-maintenance-cancel">
                  Cancel…
                </Button>
              )}
            </div>
          )}
        </div>

        <SilenceNote maintenance={maintenance} />

        {notice && (
          <p role="status" className="mt-3 text-meta text-ink-muted" data-testid="status-write-notice">
            {notice}
          </p>
        )}
        <div className="mt-3 flex flex-wrap items-center gap-2">
          <FormError message={write.error} />
          {endOffered && (
            <Button variant="secondary" size="sm" disabled={!changeable || write.pending} onClick={() => setEnding(true)} data-testid="status-maintenance-end-offer">
              End now
            </Button>
          )}
        </div>
        {maintenance.publishedAt && active && canDraft && !canPublish && (
          <p className="mt-3 text-meta text-ink-muted" data-testid="status-maintenance-publisher-changes">
            This window is published, so a person who may publish (status:publish), signed in to the console in a browser, changes, ends or cancels it.
          </p>
        )}
        {drafts.length > 0 && !canPublish && (
          <p className="mt-3 text-meta text-ink-muted" data-testid="status-awaiting-publish">
            {drafts.length === 1 ? "A draft is" : `${drafts.length} drafts are`} waiting for a person who may publish (status:publish) to publish {drafts.length === 1 ? "it" : "them"} from the console.
          </p>
        )}
      </Card>

      <section aria-label="Updates" className="space-y-2">
        <h3 className="text-ui font-medium text-ink">Updates</h3>
        <ol className="space-y-2">
          {updates.map((update) => (
            <UpdateRow
              key={update.id}
              update={update}
              canDraft={canDraft}
              canPublish={canPublish}
              locked={readOnly || write.pending}
              lockTitle={lockTitle}
              onEdit={() => setEditing({ kind: "edit", update })}
              onDiscard={() => setDiscarding(update)}
              onPublish={() => setPublishing(update)}
              onHide={() => setHiding(update)}
            />
          ))}
        </ol>
      </section>

      <UpdateDialog mode={editing} onClose={() => setEditing(null)} subject={maintenance} onSaved={(next) => done(next, "Draft saved. Nothing is public until it is published.")} />
      <PublishDialog
        update={publishing}
        onClose={() => setPublishing(null)}
        subject={maintenance}
        components={components}
        onPublished={(next) => done(next, `Published. The status page shows it ${PUBLIC_DELAY}.`)}
      />
      <HideDialog update={hiding} onClose={() => setHiding(null)} subject={maintenance} onHidden={(next) => done(next, `Hidden. It leaves the status page ${PUBLIC_DELAY}.`)} />
      <EditMaintenanceDialog
        open={editingWindow}
        onClose={() => setEditingWindow(false)}
        maintenance={maintenance}
        components={components}
        onSaved={(next) => done(next, next.publishedAt ? `Saved. The status page shows the change ${PUBLIC_DELAY}.` : "Saved.")}
      />
      <ConfirmationDialog
        open={!!discarding}
        title="Discard this draft?"
        description="It is never published, and stays in the window's history as discarded."
        confirmLabel="Discard draft"
        variant="danger"
        loading={write.pending}
        onConfirm={() => void discard()}
        onCancel={() => setDiscarding(null)}
      />
      <ConfirmationDialog
        open={ending}
        title="End this maintenance now?"
        description={
          maintenance.publishedAt
            ? "The window ends now: the status page shows it completed, and its alert silence ends. Publish a Completed update to tell your users the work is done."
            : "The window ends now. It is not public."
        }
        confirmLabel="End now"
        cancelLabel="Keep it going"
        variant="warning"
        loading={write.pending}
        onConfirm={() => void endNow()}
        onCancel={() => setEnding(false)}
      />
      <ConfirmationDialog
        open={cancelling}
        title="Cancel this maintenance?"
        description={
          maintenance.publishedAt
            ? "The status page stops showing it, and its alert silence is ended. It stays here, marked cancelled."
            : "It stays here, marked cancelled. It was never public."
        }
        confirmLabel="Cancel maintenance"
        cancelLabel="Keep it"
        variant="danger"
        loading={write.pending}
        onConfirm={() => void cancel()}
        onCancel={() => setCancelling(false)}
      />
    </div>
  );
}

/** Whether the window's uptime alerts are silenced, and why not when making the silence failed. */
function SilenceNote({ maintenance }: { maintenance: StatusMaintenance }) {
  let text: string;
  let warn = false;
  if (maintenance.silenceError) {
    text = `Couldn't silence the uptime alerts: ${maintenance.silenceError}`;
    warn = true;
  } else if (maintenance.silenceId) {
    text = `The uptime alerts of these components are silenced for the window (Alertmanager silence ${maintenance.silenceId}).`;
  } else if (!maintenance.silenceAlerts) {
    text = "Uptime alerts are not silenced during this window.";
  } else if (!maintenance.publishedAt) {
    text = "The uptime alerts of these components are silenced for the window once it is published.";
  } else if (maintenance.status === StatusMaintenanceStatus.SCHEDULED || maintenance.status === StatusMaintenanceStatus.IN_PROGRESS) {
    text = "No alert silence is in force yet.";
  } else {
    text = "The alert silence has ended.";
  }
  return (
    <p className={`mt-3 text-meta ${warn ? "text-warning-ink" : "text-ink-muted"}`} data-testid="status-maintenance-silence-note">
      {text}
    </p>
  );
}
