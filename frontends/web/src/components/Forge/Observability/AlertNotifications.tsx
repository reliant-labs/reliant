// Copyright (c) 2025 Reliant Labs

/**
 * The in-app notifications bell: what the `reliant-inapp` receiver delivered
 * to this organization, the most recently delivered first, with an unread
 * count. Each item is one inbox entry: one Alertmanager notification group
 * from firing to resolved, its alerts listed under it. A repeat delivery
 * updates the entry rather than adding one, and makes it unread again only
 * when it brings an alert that was not firing.
 *
 * Notifications are org-wide (a route in any environment can deliver here), so
 * the list is not narrowed by the environments in view. Any member may mark
 * them read. Until alerting runs for the org there is nothing to deliver, and
 * the bell is not shown at all rather than sitting at zero forever.
 */

import { useState } from "react";
import { Bell, CheckCheck, ChevronDown, ChevronRight } from "lucide-react";

import { useAlertingWriteOptions, useNotifications } from "@/hooks/observability-queries";
import { useMarkNotificationsRead } from "@/hooks/controlplane/alerting-service-hooks_gen";
import type { Notification, NotificationAlert } from "@/services/controlPlane/observability/alertingTypes";
import { cn } from "@/lib/utils";

import { SeverityChip } from "./AlertsView";
import { formatAgo, formatTimestamp } from "./format";
import { Popover } from "./ObsScopeBar";

export interface AlertNotificationsProps {
  orgId: string;
  /** Environment id → name, for the ones this place knows. */
  envName: (id: string) => string | undefined;
  onOpenAlerts: () => void;
}

export function AlertNotifications({ orgId, envName, onOpenAlerts }: AlertNotificationsProps) {
  const [open, setOpen] = useState(false);
  const notifications = useNotifications(orgId);
  const mark = useMarkNotificationsRead(useAlertingWriteOptions(orgId));
  if (!notifications.data) return null;
  const { unread, notifications: list } = notifications.data;

  return (
    <Popover
      label="Alert notifications"
      open={open}
      onOpenChange={setOpen}
      testId="obs-notifications"
      triggerLabel={unread ? `Alert notifications, ${unread} unread` : "Alert notifications"}
      triggerClassName="relative inline-flex h-8 min-h-[32px] w-8 min-w-[32px] touch:h-11 touch:w-11 items-center justify-center rounded-md text-ink-muted transition-colors hover:bg-ink/5 hover:text-ink focus:outline-none focus-visible:ring-2 focus-visible:ring-ring"
      panelClassName="right-0 w-96 max-w-[calc(100vw-2rem)]"
      trigger={
        <>
          <Bell className="h-4 w-4" aria-hidden="true" />
          {unread > 0 && (
            <span
              className="absolute -right-0.5 -top-0.5 min-w-[1.1rem] rounded-full bg-danger px-1 text-center text-meta font-semibold leading-[1.1rem] text-on-danger tabular-nums"
              data-testid="obs-notifications-unread"
            >
              {unread > 99 ? "99+" : unread}
            </span>
          )}
        </>
      }
    >
      <div className="flex items-center justify-between gap-2 px-1 pb-2">
        <h3 className="text-sm font-medium text-ink">Notifications</h3>
        {unread > 0 && (
          <button
            type="button"
            onClick={() => mark.mutate({ orgId, ids: [] })}
            disabled={mark.isPending}
            className="inline-flex items-center gap-1 rounded-sm text-xs text-primary-ink underline-offset-2 hover:underline focus:outline-none focus-visible:ring-2 focus-visible:ring-ring disabled:opacity-60"
            data-testid="obs-notifications-mark-all"
          >
            <CheckCheck className="h-3.5 w-3.5" aria-hidden="true" />
            Mark all read
          </button>
        )}
      </div>
      {list.length === 0 ? (
        <p className="px-1 py-4 text-center text-xs text-ink-muted" data-testid="obs-notifications-none">
          Nothing has been delivered in-app yet. Alerts routed to <code className="font-mono">reliant-inapp</code> show up here.
        </p>
      ) : (
        <ul className="-mx-2 max-h-96 divide-y divide-border/60 overflow-y-auto border-y border-border/60">
          {list.map((n) => (
            <NotificationItem key={n.id} notification={n} env={envName(n.envId)} onRead={() => mark.mutate({ orgId, ids: [n.id] })} />
          ))}
        </ul>
      )}
      <div className="px-1 pt-2">
        <button
          type="button"
          onClick={() => {
            setOpen(false);
            onOpenAlerts();
          }}
          className="rounded-sm text-xs text-primary-ink underline-offset-2 hover:underline focus:outline-none focus-visible:ring-2 focus-visible:ring-ring"
          data-testid="obs-notifications-open-alerts"
        >
          See what is firing
        </button>
      </div>
    </Popover>
  );
}

function NotificationItem({ notification: n, env, onRead }: { notification: Notification; env: string | undefined; onRead: () => void }) {
  const [expanded, setExpanded] = useState(false);
  const grouped = n.alerts.length > 1 || n.truncatedAlerts > 0;
  const summary = entrySummary(n);
  return (
    <li className={cn("flex items-start gap-2 px-3 py-2.5", !n.read && "bg-primary/5")} data-testid={`obs-notification-${n.id}`} data-read={n.read}>
      <span
        className={cn("mt-1.5 h-2 w-2 shrink-0 rounded-full", n.read ? "bg-transparent" : n.status === "firing" ? "bg-danger" : "bg-success")}
        aria-hidden="true"
      />
      <div className="min-w-0 flex-1 space-y-0.5">
        <div className="flex flex-wrap items-center gap-1.5">
          <span className={cn("text-meta font-medium", n.status === "firing" ? "text-danger-ink" : "text-success-ink")}>
            {n.status}
          </span>
          <span className="font-mono text-xs font-medium text-ink">{n.alertname}</span>
          <SeverityChip severity={n.severity} />
          {env && <span className="font-mono text-meta text-ink-muted">{env}</span>}
        </div>
        {summary && <p className="text-xs text-ink">{summary}</p>}
        <p className="text-meta text-ink-muted" title={formatTimestamp(n.receivedAtMs)}>
          {formatAgo(n.receivedAtMs)}
          {n.deliveryCount > 1 && (
            <span data-testid={`obs-notification-seen-${n.id}`}>
              {" "}
              · first <span title={formatTimestamp(n.firstReceivedAtMs)}>{formatAgo(n.firstReceivedAtMs)}</span> · {n.deliveryCount} deliveries
            </span>
          )}
        </p>
        {grouped && (
          <>
            <button
              type="button"
              onClick={() => setExpanded((v) => !v)}
              aria-expanded={expanded}
              className="inline-flex items-center gap-0.5 rounded-sm text-meta text-ink-muted underline-offset-2 hover:text-ink hover:underline focus:outline-none focus-visible:ring-2 focus-visible:ring-ring"
              data-testid={`obs-notification-toggle-${n.id}`}
            >
              {expanded ? <ChevronDown className="h-3 w-3" aria-hidden="true" /> : <ChevronRight className="h-3 w-3" aria-hidden="true" />}
              {expanded ? "Hide alerts" : `Show ${alertCount(n)} alerts`}
            </button>
            {expanded && (
              <ul className="space-y-1 pt-1" data-testid={`obs-notification-alerts-${n.id}`}>
                {n.alerts.map((a, i) => (
                  <AlertLine key={a.fingerprint || i} alert={a} entry={n} />
                ))}
                {n.truncatedAlerts > 0 && <li className="text-meta text-ink-muted">and {n.truncatedAlerts} more not listed</li>}
              </ul>
            )}
          </>
        )}
      </div>
      {!n.read && (
        <button
          type="button"
          onClick={onRead}
          className="shrink-0 rounded-sm text-meta text-ink-muted underline-offset-2 hover:text-ink hover:underline focus:outline-none focus-visible:ring-2 focus-visible:ring-ring"
          aria-label={`Mark ${n.alertname} read`}
          data-testid={`obs-notification-read-${n.id}`}
        >
          Mark read
        </button>
      )}
    </li>
  );
}

/** One alert of an entry: its status, and what tells it apart from the others (its summary, else the labels it does not share). */
function AlertLine({ alert: a, entry }: { alert: NotificationAlert; entry: Notification }) {
  const own = Object.entries(a.labels).filter(([k, v]) => entry.labels[k] !== v && k !== "alertname" && k !== "severity");
  const text = a.annotations.summary || a.annotations.description || own.map(([k, v]) => `${k}=${v}`).join(" ");
  return (
    <li className="flex items-start gap-1.5 text-xs text-ink">
      <span className={cn("mt-1.5 h-1.5 w-1.5 shrink-0 rounded-full", a.status === "firing" ? "bg-danger" : "bg-success")} aria-label={a.status} role="img" />
      <span className="min-w-0 break-words">
        {a.alertname !== entry.alertname && <span className="font-mono font-medium">{a.alertname} </span>}
        {text || a.fingerprint}
      </span>
    </li>
  );
}

function alertCount(n: Notification): number {
  return n.alerts.length + n.truncatedAlerts;
}

/** The line under an entry's name: the summary its alerts share, a lone alert's own, else how many fire. */
function entrySummary(n: Notification): string {
  const shared = n.annotations.summary || n.annotations.description;
  if (shared) return shared;
  if (alertCount(n) === 1) return n.alerts[0]?.annotations.summary || n.alerts[0]?.annotations.description || "";
  const firing = n.alerts.filter((a) => a.status === "firing").length;
  const total = alertCount(n);
  return firing === 0 || n.status === "resolved" ? `${total} alerts, all resolved` : `${total} alerts, ${firing} firing`;
}
