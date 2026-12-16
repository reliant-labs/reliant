// Copyright (c) 2025 Reliant Labs

/**
 * /forge/p/:project/experiments — the project's Forge Changes: remote config,
 * gradual rollouts and A/B tests, one row per change per environment.
 *
 * ONE PAGE PER PROJECT (owner decision, 2026-11-20), filtered by the
 * console's own scopes: the app switcher picks the app (in this console one
 * Reliant project declares one forge app), the top bar's environment control
 * picks the environment ("All" lists every environment's changes).
 *
 * The primary action is "New change". A row opens the change
 * (/experiments/:changeId, ExperimentPage), where "Who gets it?" is decided.
 *
 * People and agents act on the same records through the same ChangesService,
 * with one audit trail: an agent's change shows up here like anyone's.
 */

import { useMemo, useState, type ReactNode } from "react";
import { useParams } from "@tanstack/react-router";
import { FlaskConical, Plus } from "lucide-react";

import Card from "@/components/forge-ui/card";
import EmptyState from "@/components/forge-ui/empty_state";
import Link from "@/components/forge-ui/link";
import { ConsolePageHeader } from "../Console/severalSectionContext";
import SkeletonLoader from "@/components/forge-ui/skeleton_loader";
import Tag from "@/components/forge-ui/tag";
import { useChange, useChanges, useChangesOrg } from "@/hooks/changes-queries";
import { canonicalEnvId, collidingNames, expandEnvIds, memberEnv, qualify, useAppSet } from "@/hooks/appSet";
import { useCloudEnvStatuses } from "@/hooks/forge-queries";
import type { Change } from "@/services/controlPlane/changes/changesTypes";
import { changeErrorKind, describeChangeError } from "@/services/controlPlane/changes/errors";

import { useForgeConsole } from "../Console/consoleContext";
import { ENV_ALL } from "../Console/envScope";
import { useObsReadOnly } from "../Observability/obsReadOnly";
import { ChangeDetail } from "./ChangeDetail";
import { sitesOf, type ChangeLinks } from "./changeLinks";
import { ageOf, deliveryPhrase, MODE_LABELS } from "./changeModel";
import { NewChangeDialog, type NewChangeEnv } from "./NewChangeDialog";

function PageFrame({ children, onNew, canCreate }: { children: ReactNode; onNew?: () => void; canCreate: boolean }) {
  return (
    <div className="min-w-0 space-y-4" data-testid="console-experiments">
      <ConsolePageHeader
        density="compact"
        title="Experiments"
        subtitle="Change what your app does for some or all of your users without a deploy, and compare versions to see which works better."
        className="mb-0"
        actions={
          onNew
            ? [{ label: "New change", onClick: onNew, variant: "primary", disabled: !canCreate, icon: <Plus className="h-4 w-4" aria-hidden="true" /> }]
            : undefined
        }
      />
      {children}
    </div>
  );
}

/** The scoped environments that live on the control plane: only those can hold a change. */
export function useLiveEnvs(): NewChangeEnv[] {
  const { roster } = useForgeConsole();
  return useMemo(
    () => roster.envs.filter((candidate) => !!candidate.live?.id).map((candidate) => ({ id: candidate.live!.id, name: candidate.name })),
    [roster.envs]
  );
}

export function ExperimentsPage() {
  const { forgeProject, env, roster, href } = useForgeConsole();
  // The demo console: no writes, so no new change (obsReadOnly.tsx).
  const lock = useObsReadOnly();
  const org = useChangesOrg();
  const envs = useLiveEnvs();
  const scoped = env === ENV_ALL ? null : (envs.find((candidate) => candidate.name === env) ?? null);
  const set = useAppSet();
  // Over a set of apps a change names its own app's environment: each member's id is its environment's name too.
  const envNameById = useMemo(() => new Map(envs.flatMap((candidate) => [candidate.id, ...expandEnvIds(set, [candidate.id])].map((id) => [id, candidate.name] as const))), [envs, set]);
  // The change's own app over a set (its page is one app's); the console's outside one.
  const changeApp = (change: Change) => (set ? change.project || undefined : undefined);
  // A named scope with no live environment lists nothing rather than everything.
  const unknownScope = env !== ENV_ALL && !scoped && !roster.isLoading;
  const list = useChanges(unknownScope ? null : org.orgId, forgeProject, scoped?.id ?? null);
  const [creating, setCreating] = useState(false);
  const changes = useMemo(() => list.data?.changes ?? [], [list.data]);
  // The keys a release declares, of the app a new change is made in: over a set of apps (hooks/appSet.tsx), the picked member's own.
  const declaredKeys = useMemo(() => {
    const declared = changes.filter((c) => c.declaration);
    return (app?: string) => [...new Set(declared.filter((c) => !set || !app || c.project === app).map((c) => c.key))].sort();
  }, [changes, set]);
  // Over a set of apps a key two of them use is shown as `app/key`; every other is as is.
  const shown = useMemo(() => {
    if (!set) return changes;
    const colliding = collidingNames(changes, (c) => c.project, (c) => c.key);
    return colliding.size === 0 ? changes : changes.map((c) => (colliding.has(c.key) ? { ...c, key: `${c.project}/${c.key}` } : c));
  }, [set, changes]);
  const linksOf = useChangeLinks();

  const frame = (body: ReactNode) => (
    <PageFrame onNew={() => setCreating(true)} canCreate={envs.length > 0 && !!org.orgId && !lock.readOnly}>
      {body}
      <NewChangeDialog
        open={creating}
        onClose={() => setCreating(false)}
        envs={envs}
        defaultEnvId={scoped?.id ?? envs[0]?.id ?? ""}
        declaredKeys={declaredKeys}
        changeHref={(changeId, app) => href({ kind: "experiment", changeId }, undefined, app)}
      />
    </PageFrame>
  );

  if (org.isLoading || roster.isLoading || list.isLoading) {
    return frame(
      <Card padding="none" aria-label="Loading" aria-busy="true">
        <SkeletonLoader variant="table-row" count={4} />
      </Card>
    );
  }
  if (!org.orgId) {
    return frame(<p className="text-sm text-ink-muted">Experiments need an organization. Yours is still being set up; try again in a moment.</p>);
  }
  if (list.error) {
    const kind = changeErrorKind(list.error);
    return frame(
      <EmptyState
        icon={<FlaskConical className="h-7 w-7" aria-hidden="true" />}
        title={kind === "not-available" ? "Experiments aren't available here yet" : "Couldn't load experiments"}
        description={
          kind === "not-available"
            ? "This control plane doesn't run Forge Changes yet. Once it does, your changes appear here."
            : describeChangeError(list.error)
        }
      />
    );
  }
  if (unknownScope) {
    return frame(<p className="text-sm text-ink-muted">{`There is no deployed environment named ${env} in this project.`}</p>);
  }
  if (changes.length === 0) {
    return frame(
      <EmptyState
        icon={<FlaskConical className="h-7 w-7" aria-hidden="true" />}
        title="No changes yet"
        description={
          envs.length === 0
            ? "Deploy an environment first: a change lives in one environment and reaches the apps running there."
            : "A change lets you turn something on for everyone, for a share of your users, or compare two versions — without a deploy. Declare it in changes.yaml, then decide who gets it here."
        }
        actionLabel={envs.length > 0 && !lock.readOnly ? "New change" : undefined}
        onAction={() => setCreating(true)}
      />
    );
  }

  return frame(
    <>
      <ChangeTable changes={shown} showEnv={!scoped} envNameById={envNameById} href={(c) => href({ kind: "experiment", changeId: c.id }, undefined, changeApp(c))} linksOf={linksOf} />
      {list.data?.truncated && (
        <p className="mt-3 text-meta text-ink-muted" data-testid="changes-truncated">
          {`Showing the first ${changes.length} changes. Pick an environment in the top bar to narrow the list.`}
        </p>
      )}
    </>
  );
}

/** A link inside a row whose name is stretched over it: lifted above the stretch so it opens its own page. */
const ROW_LINK = "relative z-10 text-ink underline decoration-ink-subtle underline-offset-2 hover:decoration-ink";

export interface ChangeTableProps {
  changes: readonly Change[];
  showEnv: boolean;
  envNameById: ReadonlyMap<string, string>;
  href: (c: Change) => string;
  linksOf: (c: Change) => ChangeLinks;
  /** Each change's app, on a page across several apps: an App column leads, and the rows sort by key, app, environment. */
  app?: { tag: (c: Change) => ReactNode; key: (c: Change) => string };
}

/** The changes, by key then environment, each row opening its change. */
export function ChangeTable({ changes, showEnv, envNameById, href, linksOf, app }: ChangeTableProps) {
  const rows = [...changes].sort(
    (a, b) =>
      a.key.localeCompare(b.key) ||
      (app ? app.key(a).localeCompare(app.key(b)) : 0) ||
      (envNameById.get(a.environmentId) ?? "").localeCompare(envNameById.get(b.environmentId) ?? "")
  );
  return (
    <Card padding="none">
      <table className="w-full text-left text-ui" aria-label="Changes">
        <thead className="text-ui text-ink-muted">
          <tr className="border-b border-border">
            {app && <th scope="col" className="px-4 py-2.5 font-medium">App</th>}
            <th scope="col" className="px-4 py-2.5 font-medium">Change</th>
            {showEnv && <th scope="col" className="px-4 py-2.5 font-medium">Environment</th>}
            <th scope="col" className="px-4 py-2.5 font-medium">Mode</th>
            <th scope="col" className="px-4 py-2.5 font-medium">Who gets it</th>
            <th scope="col" className="px-4 py-2.5 font-medium">Running for</th>
            <th scope="col" className="px-4 py-2.5 font-medium">Release</th>
          </tr>
        </thead>
        <tbody>
          {rows.map((change) => {
            const envName = envNameById.get(change.environmentId) ?? change.environmentId;
            const links = linksOf(change);
            return (
              // The change's name is the row's one link to it, stretched over the row (the cell's ::after);
              // the environment and release links sit above it.
              <tr
                key={change.id}
                className="relative border-b border-border-subtle align-top last:border-0 hover:bg-ink/5"
                data-testid={app ? `change-row-${app.key(change)}-${change.key}` : `change-row-${change.key}`}
              >
                {app && <td className="relative z-10 px-4 py-3">{app.tag(change)}</td>}
                <td className="max-w-md px-4 py-3">
                  <Link
                    href={href(change)}
                    className="font-mono font-medium text-ink underline-offset-2 after:absolute after:inset-0 after:content-[''] hover:underline focus-visible:outline-none focus-visible:after:ring-2 focus-visible:after:ring-inset focus-visible:after:ring-ring"
                  >
                    {change.key}
                  </Link>
                  {change.description && <p className="mt-0.5 line-clamp-2 text-ui text-ink-muted">{change.description}</p>}
                </td>
                {showEnv && (
                  <td className="px-4 py-3">
                    {links.envHref ? (
                      <Link href={links.envHref} className={ROW_LINK}>
                        {envName}
                      </Link>
                    ) : (
                      <span className="text-ink">{envName}</span>
                    )}
                  </td>
                )}
                <td className="px-4 py-3">
                  <Tag>{MODE_LABELS[change.mode]}</Tag>
                </td>
                <td className="px-4 py-3 text-ink">{deliveryPhrase(change)}</td>
                <td className="px-4 py-3 tabular-nums text-ink">{change.currentRun ? ageOf(change.currentRun.startedAt) : "—"}</td>
                <td className="px-4 py-3">
                  {!change.declaration ? (
                    <Tag title="The release running in this environment doesn't declare this key yet">Not declared yet</Tag>
                  ) : links.release ? (
                    <Link href={links.release.href} className={`${ROW_LINK} tabular-nums`} title={`${links.release.version} is running in ${envName} and declares this change`}>
                      {links.release.version}
                    </Link>
                  ) : (
                    <span className="text-ink">Declared</span>
                  )}
                </td>
              </tr>
            );
          })}
        </tbody>
      </table>
    </Card>
  );
}

/**
 * What a change links to, from the roster the console already holds: its
 * environment's page and the release running there. The detail page adds
 * the environment's sites (ExperimentPage).
 */
export function useChangeLinks(): (change: Change) => ChangeLinks {
  const { roster, href } = useForgeConsole();
  const set = useAppSet();
  return useMemo(() => {
    const byId = new Map(roster.envs.filter((candidate) => !!candidate.live?.id).map((candidate) => [candidate.live!.id, candidate]));
    return (change: Change) => {
      // Over a set of apps the change's environment is its app's: the set's of that name, running that app's release.
      const env = byId.get(canonicalEnvId(set, change.environmentId));
      if (!env) return {};
      const app = set ? change.project || undefined : undefined;
      const own = set && app ? memberEnv(set, app, env.name) : null;
      const running = ((own ? own.release : env.live?.release) ?? "").trim();
      const version = own ? qualify(set, "versions", app, running) : running;
      return {
        envHref: href({ kind: "environment", env: env.name }, undefined, app),
        release: version ? { version, href: href({ kind: "release", version: running }, undefined, app) } : undefined,
        siteHref: (name: string) => href({ kind: "service", name }, { env: env.name }, app),
        eventsHref: href({ kind: "events" }, { env: env.name }),
      };
    };
  }, [roster.envs, href, set]);
}

/** /forge/p/:project/experiments/:changeId — one change. */
export function ExperimentPage() {
  const { changeId } = useParams({ strict: false }) as { changeId?: string };
  const { href } = useForgeConsole();
  const envs = useLiveEnvs();
  const linksOf = useChangeLinks();
  // The same cache entry ChangeDetail reads: this only learns the change's environment.
  const change = useChange(changeId ?? "").data;
  const envId = change?.environmentId ?? "";
  const status = useCloudEnvStatuses(envId ? [envId] : []).get(envId);
  const links = useMemo<ChangeLinks | undefined>(() => {
    if (!change) return undefined;
    const base = linksOf(change);
    return { ...base, sites: sitesOf(status?.data?.workloads ?? [], base.siteHref) };
  }, [change, linksOf, status?.data]);
  return <ChangeDetail changeId={changeId ?? ""} envs={envs} backHref={href({ kind: "experiments" })} links={links} />;
}
