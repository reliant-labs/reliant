// Copyright (c) 2026 Reliant Labs

/**
 * The card of an agent's status page notice: exactly what becomes public or
 * disappears, and the one button that does it.
 *
 * The text others wrote is shown as plain text, whole: no markdown, links or
 * images. The button asks the control plane for the person's grant and then
 * approves with it (services/controlPlane/status/statusNoticeGrant.ts). It
 * has no keyboard shortcut and is never part of Approve all
 * (lib/approvalCard planApprovalBatch).
 */

import { useId, useMemo, useRef, useState, type ReactNode } from "react";
import { timestampMs, type Timestamp } from "@bufbuild/protobuf/wkt";

import {
  COMPONENT_STATES,
  IMPACT_LABELS,
  MAINTENANCE_LABELS,
  STATUS_LABELS,
  formatWindow,
} from "@/components/Forge/Observability/StatusPage/statusModel";
import { IF_MADE_PUBLIC, PRIVATE_PAGE_NOTE } from "@/components/Forge/Observability/StatusPage/pageAudience";
import { StatusComponentState, type StatusNoticeComponent } from "@/gen/controlplane/services/status/v1/status_pb";
import type { StatusNoticeCard as StatusNoticeCardData } from "@/gen/reliant/v1/approval_pb";
import { useApproveToolRequest, useDenyToolRequest } from "@/hooks/approval-queries";
import { parseStatusNotice, type StatusNotice, type StatusNoticeVerb } from "@/lib/statusNotice";
import { grantRefusal, grantStatusNotice } from "@/services/controlPlane/status/statusNoticeGrant";

import { ApprovalActions } from "./ApprovalActions";

const LABELS: Record<StatusNoticeVerb, { approve: string; deny: string }> = {
  publish: { approve: "Publish", deny: "Don't publish" },
  hide: { approve: "Take down", deny: "Don't take down" },
  cancel: { approve: "Take down", deny: "Don't take down" },
  change: { approve: "Change", deny: "Don't change" },
  end: { approve: "End now", deny: "Don't end" },
};

/**
 * What the button does. A window may be changed or cancelled before it is
 * published, so nothing here says the page shows it now.
 */
function effect({ verb, shown }: StatusNotice): string {
  const where = shown.pagePublic ? "the public status page" : "the status page";
  // Who sees what goes up; nothing to warn of when something comes down.
  const private_ = shown.pagePublic ? "" : ` ${PRIVATE_PAGE_NOTE} ${IF_MADE_PUBLIC}`;
  switch (verb) {
    case "publish":
      return `This text goes on ${where}.${private_}`;
    case "hide":
      return `This text is taken off ${where}. The record keeps it.`;
    case "cancel":
      return `The maintenance window is cancelled. ${shown.pagePublic ? "The public status page" : "The status page"} won't show it.`;
    case "change":
      return `The maintenance window changes as shown below. If it is published, ${where} shows the change.${private_}`;
    case "end":
      return `The maintenance window ends when you approve. If it is published, ${where} shows that.${private_}`;
  }
}

const componentName = (c: StatusNoticeComponent) => c.name || `${c.id} (no longer declared)`;

const componentList = (components: readonly StatusNoticeComponent[]) =>
  components.map(componentName).sort().join(", ") || "None named";

const alerts = (silenced: boolean) => (silenced ? "Silenced for these components during the window" : "Not silenced");

const windowTimes = (start?: Timestamp, end?: Timestamp) =>
  formatWindow(start ? timestampMs(start) : null, end ? timestampMs(end) : null) || "No times set";

/** As formatWindow writes a window's times, with the zone. */
const START: Intl.DateTimeFormatOptions = { month: "short", day: "numeric", hour: "2-digit", minute: "2-digit", hour12: false, timeZoneName: "short" };

const endingNow = (start?: Timestamp) =>
  `${start ? new Date(timestampMs(start)).toLocaleString(undefined, START) : "Its start"} – when you approve`;

/** The states a person set by hand that the page will show. */
function handSet({ shown }: StatusNotice): StatusNoticeComponent[] {
  const byId = new Map([...shown.components, ...(shown.after?.components ?? [])].map((c) => [c.id, c]));
  return [...byId.values()].filter((c) => c.overrideState !== StatusComponentState.UNSPECIFIED);
}

function Field({ label, children }: { label: string; children: ReactNode }) {
  return (
    <div className="grid grid-cols-[7rem_1fr] gap-x-3 gap-y-0.5 max-sm:grid-cols-1">
      <dt className="text-meta text-muted-foreground">{label}</dt>
      <dd className="min-w-0 break-words text-ui text-foreground">{children}</dd>
    </div>
  );
}

/** A field of a window, with what it becomes when the change touches it. */
function Changed({ label, now, after }: { label: string; now: string; after?: string }) {
  if (after === undefined || after === now) return <Field label={label}>{now}</Field>;
  return (
    <Field label={label}>
      <span className="block text-muted-foreground">Now: {now}</span>
      <span className="block font-medium">After: {after}</span>
    </Field>
  );
}

function Notice({ notice }: { notice: StatusNotice }) {
  const textId = useId();
  const { shown, request } = notice;
  const after = shown.after;
  const isWindow = !!request.maintenanceId;
  // Published or taken down, the step is the update's; else the window's now.
  const ofUpdate = notice.verb === "publish" || notice.verb === "hide";
  return (
    <>
      <p className="text-ui text-foreground">{effect(notice)}</p>
      {handSet(notice).map((c) => (
        <p key={c.id} className="text-ui text-warning-ink">
          The page will also show {componentName(c)} as {COMPONENT_STATES[c.overrideState].label}: a person set that by hand.
        </p>
      ))}
      <dl className="space-y-1.5">
        <Field label="Status page">
          <span className="block">
            {shown.pageTitle} · {shown.pagePublic ? "Public" : "Private"}
          </span>
          <span className="block break-all font-mono text-meta text-muted-foreground">{shown.pageUrl || "No address yet"}</span>
        </Field>
        <Changed label={isWindow ? "Maintenance" : "Incident"} now={shown.title} after={after?.title} />
        {isWindow ? (
          <Field label={ofUpdate ? "Step" : "Status"}>{MAINTENANCE_LABELS[shown.maintenanceStatus]}</Field>
        ) : (
          <>
            <Field label="Step">{STATUS_LABELS[shown.status]}</Field>
            <Field label="Impact">{IMPACT_LABELS[shown.impact]}</Field>
          </>
        )}
        <Changed label="Components" now={componentList(shown.components)} after={after && componentList(after.components)} />
        {isWindow && (
          <>
            <Changed
              label="When"
              now={windowTimes(shown.startsAt, shown.endsAt)}
              after={after && (after.endsNow ? endingNow(after.startsAt) : windowTimes(after.startsAt, after.endsAt))}
            />
            <Changed label="Alerts" now={alerts(shown.silenceAlerts)} after={after && alerts(after.silenceAlerts)} />
          </>
        )}
        {request.hideReason && (
          <Field label="Reason">
            <span className="whitespace-pre-wrap">{request.hideReason}</span>
          </Field>
        )}
      </dl>
      {shown.body && (
        <div className="space-y-1">
          <p id={textId} className="text-meta text-muted-foreground">
            Text
          </p>
          <p
            aria-labelledby={textId}
            className="whitespace-pre-wrap break-words rounded-md border border-border-subtle bg-background px-3 py-2 text-ui text-foreground"
          >
            {shown.body}
          </p>
        </div>
      )}
    </>
  );
}

const DENY_CLASS =
  "min-h-[44px] rounded-lg px-4 text-ui font-medium text-muted-foreground transition-colors hover:bg-foreground/5 hover:text-foreground focus:outline-none focus-visible:ring-2 focus-visible:ring-ring";

export function StatusNoticeCard({
  chatId,
  approvalId,
  title,
  card,
}: {
  chatId: string | undefined;
  approvalId: string;
  title: string;
  card: StatusNoticeCardData;
}) {
  const notice = useMemo(() => parseStatusNotice(card.grantRequestJson), [card.grantRequestJson]);
  const approve = useApproveToolRequest(chatId);
  const deny = useDenyToolRequest(chatId);
  const [busy, setBusy] = useState(false);
  const [refused, setRefused] = useState<string | null>(null);
  // Two clicks in one tick must not ask for two grants.
  const sending = useRef(false);
  const decline = () => deny.mutate({ requestId: approvalId });

  const act = async (shown: StatusNotice) => {
    if (sending.current) return;
    sending.current = true;
    setBusy(true);
    setRefused(null);
    try {
      const grantId = await grantStatusNotice(shown.request);
      // A failed Approve puts the card back, and the transport reports it.
      approve.mutate({ requestId: approvalId, statusNoticeGrantId: grantId });
    } catch (err) {
      setRefused(grantRefusal(err));
    } finally {
      sending.current = false;
      setBusy(false);
    }
  };

  return (
    <div className="space-y-3" data-testid="status-notice-card">
      <p className="text-ui font-medium text-foreground">{title}</p>
      {notice ? (
        <>
          <Notice notice={notice} />
          {refused && (
            <p className="text-ui text-warning-ink" role="alert">
              {refused}
            </p>
          )}
          <ApprovalActions
            compact
            approveLabel={LABELS[notice.verb].approve}
            denyLabel={LABELS[notice.verb].deny}
            disabled={busy || approve.isPending || deny.isPending}
            onApprove={() => void act(notice)}
            onDeny={decline}
          />
        </>
      ) : (
        <>
          <p className="text-ui text-warning-ink">
            This version of Reliant can't show everything this would change, so it can't approve it. Update Reliant, or decline it.
          </p>
          <button type="button" className={DENY_CLASS} disabled={deny.isPending} onClick={decline}>
            Decline
          </button>
        </>
      )}
    </div>
  );
}
