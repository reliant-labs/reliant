// Copyright (c) 2026 Reliant Labs

/**
 * AUTH ACROSS SEVERAL APPS, BLENDED (dev-docs/design/group-console.md): the
 * console's blended page for `auth` and `users`. Each environment signs
 * people in through a sign-in service of its own, so the page is scoped to
 * one environment (the top bar's; under "all" it asks for one, as the one-app
 * page does), and every shown app's service in it is read:
 *
 *   Users     one list of the people who can sign in to each app, tagged
 *             with the app, newest sign-in first: each app's first page of
 *             users (ListUsers, as the one-app list reads it), "N more" where
 *             an app has more. A person opens on that app's Auth page.
 *   Sign-in   one row per app's sign-in service (its state, issuer,
 *             applications and mail): a configuration per app is the object
 *             itself, so this grain is right. A row opens that app's Sign-in tab.
 *
 * Inviting, roles and the other verbs stay on the app's page, where its
 * environment's admin check and the one-time links live.
 */

import { useMemo, useState } from "react";
import { useNavigate } from "@tanstack/react-router";
import { Layers } from "lucide-react";

import Button from "@/components/forge-ui/button";
import Link from "@/components/forge-ui/link";
import Status, { type StatusTone } from "@/components/forge-ui/status";
import { useIdentityOrg, useIdentityStatus, useIdentityUsers } from "@/hooks/identity-queries";
import type { IdentityState, IdentityStatus, IdentityUser, IdentityUserFilter, IdentityUserState } from "@/services/controlPlane/identity/api";
import { identityErrorKind, identityErrorMessage } from "@/services/controlPlane/identity/errors";
import { cn } from "@/lib/utils";

import { AppTag, BlendHeader, blendTagged, mergeTagged, useBlendScope, useFanOut, type BlendedApp, type BlendedPageProps } from "../Console/blend";
import { ENV_ALL } from "../Console/envScope";
import { AUTH_TAB_LABELS, AUTH_TABS, consolePath, withSearch, type AuthTab } from "../Console/paths";
import type { SeveralApp } from "../Console/severalProjects";
import { formatAgo } from "../Observability/format";

/** One app's sign-in service in the scoped environment, and its first page of people. */
export interface AppIdentity {
  status: IdentityStatus | undefined;
  /** Why it could not be read, in words; "" when it was. */
  error: string;
  loading: boolean;
  users: readonly IdentityUser[];
  usersLoading: boolean;
  /** It has more people than the first page. */
  more: boolean;
  total: number | null;
}

const NO_FILTER: IdentityUserFilter = {};

function useAppIdentity(envId: string): AppIdentity {
  const org = useIdentityOrg();
  const status = useIdentityStatus(org.orgId, envId);
  const serving = !!status.data?.hasInstance;
  const users = useIdentityUsers(org.orgId, envId, NO_FILTER, serving);
  const first = users.data?.pages[0];
  const failure = org.error ?? status.error;
  const error = failure ? (identityErrorKind(failure) === "not-enabled" ? "Sign-in services are not available here" : identityErrorMessage(failure) || "Couldn't read it") : "";
  const loading = org.isLoading || (!status.data && !failure && !!org.orgId);
  const usersLoading = serving && users.isLoading;
  return useMemo(
    () => ({ status: status.data, error, loading, users: first?.users ?? [], usersLoading, more: !!users.hasNextPage, total: first?.totalSize ?? null }),
    [status.data, error, loading, first, usersLoading, users.hasNextPage],
  );
}

const USER_STATE_LABEL: Record<IdentityUserState, string> = { invited: "Invited", active: "Active", locked: "Locked", disabled: "Disabled", unknown: "Unknown" };
const USER_STATE_TONE: Record<IdentityUserState, StatusTone> = { invited: "neutral", active: "success", locked: "warning", disabled: "neutral", unknown: "neutral" };

const SERVICE_STATE_LABEL: Record<IdentityState, string> = {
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
const SERVICE_STATE_TONE: Record<IdentityState, StatusTone> = {
  pending: "neutral",
  creating: "neutral",
  provisioning: "neutral",
  ready: "success",
  degraded: "warning",
  failing: "danger",
  withdrawn: "warning",
  grace: "warning",
  deleting: "neutral",
  deleted: "neutral",
  unknown: "neutral",
};
const CONVERGING = new Set<IdentityState>(["pending", "creating", "provisioning", "deleting"]);

/** A service with no instance, in words: why there is none. */
function noInstanceWords(status: IdentityStatus): string {
  if (status.refused) return "Declaration refused";
  if (status.notEnabledReason === "pending") return "Being created";
  if (status.notEnabledReason === "no-shape") return "Not known yet";
  return "None declared";
}

/** Newest sign-in first; never signed in last, by name. */
function bySignIn(a: IdentityUser, b: IdentityUser): number {
  return (b.lastSignInAtMs ?? -1) - (a.lastSignInAtMs ?? -1) || (a.email || a.displayName).localeCompare(b.email || b.displayName);
}

const TH = "h-9 px-3 text-left text-meta font-medium text-ink-muted whitespace-nowrap";
const TD = "h-11 px-3 align-middle text-ui whitespace-nowrap";

export function AuthBlendedPage({ page, apps, mode }: BlendedPageProps) {
  const scope = useBlendScope({ apps, mode });
  const navigate = useNavigate();
  const [tab, setTab] = useState<AuthTab>(page.kind === "auth" ? (page.tab ?? "users") : "users");
  const all = scope.env === ENV_ALL;
  // One environment: each app's service in it (under "all", none until one is chosen).
  const scoped = all ? [] : scope.shown;
  const useOne = (app: SeveralApp) => useAppIdentity((app as BlendedApp).envs[0]?.id ?? "");
  const fan = useFanOut(scoped, useOne, { page });
  const authHref = (app: string, target: AuthTab, extra: Record<string, unknown> = {}) => withSearch(consolePath(app, { kind: "auth", tab: target === "users" ? undefined : target }), { env: scope.env, ...extra });
  const setEnv = (env: string) => void navigate({ to: ".", search: (prev: Record<string, unknown>) => ({ ...prev, env }), replace: true } as never);

  return (
    <div className="min-w-0 space-y-4" data-testid="auth-blended" data-tab={tab}>
      {fan.probes}
      <BlendHeader title="Auth" scope={scope} />
      <nav aria-label="Auth" className="-mt-1 flex gap-1 border-b border-border" data-testid="auth-tabs">
        {AUTH_TABS.map((candidate) => (
          <button
            key={candidate}
            type="button"
            onClick={() => setTab(candidate)}
            aria-current={candidate === tab ? "page" : undefined}
            data-testid={`auth-tab-${candidate}`}
            className={cn(
              "-mb-px inline-flex h-9 items-center border-b-2 px-3 text-ui transition-colors",
              candidate === tab ? "border-primary font-medium text-ink" : "border-transparent text-ink-muted hover:text-ink",
            )}
          >
            {AUTH_TAB_LABELS[candidate]}
          </button>
        ))}
      </nav>
      {all ? (
        <div className="space-y-3 rounded-xl border border-border bg-surface px-4 py-4" data-testid="auth-blended-choose-env">
          <p className="flex items-center gap-2 text-ui text-ink">
            <Layers className="size-4 text-ink-muted" aria-hidden="true" />
            Choose an environment
          </p>
          <p className="text-meta text-ink-muted">Each environment signs people in on its own, with users of its own. Pick one here or in the top bar.</p>
          <div className="flex flex-wrap gap-2">
            {scope.envNames.map((name) => (
              <Button key={name} variant="outline" size="sm" onClick={() => setEnv(name)} data-testid={`auth-blended-env-${name}`}>
                {name}
              </Button>
            ))}
          </div>
        </div>
      ) : scope.loading || (fan.results.size === 0 && fan.pending > 0) ? (
        <div className="h-40 animate-pulse rounded-xl border border-border bg-surface motion-reduce:animate-none" aria-label="Loading sign-in" />
      ) : tab === "users" ? (
        <UsersAcross apps={scoped} results={fan.results} authHref={authHref} />
      ) : (
        <SignInAcross apps={scoped} results={fan.results} authHref={authHref} />
      )}
    </div>
  );
}

type AuthHref = (app: string, tab: AuthTab, extra?: Record<string, unknown>) => string;

function UsersAcross({ apps, results, authHref }: { apps: readonly BlendedApp[]; results: ReadonlyMap<string, AppIdentity>; authHref: AuthHref }) {
  const people = mergeTagged(apps, results, (result) => result.users, bySignIn);
  const withoutService = apps.filter((app) => {
    const result = results.get(app.app);
    return result !== undefined && !result.loading && !result.error && !result.status?.hasInstance;
  });
  const unread = apps.flatMap((app) => {
    const error = results.get(app.app)?.error;
    return error ? [`${app.name} (${error})`] : [];
  });
  const more = apps.flatMap((app) => {
    const result = results.get(app.app);
    if (!result?.more) return [];
    const hidden = result.total !== null ? result.total - result.users.length : null;
    return [{ app, hidden }];
  });
  const loading = [...results.values()].some((result) => result.usersLoading);
  const tagged = blendTagged({ shown: apps });
  return (
    <div className="space-y-3">
      {people.length === 0 ? (
        loading ? (
          <div className="h-32 animate-pulse rounded-xl border border-border bg-surface motion-reduce:animate-none" aria-label="Loading users" />
        ) : (
          <p className="rounded-xl border border-dashed border-border px-4 py-6 text-ui text-ink-muted" data-testid="auth-blended-no-users">
            Nobody can sign in to these apps here yet.
          </p>
        )
      ) : (
        <div className="overflow-x-auto rounded-xl border border-border bg-surface" data-testid="auth-blended-users">
          <table className="w-full min-w-[44rem] border-collapse" aria-label="Users across apps">
            <thead>
              <tr className="border-b border-border">
                {tagged && <th className={TH}>App</th>}
                <th className={TH}>Person</th>
                <th className={TH}>State</th>
                <th className={TH}>Roles</th>
                <th className={TH}>Last sign-in</th>
              </tr>
            </thead>
            <tbody>
              {people.map(({ app, item: user }) => (
                <tr key={`${app.key}/${user.userId}`} className="border-b border-border-subtle last:border-b-0 hover:bg-ink/5" data-testid={`auth-user-${app.app}-${user.userId}`}>
                  {tagged && (
                    <td className={TD}>
                      <AppTag app={app} href={authHref(app.app, "users")} />
                    </td>
                  )}
                  <td className={cn(TD, "max-w-0 min-w-56")}>
                    <Link href={authHref(app.app, "users", { user: user.userId })} className="no-color block truncate font-medium text-ink hover:underline">
                      {user.displayName || user.email}
                    </Link>
                    {user.displayName && user.email && <span className="block truncate text-meta text-ink-muted">{user.email}</span>}
                  </td>
                  <td className={TD}>
                    <Status tone={USER_STATE_TONE[user.state]} label={USER_STATE_LABEL[user.state]} />
                  </td>
                  <td className={cn(TD, "max-w-48 truncate text-ink-muted")} title={user.roles.join(", ") || undefined}>
                    {user.roles.length > 0 ? user.roles.join(", ") : "—"}
                  </td>
                  <td className={cn(TD, "text-meta text-ink-muted")}>{user.lastSignInAtMs !== null ? formatAgo(user.lastSignInAtMs) : "Never"}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
      {more.length > 0 && (
        <p className="flex flex-wrap items-center gap-x-3 gap-y-1 text-meta text-ink-muted" data-testid="auth-blended-more">
          More people:
          {more.map(({ app, hidden }) => (
            <Link key={app.key} href={authHref(app.app, "users")} className="no-color text-ink-muted hover:text-ink hover:underline">
              {hidden !== null && hidden > 0 ? `${hidden} more in ${app.name}` : `more in ${app.name}`}
            </Link>
          ))}
        </p>
      )}
      {withoutService.length > 0 && (
        <p className="text-meta text-ink-muted" data-testid="auth-blended-no-service">
          No sign-in service here: {withoutService.map((app) => app.name).join(", ")}
        </p>
      )}
      {unread.length > 0 && (
        <p className="text-meta text-ink-muted" data-testid="auth-blended-unread">
          Couldn&apos;t read the people of {unread.join(", ")}
        </p>
      )}
    </div>
  );
}

function SignInAcross({ apps, results, authHref }: { apps: readonly BlendedApp[]; results: ReadonlyMap<string, AppIdentity>; authHref: AuthHref }) {
  const tagged = blendTagged({ shown: apps });
  return (
    <div className="overflow-x-auto rounded-xl border border-border bg-surface" data-testid="auth-blended-sign-in">
      <table className="w-full min-w-[48rem] border-collapse" aria-label="Sign-in services across apps">
        <thead>
          <tr className="border-b border-border">
            {tagged && <th className={TH}>App</th>}
            <th className={TH}>Sign-in service</th>
            <th className={TH}>Issuer</th>
            <th className={TH}>Applications</th>
            <th className={TH}>Email</th>
          </tr>
        </thead>
        <tbody>
          {apps.map((app) => {
            const result = results.get(app.app);
            const status = result?.status;
            return (
              <tr key={app.key} className="border-b border-border-subtle last:border-b-0 hover:bg-ink/5" data-testid={`auth-sign-in-${app.app}`}>
                {tagged && (
                  <td className={TD}>
                    <AppTag app={app} href={authHref(app.app, "sign-in")} />
                  </td>
                )}
                <td className={TD}>
                  {!result || result.loading ? (
                    <span className="inline-block h-3 w-24 animate-pulse rounded bg-ink/5" aria-label={`Loading ${app.name}`} />
                  ) : result.error ? (
                    <span className="text-ink-muted">{result.error}</span>
                  ) : status?.hasInstance ? (
                    <Link href={authHref(app.app, "sign-in")} className="no-color hover:underline">
                      <Status tone={SERVICE_STATE_TONE[status.state]} busy={CONVERGING.has(status.state)} label={SERVICE_STATE_LABEL[status.state]} />
                    </Link>
                  ) : status ? (
                    <Link href={authHref(app.app, "sign-in")} className="no-color text-ink-muted hover:text-ink hover:underline" title={status.refused || status.notEnabledMessage || undefined}>
                      {noInstanceWords(status)}
                    </Link>
                  ) : (
                    <span className="text-ink-muted">—</span>
                  )}
                </td>
                <td className={cn(TD, "max-w-64 truncate font-mono text-meta text-ink-muted")} title={status?.issuer || undefined}>
                  {status?.issuer || "—"}
                </td>
                <td className={cn(TD, "max-w-56 truncate text-ink-muted")} title={status?.apps.map((client) => client.name).join(", ") || undefined}>
                  {status?.hasInstance ? (status.apps.length > 0 ? status.apps.map((client) => client.name).join(", ") : "None yet") : "—"}
                </td>
                <td className={cn(TD, "text-ink-muted")}>
                  {status?.hasInstance ? (status.mailDelivery === "smtp" ? "Sends mail" : status.mailDelivery === "none" ? "No mail: one-time links" : "Not known") : "—"}
                </td>
              </tr>
            );
          })}
        </tbody>
      </table>
    </div>
  );
}
