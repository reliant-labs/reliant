// Copyright (c) 2025 Reliant Labs

/**
 * THE IDENTITY TAB: the sign-in service (a managed Zitadel instance) Reliant
 * runs for a deployed environment — its status, its users, their roles.
 *
 * It reads only the control plane (controlplane.v1.IdentityService) and needs
 * no daemon, like Overview and Observability.
 *
 * ── STATES, AND WHY EACH IS DESIGNED RATHER THAN AN ERROR ───────────────────
 *
 *   not enabled   Unavailable: this control plane does not run identity
 *                 management yet (prod, until the reconciler's internal API is
 *                 switched on). A fact about the platform, not a fault: no
 *                 toast, no retry.
 *   none          the environment declares no identity. Says how to declare one.
 *   refused       its declaration was refused on the reconciler's last sweep;
 *                 the server's reason is the remedy.
 *   pending       it declares one and the reconciler has not created it yet.
 *   no shape      the control plane holds no deployed shape for it, so it
 *                 cannot tell whether it declares one.
 *   denied        not a member of the org.
 *   error         anything else, with the server's words and a retry.
 *
 * WHO MAY CHANGE WHAT. Any member may read; the verbs that change users need
 * the org admin role. The status says which the caller is (callerCanManage),
 * and a member sees no controls they would be refused — the server checks
 * every call again, so this is a courtesy, not the control.
 *
 * EMAIL IS NOT ASSUMED. An instance sends mail only when its environment
 * declares smtp (`mailDelivery`). Without it the tab says so, and every verb
 * that would have emailed someone offers a one-time link to hand over instead
 * (IdentityPasswordCodeDialog) rather than pretending a message went out.
 *
 * A LOCAL environment runs forge's dev IdP on the developer's machine. It
 * reports nothing to the control plane, so the tab says so plainly instead of
 * inventing a status.
 */

import { useContext, useState, type ReactNode } from "react";
import { AlertTriangle, ArrowRight, Download, Fingerprint, KeyRound, Laptop, Lock, ShieldOff, Users as UsersIcon } from "lucide-react";

import Badge from "@/components/forge-ui/badge";
import Link from "@/components/forge-ui/link";
import { CardInset } from "@/components/forge-ui/card";
import SkeletonLoader from "@/components/forge-ui/skeleton_loader";
import Card from "@/components/forge-ui/card";
import Button from "@/components/forge-ui/button";
import { useRequestExport } from "@/hooks/controlplane/identity-service-hooks_gen";
import { useIdentityExportURL, useIdentityOrg, useIdentityStatus, useIdentityWriteOptions } from "@/hooks/identity-queries";
import {
  toIdentityExportURL,
  type IdentityApp,
  type IdentityDeliveryState,
  type IdentityEnvironmentRef,
  type IdentityExportURL,
  type IdentityState,
  type IdentityStatus,
} from "@/services/controlPlane/identity/api";
import { identityErrorKind, identityErrorMessage } from "@/services/controlPlane/identity/errors";
import type { LiveEnv } from "@/services/forge/live";
import type { EnvLifecycle } from "@/services/forge/roster";
import { cn } from "@/lib/utils";

import { SEGMENTED, segmentTone } from "../controlStyles";
import { ForgeConsoleContext } from "../Console/consoleContext";
import { formatAgo, formatIn } from "../Observability/format";
import { useObsReadOnly } from "../Observability/obsReadOnly";
import { Panel } from "./EnvTabPanels";
import { IdentityUsers, type IdentityInstance } from "./IdentityUsers";
import DataTable, { type DataTableColumn } from "@/components/forge-ui/data_table";

export interface IdentityTabProps {
  envName: string;
  lifecycle: EnvLifecycle;
  live: LiveEnv | null;
  liveLoading: boolean;
  /**
   * "tab" (default): the environment page's Identity tab, one column, with a
   * link to the project's Users page. "page": the Users page itself
   * (Users/UsersPage.tsx) — the people first, the sign-in service beside them.
   * "users" / "service": the Auth page's two tabs (Users/AuthPage.tsx, U6d) —
   * the people alone, or the sign-in service (issuer, applications, export) alone.
   */
  layout?: IdentityLayout;
}

export type IdentityLayout = "tab" | "page" | "users" | "service";

export function IdentityTab({ envName, lifecycle, live, liveLoading, layout = "tab" }: IdentityTabProps) {
  if (lifecycle === "local") return <LocalIdentity envName={envName} />;
  if (liveLoading && !live) return <IdentitySkeleton />;
  if (!live) {
    return (
      <p className="text-sm text-ink-muted" data-testid="identity-unregistered">
        Reliant has no record of <span className="font-mono text-ink">{envName}</span>, so it runs no sign-in service
        for it. Register it from Overview.
      </p>
    );
  }
  return <DeployedIdentity envId={live.id} envName={envName} layout={layout} />;
}

function DeployedIdentity({
  envId,
  envName,
  layout,
}: {
  envId: string;
  envName: string;
  layout: IdentityLayout;
}) {
  const org = useIdentityOrg();
  const status = useIdentityStatus(org.orgId, envId);

  const error = org.error ?? status.error;
  if (error) {
    switch (identityErrorKind(error)) {
      case "not-enabled":
        return <NotEnabled envName={envName} />;
      case "denied":
        return (
          <Frame icon={<ShieldOff className="h-4 w-4" />} title="You can't view this environment's identity" testId="identity-denied">
            <p>
              Only members of the organization that owns <span className="font-mono text-ink">{envName}</span> can.
              Ask an organization admin to add you.
            </p>
          </Frame>
        );
      default:
        return (
          <Frame
            icon={<AlertTriangle className="h-4 w-4" />}
            title="Couldn't load this environment's identity"
            testId="identity-error"
            tone="bad"
          >
            {identityErrorMessage(error) && <p className="font-mono">{identityErrorMessage(error)}</p>}
            <div>
              <Button variant="outline" size="sm" onClick={() => void status.refetch()} loading={status.isFetching}>
                Try again
              </Button>
            </div>
          </Frame>
        );
    }
  }
  if (org.isLoading || (!status.data && (status.isLoading || !!org.orgId))) return <IdentitySkeleton />;
  if (!org.orgId) {
    return (
      <Frame icon={<Fingerprint className="h-4 w-4" />} title="Your organization is still being set up" testId="identity-no-org">
        <p>Identity is managed per organization. Once yours is ready, this environment&apos;s sign-in service shows here.</p>
      </Frame>
    );
  }

  const s = status.data as IdentityStatus;
  if (!s.hasInstance) {
    if (s.refused) {
      return (
        <Frame
          icon={<AlertTriangle className="h-4 w-4" />}
          title="Reliant refused this environment's identity declaration"
          testId="identity-refused"
          tone="bad"
        >
          <p className="font-mono text-ink">{s.refused}</p>
          <p>Fix the declaration and deploy again; the next pass picks it up.</p>
        </Frame>
      );
    }
    if (s.notEnabledReason === "pending") {
      return (
        <Frame icon={<Fingerprint className="h-4 w-4" />} title={`Creating ${envName}'s sign-in service`} testId="identity-pending">
          <p>
            {envName} declares a managed identity and Reliant hasn&apos;t created it yet; it does on its next pass, usually within
            a minute. Its issuer, users and roles show here once it exists.
          </p>
        </Frame>
      );
    }
    if (s.notEnabledReason === "no-shape") {
      return (
        <Frame icon={<Fingerprint className="h-4 w-4" />} title={`Reliant can't tell yet whether ${envName} declares an identity`} testId="identity-no-shape">
          <p>{s.notEnabledMessage || "It has no deployed shape yet. Deploy it, and its identity (if it declares one) shows here."}</p>
        </Frame>
      );
    }
    return <ManagedIdentityIntro envName={envName} />;
  }

  const readOnlyNote = !s.callerCanManage && <ReadOnlyNote />;

  if (layout === "users") {
    return (
      <div className="space-y-4" data-testid="identity-tab" data-layout="users">
        {readOnlyNote}
        <IdentityUsers orgId={org.orgId} envId={envId} envName={envName} status={s} />
      </div>
    );
  }
  // The one sign-in service, through the switcher a set's several use (ServicePanels).
  const instances = [{ envId, app: "", status: s }];
  if (layout === "service") {
    return (
      <div className="space-y-4" data-testid="identity-tab" data-layout="service">
        <ServicePanels orgId={org.orgId} instances={instances} />
      </div>
    );
  }

  if (layout === "page") {
    // The people are the page; the sign-in service that holds them sits beside
    // them on a wide screen and after them on a narrow one.
    return (
      <div className="space-y-4" data-testid="identity-tab">
        {readOnlyNote}
        <div className="grid grid-cols-1 items-start gap-4 xl:grid-cols-[minmax(0,1fr)_24rem]">
          <div className="min-w-0 space-y-4">
            <IdentityUsers orgId={org.orgId} envId={envId} envName={envName} status={s} />
          </div>
          <div className="min-w-0 space-y-4">
            <ServicePanels orgId={org.orgId} instances={instances} narrow />
          </div>
        </div>
      </div>
    );
  }

  return (
    <div className="space-y-4" data-testid="identity-tab">
      <UsersPageLink envName={envName} />
      {readOnlyNote}
      <ServicePanels orgId={org.orgId} instances={instances} users={<IdentityUsers orgId={org.orgId} envId={envId} envName={envName} status={s} />} />
    </div>
  );
}

function ReadOnlyNote() {
  return (
    <p className="inline-flex items-center gap-1.5 text-xs text-ink-muted" role="status" data-testid="identity-read-only">
      <Lock className="h-3 w-3" aria-hidden="true" />
      You can view this environment&apos;s users. Inviting and changing them needs an organization admin.
    </p>
  );
}

/**
 * A set of apps' environment (hooks/appSet.tsx) where several members run a
 * sign-in service of their own: the same layouts, with the people as ONE list
 * across them (IdentityUsers `instances`: each row's verbs on its own
 * instance, Invite asks which app). The sign-in service panel (issuer,
 * applications, export) is the one the instance switcher chose
 * (ServicePanels), as for an environment with one: each really has its own
 * issuer, and the page shows one at a time.
 */
export function MergedIdentity({ instances, envName, layout = "tab" }: { instances: readonly IdentityInstance[]; envName: string; layout?: IdentityLayout }) {
  const org = useIdentityOrg();
  if (org.isLoading || !org.orgId || instances.length === 0) return <IdentitySkeleton />;
  const lead = instances[0]!;
  const readOnlyNote = !instances.some((instance) => instance.status.callerCanManage) && <ReadOnlyNote />;
  const users = <IdentityUsers orgId={org.orgId} envId={lead.envId} envName={envName} status={lead.status} instances={instances} />;
  const panels = (narrow: boolean, between?: ReactNode) => <ServicePanels orgId={org.orgId!} instances={instances} narrow={narrow} users={between} />;
  if (layout === "users") {
    return (
      <div className="space-y-4" data-testid="identity-tab" data-layout="users">
        {readOnlyNote}
        {users}
      </div>
    );
  }
  if (layout === "service") {
    return (
      <div className="space-y-4" data-testid="identity-tab" data-layout="service">
        {panels(false)}
      </div>
    );
  }
  if (layout === "page") {
    return (
      <div className="space-y-4" data-testid="identity-tab">
        {readOnlyNote}
        <div className="grid grid-cols-1 items-start gap-4 xl:grid-cols-[minmax(0,1fr)_24rem]">
          <div className="min-w-0 space-y-4">{users}</div>
          <div className="min-w-0 space-y-4">{panels(true)}</div>
        </div>
      </div>
    );
  }
  return (
    <div className="space-y-4" data-testid="identity-tab">
      <UsersPageLink envName={envName} />
      {readOnlyNote}
      {panels(false, users)}
    </div>
  );
}

/** Each instance's name in the switcher: its issuer's host (each sign-in service has its own), `app/host` where two apps' share one. */
export function instanceLabels(instances: readonly IdentityInstance[]): string[] {
  const host = (instance: IdentityInstance) => {
    try {
      return new URL(instance.status.issuer).host;
    } catch {
      return instance.status.domain || instance.status.issuer || instance.app || instance.envId;
    }
  };
  const hosts = instances.map(host);
  return hosts.map((name, i) => (instances[i]!.app && hosts.some((other, j) => j !== i && other === name && instances[j]!.app !== instances[i]!.app) ? `${instances[i]!.app}/${name}` : name));
}

/**
 * THE SIGN-IN SERVICE, SWITCHED (owner: one panel, switched, never one per
 * instance). Its state, issuer and applications (StatusPanel) and its export
 * (ExportPanel) for ONE instance: with several (a set of apps' environment,
 * or any environment the platform ever gives more than one), a switcher of
 * every instance above it, each named by its issuer, and the chosen one's
 * panels; with one, its panels alone. `users`: the people, drawn between the
 * status and the export in the one-column layout.
 */
function ServicePanels({ orgId, instances, narrow = false, users }: { orgId: string; instances: readonly IdentityInstance[]; narrow?: boolean; users?: ReactNode }) {
  const [chosen, setChosen] = useState(instances[0]?.envId ?? "");
  const labels = instanceLabels(instances);
  const index = Math.max(0, instances.findIndex((instance) => instance.envId === chosen));
  const current = instances[index];
  if (!current) return null;
  return (
    <>
      {instances.length > 1 && (
        <div role="radiogroup" aria-label="Sign-in service" className={cn(SEGMENTED, "max-w-full flex-wrap")} data-testid="identity-instances">
          {instances.map((instance, i) => {
            const on = i === index;
            return (
              <button
                key={instance.envId}
                type="button"
                role="radio"
                aria-checked={on}
                title={instance.status.issuer}
                onClick={() => setChosen(instance.envId)}
                data-testid={`identity-instance-${labels[i]}`}
                className={cn("inline-flex min-h-[44px] min-w-[44px] max-w-full items-center gap-1.5 rounded-md px-2.5 py-1 text-sm transition-colors sm:min-h-0 sm:min-w-0", segmentTone(on))}
              >
                <Fingerprint className="h-3.5 w-3.5" aria-hidden="true" />
                <span className="font-mono">{labels[i]}</span>
              </button>
            );
          })}
        </div>
      )}
      <StatusPanel envId={current.envId} status={current.status} narrow={narrow} />
      {users}
      {/* Keyed: a signed export link is one instance's, never carried to another. */}
      <ExportPanel key={current.envId} orgId={orgId} envId={current.envId} status={current.status} />
    </>
  );
}

/** On the environment page: the project's Users page, scoped to this environment, is where people are managed day to day. */
function UsersPageLink({ envName }: { envName: string }) {
  const console = useContext(ForgeConsoleContext);
  if (!console) return null;
  return (
    <p className="flex flex-wrap items-center gap-1.5 text-xs text-ink-muted" data-testid="identity-users-page-link">
      <UsersIcon className="h-3.5 w-3.5" aria-hidden="true" />
      <span>The people who sign in to {envName} also have their own page: Users, in the sidebar.</span>
      <Link href={console.href({ kind: "users" }, { env: envName })} className="inline-flex items-center gap-0.5 font-medium text-primary-ink hover:underline">
        Open Users
        <ArrowRight className="h-3 w-3" aria-hidden="true" />
      </Link>
    </p>
  );
}

// ── No instance ──────────────────────────────────────────────────────────────

/** Where managed identity is explained. */
export const MANAGED_IDENTITY_DOCS = "https://docs.reliantlabs.io/forge/deploy/what-gets-deployed#on-reliant-hosting";

const INTRO_POINTS: { icon: ReactNode; title: string; body: string }[] = [
  {
    icon: <Fingerprint className="h-4 w-4" />,
    title: "Sign-in you don't host",
    body: "Sign-in and password-reset pages on an issuer Reliant runs, wired into your workloads when you deploy.",
  },
  {
    icon: <UsersIcon className="h-4 w-4" />,
    title: "Your users, here",
    body: "Everyone who can sign in, their state and roles. Invite, lock, reset or remove people without writing a script.",
  },
  {
    icon: <KeyRound className="h-4 w-4" />,
    title: "Roles in code",
    body: "Declare roles beside the rest of the environment. Members you declare are converged on every deploy.",
  },
  {
    icon: <Download className="h-4 w-4" />,
    title: "Yours to take",
    body: "Export every user, password hashes included, in a form another sign-in service can import.",
  },
];

/**
 * An environment that declares no managed identity: what declaring one gives
 * you and the one line that does it — not a blank page.
 */
function ManagedIdentityIntro({ envName }: { envName: string }) {
  return (
    <Card padding="lg" data-testid="identity-none" role="status" className="space-y-5">
      <div className="space-y-1.5">
        <h2 className="text-base font-semibold text-ink">{envName} doesn&apos;t declare a managed identity</h2>
        <p className="max-w-2xl text-sm text-ink-muted">
          Declare one and Reliant runs the sign-in service for this environment&apos;s users: no auth server to host and no
          client secrets to copy between places.
        </p>
      </div>
      <ul className="grid grid-cols-1 gap-3 sm:grid-cols-2" data-testid="identity-none-points">
        {INTRO_POINTS.map((point) => (
          <li key={point.title} className="flex items-start gap-3">
            <span className="mt-0.5 flex h-7 w-7 shrink-0 items-center justify-center rounded-md border border-border/60 bg-surface-sunken text-ink-muted" aria-hidden="true">
              {point.icon}
            </span>
            <span className="min-w-0 space-y-0.5">
              <span className="block text-sm font-medium text-ink">{point.title}</span>
              <span className="block text-xs text-ink-muted">{point.body}</span>
            </span>
          </li>
        ))}
      </ul>
      <div className="space-y-2">
        <p className="text-xs font-medium text-ink">
          Add it to <code className="font-mono">deploy/kcl/{envName}/main.k</code> and deploy:
        </p>
        <CardInset padding="sm" className="overflow-x-auto">
          <pre className="font-mono text-xs text-ink" data-testid="identity-none-declaration">
            identity = forge.ManagedIdentity {"{}"}
          </pre>
        </CardInset>
        <p className="text-xs text-ink-muted">
          Reliant creates the instance on its next pass, usually within a minute, and the people who sign up show here.{" "}
          <a href={MANAGED_IDENTITY_DOCS} target="_blank" rel="noreferrer" className="font-medium text-primary-ink underline-offset-2 hover:underline">
            How hosted environments sign users in
          </a>
        </p>
      </div>
    </Card>
  );
}

// ── Status ───────────────────────────────────────────────────────────────────

const STATE_LABEL: Record<IdentityState, string> = {
  pending: "Pending",
  creating: "Creating",
  provisioning: "Provisioning",
  ready: "Ready",
  degraded: "Degraded",
  failing: "Failing",
  withdrawn: "Withdrawn",
  grace: "In grace period",
  deleting: "Deleting",
  deleted: "Deleted",
  unknown: "Unknown",
};

const STATE_VARIANT: Record<IdentityState, "success" | "warning" | "error" | "info" | "neutral"> = {
  pending: "info",
  creating: "info",
  provisioning: "info",
  ready: "success",
  degraded: "warning",
  failing: "error",
  withdrawn: "warning",
  grace: "warning",
  deleting: "neutral",
  deleted: "neutral",
  unknown: "neutral",
};

const DELIVERY_VARIANT: Record<IdentityDeliveryState, "success" | "warning" | "error" | "info" | "neutral"> = {
  delivered: "success",
  pending: "info",
  failing: "error",
  unbound: "warning",
  withdrawn: "neutral",
  disabled: "neutral",
  unknown: "neutral",
};

type AppRow = { name: string; app: IdentityApp };

function BrokerToken({ app }: { app: IdentityApp }) {
  if (app.brokerExpiresAtMs === null) return <>none</>;
  const expired = app.brokerExpiresAtMs <= Date.now();
  return <span className={cn(expired && "text-danger-ink")}>{expired ? "expired" : `renews ${formatIn(app.brokerExpiresAtMs)}`}</span>;
}

const APP_COLUMNS: DataTableColumn<AppRow>[] = [
  { key: "name", header: "Name", render: (_, { app }) => app.name },
  { key: "clientId", header: "Client id", className: "font-mono text-xs", render: (_, { app }) => app.clientId || "—" },
  { key: "broker", header: "Broker token", className: "text-xs text-ink-muted", render: (_, { app }) => <BrokerToken app={app} /> },
];

function StatusPanel({
  envId,
  status: s,
  narrow = false,
}: {
  envId: string;
  status: IdentityStatus;
  /** A side column: facts stacked, and the applications as a list rather than a table. */
  narrow?: boolean;
}) {
  // The control plane names the owner and sharers (they can be in another
  // project); one that is no longer live keeps its id.
  const named = new Map(
    [s.ownerEnvironment, ...s.sharerEnvironments].filter((e): e is IdentityEnvironmentRef => !!e).map((e) => [e.id, e])
  );
  const name = (id: string) => named.get(id)?.name || id;
  const describe = (id: string) => {
    const e = named.get(id);
    return e?.project ? `${e.project} / ${name(id)} (${id})` : id;
  };
  const sharesAnother = !!s.ownerEnvironmentId && s.ownerEnvironmentId !== envId;
  return (
    <Panel
      title="Sign-in service"
      description="The identity provider Reliant runs for this environment, as of the reconciler's last pass."
      actions={<Badge label={STATE_LABEL[s.state]} variant={STATE_VARIANT[s.state]} dot />}
      testId="identity-status"
    >
      <div className="space-y-4">
        <dl className={cn("grid grid-cols-1 gap-x-6 gap-y-3 text-sm", !narrow && "sm:grid-cols-[max-content_1fr]")}>
          <dt className="text-xs text-ink-muted">Issuer</dt>
          <dd className="min-w-0 break-all font-mono text-ink" data-testid="identity-issuer">
            {s.issuer || "—"}
          </dd>
          <dt className="text-xs text-ink-muted">Reachable</dt>
          <dd className="text-ink" data-testid="identity-visibility">
            {s.public ? "Public — anyone can reach the sign-in pages" : "Private — only from your clusters"}
          </dd>
          {s.mailDelivery !== "unknown" && (
            <>
              <dt className="text-xs text-ink-muted">Email</dt>
              <dd className="text-ink" data-testid="identity-mail">
                {s.mailDelivery === "smtp" ? (
                  "Sent through this environment's own SMTP server"
                ) : (
                  <div className="space-y-1">
                    <p>None — Reliant sends no email for this environment: no invitations, no password-reset links.</p>
                    <p className="text-xs text-ink-muted" data-testid="identity-mail-none-hint">
                      To send them, add <code className="font-mono text-ink">smtp = forge.IdentitySMTP {"{…}"}</code> to its{" "}
                      <code className="font-mono text-ink">forge.ManagedIdentity</code> in{" "}
                      <code className="font-mono text-ink">deploy/kcl/identity.k</code> and deploy. Until then, an admin
                      invites people and resets passwords by getting a one-time link under Users and handing it over.
                    </p>
                  </div>
                )}
              </dd>
            </>
          )}
          <dt className="text-xs text-ink-muted">Last reconciled</dt>
          <dd className="text-ink">{s.lastReconciledAtMs ? formatAgo(s.lastReconciledAtMs) : "not yet"}</dd>
          {(sharesAnother || s.sharerEnvironmentIds.length > 0) && (
            <>
              <dt className="text-xs text-ink-muted">Shared</dt>
              <dd className="text-ink" data-testid="identity-sharing">
                {sharesAnother ? (
                  <>
                    Uses the identity of{" "}
                    <span className="font-mono" title={describe(s.ownerEnvironmentId)}>
                      {name(s.ownerEnvironmentId)}
                    </span>
                    , which owns it.
                  </>
                ) : (
                  <>
                    Also used by{" "}
                    {s.sharerEnvironmentIds.map((id, i) => (
                      <span key={id}>
                        {i > 0 && ", "}
                        <span className="font-mono" title={describe(id)}>
                          {name(id)}
                        </span>
                      </span>
                    ))}
                    .
                  </>
                )}
              </dd>
            </>
          )}
          {s.adopted && (
            <>
              <dt className="text-xs text-ink-muted">Adopted</dt>
              <dd className="text-ink-muted">This instance existed before Reliant managed it; its ids were kept.</dd>
            </>
          )}
          {s.graceUntilMs && (
            <>
              <dt className="text-xs text-ink-muted">Deleted after</dt>
              <dd className="text-ink">
                {new Date(s.graceUntilMs).toLocaleString()} — this environment no longer declares it.
              </dd>
            </>
          )}
        </dl>

        {(s.lastError || s.failures > 0) && (
          <div
            role="alert"
            data-testid="identity-last-error"
            className="rounded-md border border-danger-border bg-danger-surface px-3 py-2 text-xs text-danger-ink"
          >
            <p className="font-medium">
              {s.failures > 0 ? `${s.failures} failed attempt${s.failures === 1 ? "" : "s"}` : "The last attempt failed"}
              {s.nextAttemptAtMs ? `; next try ${formatIn(s.nextAttemptAtMs)}` : ""}
            </p>
            {s.lastError && <p className="mt-1 break-words font-mono">{s.lastError}</p>}
          </div>
        )}

        <Section title="Applications">
          {s.apps.length === 0 ? (
            <p className="text-xs text-ink-muted">No applications are registered yet.</p>
          ) : narrow ? (
            <ul className="space-y-2" data-testid="identity-apps">
              {s.apps.map((app) => (
                <li key={app.name} className="min-w-0 space-y-0.5 text-xs">
                  <p className="text-sm text-ink">{app.name}</p>
                  <p className="break-all font-mono text-ink-muted">{app.clientId || "—"}</p>
                  <p className="text-ink-muted">
                    Broker token <BrokerToken app={app} />
                  </p>
                </li>
              ))}
            </ul>
          ) : (
            <div data-testid="identity-apps">
              <DataTable<AppRow>
                stacked
                compact
                ariaLabel="Identity applications"
                columns={APP_COLUMNS}
                data={s.apps.map((app) => ({ name: app.name, app }))}
                getRowKey={(r) => r.name}
              />
            </div>
          )}
        </Section>

        <Section title="Deliveries">
          {s.deliveries.length === 0 ? (
            <p className="text-xs text-ink-muted">Nothing is delivered to a cluster yet.</p>
          ) : (
            <ul className="space-y-2" data-testid="identity-deliveries">
              {s.deliveries.map((d) => (
                <li key={`${d.kind}/${d.cluster}/${d.namespace}/${d.name}`} className="space-y-0.5">
                  <div className="flex flex-wrap items-center gap-2 text-sm">
                    <Badge label={d.state} variant={DELIVERY_VARIANT[d.state]} size="sm" />
                    <span className="font-mono text-xs text-ink">
                      {d.cluster} · {d.namespace}/{d.name}
                    </span>
                    <span className="text-xs text-ink-muted">{d.kind}</span>
                    {d.lastWrittenAtMs && (
                      <span className="text-xs text-ink-muted" title="When the delivered values last changed">
                        written {formatAgo(d.lastWrittenAtMs)}
                      </span>
                    )}
                    {d.lastVerifiedAtMs && (
                      <span className="text-xs text-ink-muted">verified {formatAgo(d.lastVerifiedAtMs)}</span>
                    )}
                  </div>
                  {d.lastError && <p className="break-words font-mono text-xs text-danger-ink">{d.lastError}</p>}
                </li>
              ))}
            </ul>
          )}
        </Section>
      </div>
    </Panel>
  );
}

function Section({ title, children }: { title: string; children: ReactNode }) {
  return (
    <section className="space-y-2">
      <h3 className="text-xs font-medium text-ink-muted">{title}</h3>
      <CardInset padding="sm">{children}</CardInset>
    </section>
  );
}

// ── Export ───────────────────────────────────────────────────────────────────

function ExportPanel({ orgId, envId, status: s }: { orgId: string; envId: string; status: IdentityStatus }) {
  // The only copy of a signed URL: component state, dropped on unmount. The
  // mutations keep no result in the cache (secret), since the URL is a
  // bearer credential for every user's password hash.
  const [link, setLink] = useState<IdentityExportURL | null>(null);
  const fetchLink = useIdentityExportURL(orgId, envId);
  const exportNow = useRequestExport(useIdentityWriteOptions(orgId, envId, { secret: true }));
  const serving = s.state === "ready" || s.state === "degraded";
  const { readOnly, reason } = useObsReadOnly();

  let body: ReactNode;
  if (!s.exportEnabled) {
    body = (
      <p data-testid="identity-export-not-enabled">
        Export isn&apos;t enabled for this deployment yet. When it is, an environment&apos;s users and roles can be downloaded
        here, and an export is written automatically before a withdrawn identity is deleted.
      </p>
    );
  } else if (serving) {
    body = !s.callerCanManage ? (
      <p data-testid="identity-export-admin-only">An organization admin can export this environment&apos;s users.</p>
    ) : (
      <div className="space-y-2" data-testid="identity-export-on-demand">
        <p>
          Exports every user of this sign-in service — password hashes included, in a standard identity export format — and gives you
          a download link that works for a few minutes for whoever holds it. Exporting again within 15 minutes returns the
          same export.
        </p>
        {link ? (
          <ExportLink link={link} />
        ) : (
          <Button
            variant="outline"
            size="sm"
            leftIcon={<Download className="h-3.5 w-3.5" />}
            loading={exportNow.isPending}
            disabled={readOnly}
            title={readOnly ? reason : undefined}
            onClick={() => exportNow.mutate({ orgId, environmentId: envId }, { onSuccess: (r) => setLink(toIdentityExportURL(r)) })}
          >
            Export users
          </Button>
        )}
        {exportNow.error && (
          <p role="alert" className="text-danger-ink">
            {identityErrorMessage(exportNow.error) || "Couldn't export this identity."}
          </p>
        )}
      </div>
    );
  } else if (!s.exportUrlAvailable) {
    body = (
      <p data-testid="identity-export-none">
        No export yet. One is written when this environment stops declaring its identity, and kept until the instance is
        deleted.
      </p>
    );
  } else if (!s.callerCanManage) {
    body = <p data-testid="identity-export-admin-only">An export is ready. An organization admin can download it.</p>;
  } else {
    body = (
      <div className="space-y-2" data-testid="identity-export-ready">
        <p>An export of this identity is ready. Its download link is short-lived and works for whoever holds it.</p>
        {link ? (
          <ExportLink link={link} />
        ) : (
          <Button
            variant="outline"
            size="sm"
            leftIcon={<Download className="h-3.5 w-3.5" />}
            loading={fetchLink.isPending}
            disabled={readOnly}
            title={readOnly ? reason : undefined}
            onClick={() => fetchLink.mutate(undefined, { onSuccess: setLink })}
          >
            Get download link
          </Button>
        )}
        {fetchLink.error && (
          <p role="alert" className="text-danger-ink">
            {identityErrorMessage(fetchLink.error) || "Couldn't sign a download link."}
          </p>
        )}
      </div>
    );
  }
  return (
    <Panel title="Export" description="A copy of this environment's users and roles." testId="identity-export">
      <div className="text-xs text-ink-muted">{body}</div>
    </Panel>
  );
}

function ExportLink({ link }: { link: IdentityExportURL }) {
  return (
    <p className="text-ink" data-testid="identity-export-link">
      <a href={link.url} className="text-primary-ink underline-offset-2 hover:underline" rel="noreferrer" target="_blank">
        Download the export
      </a>
      {link.expiresAtMs && <span className="text-ink-muted"> — expires {formatIn(link.expiresAtMs)}</span>}
    </p>
  );
}

// ── States ───────────────────────────────────────────────────────────────────

function NotEnabled({ envName }: { envName: string }) {
  return (
    <Frame icon={<KeyRound className="h-4 w-4" />} title="Managed identity isn't enabled for this environment yet" testId="identity-not-enabled">
      <p>
        Reliant can run the sign-in service for an environment — its issuer, users and roles — but it isn&apos;t switched on
        for this control plane yet. Nothing is wrong with <span className="font-mono text-ink">{envName}</span>: once
        it is, its identity shows here.
      </p>
    </Frame>
  );
}

function LocalIdentity({ envName }: { envName: string }) {
  return (
    <Frame icon={<Laptop className="h-4 w-4" />} title="This environment signs in against your local IdP" testId="identity-local">
      <p>
        <code className="font-mono text-ink">forge env up {envName}</code> runs forge&apos;s dev IdP on your machine
        and converges the same identity declaration into it. That IdP reports nothing to Reliant, so there is no status to
        show here: its issuer and seed users are in the output of <code className="font-mono text-ink">forge env up</code>.
      </p>
    </Frame>
  );
}

function IdentitySkeleton() {
  return (
    <Card padding="md" data-testid="identity-loading" aria-busy="true">
      <SkeletonLoader variant="list-item" count={4} />
    </Card>
  );
}

export function Frame({
  icon,
  title,
  children,
  testId,
  tone = "neutral",
}: {
  icon: ReactNode;
  title: string;
  children?: ReactNode;
  testId: string;
  tone?: "neutral" | "bad";
}) {
  return (
    <div data-testid={testId} role="status" className="flex items-start gap-3 rounded-lg border border-dashed border-border bg-surface-sunken px-4 py-5">
      <span className={cn("mt-0.5 shrink-0", tone === "bad" ? "text-danger-ink" : "text-ink-muted")} aria-hidden="true">
        {icon}
      </span>
      <div className="min-w-0 space-y-1.5">
        <p className="text-sm font-medium text-ink">{title}</p>
        {children && <div className="space-y-2 text-xs text-ink-muted">{children}</div>}
      </div>
    </div>
  );
}
