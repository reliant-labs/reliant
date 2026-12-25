// Copyright (c) 2026 Reliant Labs

import { useEffect } from "react";
import { CircleX, TriangleAlert } from "lucide-react";
import { toast } from "sonner";

import { runtimeFixtures } from "@/lib/fixturesConfig";
import { useSurface } from "@/lib/surfaceContext";
import {
  clearStatusDismissed,
  dismissedStatusKey,
  rememberStatusDismissed,
  statusNoticeFor,
  watchSystemStatus,
  type StatusComponent,
  type StatusNotice,
  type StatusSummary,
} from "@/lib/systemStatus";
import {
  fetchStatusSummary,
  openStatusPage,
  systemStatusLinks,
  type SystemStatusLinks,
} from "@/services/controlPlane/systemStatus";

export const SYSTEM_STATUS_TOAST_ID = "system-status";

/** The state as an icon and a word, never colour alone. */
function ComponentState({ component }: { component: StatusComponent }) {
  const outage = component.status === "outage";
  const Icon = outage ? CircleX : TriangleAlert;
  return (
    <li className="flex items-center gap-1.5" data-testid={`system-status-component-${component.id}`}>
      <Icon className="size-3.5 shrink-0" aria-hidden="true" />
      <span>
        {component.name}: {outage ? "Outage" : "Degraded"}
      </span>
    </li>
  );
}

function NoticeBody({ notice }: { notice: StatusNotice }) {
  const incident = notice.postedIncidents[0];
  return (
    <div className="space-y-1.5" data-testid="system-status-notice">
      {incident?.latestUpdate && <p>{incident.latestUpdate}</p>}
      {notice.affected.length > 0 ? (
        <ul className="space-y-0.5" aria-label="Affected services">
          {notice.affected.map((component) => (
            <ComponentState key={component.id} component={component} />
          ))}
        </ul>
      ) : (
        !incident && <p>Some Reliant services are not working normally.</p>
      )}
    </div>
  );
}

function titleFor(notice: StatusNotice): string {
  const [incident, ...more] = notice.postedIncidents;
  if (incident) return more.length > 0 ? `${incident.title} (and ${more.length} more)` : incident.title;
  return notice.severity === "outage" ? "Service outage" : "Service degraded";
}

/**
 * Tells the person when the managed service is degraded or down, from the
 * control plane's public status summary (lib/systemStatus.ts), and links the
 * status page. Renders nothing itself: the notice is a persistent toast (the
 * app-wide, non-blocking pattern NewBuildPrompt uses), so it never moves the
 * page under it, and it shows on every route, the sign-in screen included.
 *
 * - Only where there is a status page: a control plane and STATUS_PAGE_URL
 *   (services/controlPlane/systemStatus.ts). Never in fixture mode, whose
 *   page reaches no backend, and never on an embedded surface.
 * - "unknown" is not an outage: no notice.
 * - Dismissed, it stays dismissed for that state (remembered across reloads)
 *   and comes back when the state changes; it goes away by itself when the
 *   service recovers.
 * - A failed or unreadable read changes nothing and logs nothing.
 *
 * Mounted once, in RootShell.
 */
export function SystemStatusWatch({
  links = systemStatusLinks(),
  fetchSummary = fetchStatusSummary,
}: {
  links?: SystemStatusLinks | null;
  fetchSummary?: (summaryUrl: string) => Promise<StatusSummary | null>;
}) {
  const surface = useSurface();
  const pageUrl = links?.pageUrl;
  const summaryUrl = links?.summaryUrl;

  useEffect(() => {
    if (!pageUrl || !summaryUrl || surface === "embed" || runtimeFixtures()) return;

    // The notice on screen; `byWatch` marks a dismissal this watch made itself
    // (recovered, unmounted), which is not the person's and is not remembered.
    // sonner reports both kinds to onDismiss, after the fact.
    let current: { key: string; byWatch: boolean } | null = null;

    const hide = () => {
      if (!current) return;
      current.byWatch = true;
      current = null;
      toast.dismiss(SYSTEM_STATUS_TOAST_ID);
    };

    const show = (notice: StatusNotice) => {
      const shown = { key: notice.key, byWatch: false };
      current = shown;
      const raise = notice.severity === "outage" ? toast.error : toast.warning;
      raise(titleFor(notice), {
        id: SYSTEM_STATUS_TOAST_ID,
        duration: Infinity,
        description: <NoticeBody notice={notice} />,
        action: {
          label: "System status",
          onClick: (event) => {
            // Keep the notice: opening the page is not dismissing it.
            event.preventDefault();
            openStatusPage(pageUrl);
          },
        },
        onDismiss: () => {
          if (current === shown) current = null;
          if (!shown.byWatch) rememberStatusDismissed(shown.key);
        },
      });
    };

    const stop = watchSystemStatus({
      fetchSummary: () => fetchSummary(summaryUrl),
      onSummary: (summary) => {
        const notice = statusNoticeFor(summary);
        if (!notice && summary.status === "operational" && summary.components.every((c) => c.status === "operational")) {
          clearStatusDismissed();
        }
        if (!notice || notice.key === dismissedStatusKey()) {
          hide();
          return;
        }
        if (current?.key !== notice.key) show(notice);
      },
    });

    return () => {
      stop();
      hide();
    };
  }, [pageUrl, summaryUrl, fetchSummary, surface]);

  return null;
}
