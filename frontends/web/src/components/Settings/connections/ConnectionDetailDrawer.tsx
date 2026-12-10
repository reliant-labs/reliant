// Copyright (c) 2026 Reliant Labs

/**
 * One connection in detail, opened from its row in Settings → Integrations:
 * a drawer on the right on a wide screen (the list stays in view), a sheet on
 * a phone. Three tabs:
 *
 *   Access     who may use it: workflow grants, and members' agent chats
 *   Requests   the access requests waiting on its administrators
 *   Activity   its use log
 *
 * Who sees what. A connection's administrators (its owner, for a personal
 * one; an owner or admin of its organization, for an org's) get every tab and
 * every action, in a person's session (never an API-key one, which the
 * server refuses). Anyone else gets Activity alone, showing their own uses: the
 * server enforces all of it, and the drawer only stops offering what the
 * server would refuse. Access and Requests exist only for a connection in
 * GRANTS mode (one pinned to hosts); any other is used as before, by its
 * owner and its org's members. If the connection's access mode cannot be
 * read, the drawer says so with a retry rather than guessing a narrower view.
 *
 * Decisions are a person's, made here in their own session; an agent has no
 * path to them.
 */

import { useState } from "react";

import {
  countLabel,
  isPersonSession,
  useConnectionAccessDetail,
  useConnectionGrantRequests,
  usePendingGrantRequests,
} from "@/hooks/connection-access-queries";
import { connectionErrorMessage, type Connection } from "@/hooks/connection-queries";
import { useOrgMemberNames } from "@/hooks/sharing-queries";
import { useAuthIdentity } from "@/lib/auth/use-auth";
import Button from "../../forge-ui/button";
import Card from "../../forge-ui/card";
import Modal from "../../forge-ui/modal";
import Tabs from "../../forge-ui/tabs";
import { ConnectionAccessTab } from "./ConnectionAccessTab";
import { ConnectionActivityTab } from "./ConnectionActivityTab";
import { ConnectionRequestsTab } from "./ConnectionRequestsTab";

export type ConnectionDetailTab = "access" | "requests" | "activity";

/** A person's name by user id: "you" for the viewer, a teammate's from the org roster. */
export function usePersonName(orgId: string | undefined): (userId: string) => string | undefined {
  const me = useAuthIdentity()?.id;
  const names = useOrgMemberNames(orgId || null);
  return (userId: string) => (userId && userId === me ? "you" : names.get(userId));
}

export function ConnectionDetailDrawer({
  open,
  onClose,
  connection,
  label,
  integrationName,
  orgName,
  canAdminister,
  initialTab,
}: {
  open: boolean;
  onClose: () => void;
  connection: Connection;
  /** Its name as the list shows it. */
  label: string;
  integrationName: string;
  /** An org connection's org, for its copy; unset for a personal one. */
  orgName?: string;
  /** The viewer administers it: its owner, or an admin or owner of its org. */
  canAdminister: boolean;
  initialTab?: ConnectionDetailTab;
}) {
  // Decisions are a person's: an API-key session administers nothing here.
  const identity = useAuthIdentity();
  const admin = canAdminister && isPersonSession(identity);
  const detail = useConnectionAccessDetail(connection, open);
  const grantsMode = detail.data?.accessMode === "grants";
  const full = admin && grantsMode;
  const requests = useConnectionGrantRequests(connection, open && full);
  const [chosen, setChosen] = useState<ConnectionDetailTab>(initialTab ?? "access");
  const tab: ConnectionDetailTab = full ? chosen : "activity";
  const personName = usePersonName(connection.ownerKind === "org" ? connection.orgId : undefined);
  // Unknown until read: never stood in for by an empty (or any) list.
  const hosts = detail.data?.allowedHosts ?? null;
  const requestCount = requests.data?.requests.length ?? 0;

  const tabs = full
    ? [
        { id: "access", label: "Access" },
        { id: "requests", label: "Requests", ...(requestCount > 0 ? { badge: countLabel(requestCount, requests.data?.more ?? false) } : {}) },
        { id: "activity", label: "Activity" },
      ]
    : [{ id: "activity", label: "Activity" }];

  return (
    <Modal
      open={open}
      onClose={onClose}
      title={label}
      description={[integrationName, orgName ? `${orgName}'s connection` : "Your connection"].join(" · ")}
      size="xl"
      sheetOnMobile
      // A drawer on the right on a wide screen (the list stays in view behind it); a sheet on a phone.
      overlayClassName="sm:justify-end sm:p-0!"
      className="sm:h-full sm:max-h-none! sm:rounded-none! sm:border-l sm:border-border"
    >
      <div className="space-y-4" data-testid={`connection-detail-${connection.id}`}>
        {hosts && hosts.length > 0 && (
          <p className="flex flex-wrap items-center gap-1.5 text-meta text-muted-foreground" data-testid="connection-hosts">
            Sent only to
            {hosts.map((host) => (
              <code key={host} className="rounded-full border border-border px-2 py-0.5 font-mono text-foreground [overflow-wrap:anywhere]">
                {host}
              </code>
            ))}
          </p>
        )}
        {detail.isSuccess && !grantsMode && (
          <p className="text-meta text-muted-foreground" data-testid="connection-owner-mode">
            {connection.ownerKind === "org"
              ? `Any member of ${orgName ?? "its organization"} may use it in that organization's runs, as before.`
              : "You use it in your own runs."}{" "}
            Per-workflow grants apply to connections pinned to hosts.
          </p>
        )}
        {detail.isLoading ? (
          <p className="text-ui text-muted-foreground" role="status">
            Loading…
          </p>
        ) : detail.isError ? (
          <Card padding="md" role="alert" data-testid="connection-detail-error">
            <p className="text-ui font-medium text-foreground">Could not read who may use {label}.</p>
            <p className="mt-1 text-ui text-muted-foreground">{connectionErrorMessage(detail.error)}</p>
            <Button className="mt-3" variant="outline" size="sm" onClick={() => void detail.refetch()} loading={detail.isFetching}>
              Try again
            </Button>
          </Card>
        ) : (
          <Tabs tabs={tabs} activeTab={tab} onChange={(id) => setChosen(id as ConnectionDetailTab)} ariaLabel={`${label} details`}>
            {(active) =>
              active === "access" ? (
                <ConnectionAccessTab connection={connection} connectionName={label} allowedHosts={hosts} personName={personName} />
              ) : active === "requests" ? (
                <ConnectionRequestsTab connection={connection} connectionName={label} allowedHosts={hosts} personName={personName} />
              ) : (
                <ConnectionActivityTab connection={connection} connectionName={label} canAdminister={admin} personName={personName} />
              )
            }
          </Tabs>
        )}
      </div>
    </Modal>
  );
}

/**
 * A connection's name in its list row, as the button that opens its detail
 * drawer, with a count of the access requests waiting on the viewer when they
 * administer it.
 */
export function ConnectionDetailOpener({
  connection,
  label,
  integrationName,
  orgName,
  canAdminister,
}: {
  connection: Connection;
  label: string;
  integrationName: string;
  orgName?: string;
  canAdminister: boolean;
}) {
  const [open, setOpen] = useState(false);
  const identity = useAuthIdentity();
  const admin = canAdminister && isPersonSession(identity);
  const pending = usePendingGrantRequests({ ask: admin, orgAdminOf: connection.ownerKind === "org" ? connection.orgId : null });
  const waiting = pending.byConnection.get(connection.id) ?? 0;
  const waitingLabel = countLabel(waiting, pending.more);
  return (
    <>
      <button
        type="button"
        onClick={() => setOpen(true)}
        className="truncate rounded-sm text-left text-sm font-medium text-foreground hover:underline focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
        aria-label={`${label}: access and activity`}
        title={label}
        data-testid={`connection-open-${connection.id}`}
      >
        {label}
      </button>
      {waiting > 0 && (
        <button
          type="button"
          onClick={() => setOpen(true)}
          className="rounded-full bg-primary/10 px-2 py-0.5 text-meta font-medium text-primary-ink hover:bg-primary/20 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
          data-testid={`connection-requests-${connection.id}`}
          aria-label={`${label}: ${waitingLabel} access ${waiting === 1 && !pending.more ? "request" : "requests"} waiting`}
        >
          {waiting === 1 && !pending.more ? "1 request" : `${waitingLabel} requests`}
        </button>
      )}
      {/* Mounted while open, so each open starts on the tab that needs the viewer. */}
      {open && (
        <ConnectionDetailDrawer
          open
          onClose={() => setOpen(false)}
          connection={connection}
          label={label}
          integrationName={integrationName}
          orgName={orgName}
          canAdminister={admin}
          initialTab={waiting > 0 ? "requests" : undefined}
        />
      )}
    </>
  );
}
