// Copyright (c) 2025 Reliant Labs

/**
 * /forge/p/:project/experiments — the project's feature flags and experiments
 * (Forge Changes: on/off, percentage rollouts and A/B tests), one row per flag
 * per environment.
 *
 * ONE PAGE PER PROJECT (owner decision, 2026-11-20), filtered by the
 * console's own scopes: the app switcher picks the app (in this console one
 * Reliant project declares one forge app), the top bar's environment control
 * picks the environment ("All" lists every environment's changes).
 *
 * A flag a release declares is listed, off, before anyone creates it
 * (declaredFlags.ts), with "Turn on" beside it.
 *
 * The primary action is "New flag". A row opens the flag
 * (/experiments/:changeId, ExperimentPage), where "Who gets it?" is decided.
 *
 * People and agents act on the same records through the same ChangesService,
 * with one audit trail: an agent's flag shows up here like anyone's.
 */

import { useMemo, useState, type ReactNode } from "react";
import { useParams } from "@tanstack/react-router";
import { FlaskConical, Plus } from "lucide-react";

import Button from "@/components/forge-ui/button";
import Card from "@/components/forge-ui/card";
import EmptyState from "@/components/forge-ui/empty_state";
import Link from "@/components/forge-ui/link";
import { ConsolePageHeader } from "../Console/severalSectionContext";
import SkeletonLoader from "@/components/forge-ui/skeleton_loader";
import Tag from "@/components/forge-ui/tag";
import { useChange, useChanges, useChangesOrg } from "@/hooks/changes-queries";
import { useCloudEnvStatuses } from "@/hooks/forge-queries";
import type { Change } from "@/services/controlPlane/changes/changesTypes";
import { changeErrorKind, describeChangeError } from "@/services/controlPlane/changes/errors";

import { useForgeConsole } from "../Console/consoleContext";
import { ENV_ALL } from "../Console/envScope";
import { useObsReadOnly } from "../Observability/obsReadOnly";
import { ChangeDetail } from "./ChangeDetail";
import { sitesOf, type ChangeLinks } from "./changeLinks";
import { ageOf, deliveryPhrase, offLabel, onVariantOf, stateLabel } from "./changeModel";
import { undraftedFlags, useDeclarations, type DeclaredFlag } from "./declaredFlags";
import { NewChangeDialog, type NewChangeEnv } from "./NewChangeDialog";
import { declaredRowId, useDeclaredFlagActions, type DeclaredFlagActions } from "./useDeclaredFlagActions";

function PageFrame({ children, onNew, canCreate }: { children: ReactNode; onNew?: () => void; canCreate: boolean }) {
  return (
    <div className="min-w-0 space-y-4" data-testid="console-experiments">
      <ConsolePageHeader
        density="compact"
        title="Feature flags & experiments"
        subtitle="Turn things on or off for your users without a deploy, for everyone or a percentage, and compare versions to see which works better."
        className="mb-0"
        actions={
          onNew
            ? [{ label: "New flag", onClick: onNew, variant: "primary", disabled: !canCreate, icon: <Plus className="h-4 w-4" aria-hidden="true" /> }]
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
  const envNameById = useMemo(() => new Map(envs.map((candidate) => [candidate.id, candidate.name])), [envs]);
  // A named scope with no live environment lists nothing rather than everything.
  const unknownScope = env !== ENV_ALL && !scoped && !roster.isLoading;
  const list = useChanges(unknownScope ? null : org.orgId, forgeProject, scoped?.id ?? null);
  const [creating, setCreating] = useState(false);
  const changes = useMemo(() => list.data?.changes ?? [], [list.data]);
  // Previews are asked about only when one is picked: every declared flag in each would bury the rest.
  const declarationEnvs = useMemo(
    () => roster.envs.filter((candidate) => !!candidate.live?.id && (candidate.live.kind !== "preview" || candidate.name === env)).map((candidate) => ({ id: candidate.live!.id, name: candidate.name })),
    [roster.envs, env]
  );
  const declarations = useDeclarations(declarationEnvs);
  const shownIds = useMemo(() => new Set(env === ENV_ALL ? declarationEnvs.map((e) => e.id) : scoped ? [scoped.id] : []), [env, scoped, declarationEnvs]);
  const declared = useMemo(() => undraftedFlags(declarations.environments, changes).filter((flag) => shownIds.has(flag.environmentId)), [declarations.environments, changes, shownIds]);
  const gaps = declarations.gaps(shownIds);
  const actions = useDeclaredFlagActions({
    hrefOf: (_flag, changeId, search) => href({ kind: "experiment", changeId }, search),
    envNameOf: (id) => envNameById.get(id) ?? id,
  });
  const declaredKeys = useMemo(
    () => [...new Set([...changes.filter((c) => c.declaration).map((c) => c.key), ...declarations.environments.flatMap((e) => e.changes.map((c) => c.key))])].sort(),
    [changes, declarations.environments]
  );
  const linksOf = useChangeLinks();

  const frame = (body: ReactNode) => (
    <PageFrame onNew={() => setCreating(true)} canCreate={envs.length > 0 && !!org.orgId && !lock.readOnly}>
      {actions.ui}
      {body}
      <NewChangeDialog
        open={creating}
        onClose={() => setCreating(false)}
        envs={envs}
        defaultEnvId={scoped?.id ?? envs[0]?.id ?? ""}
        declaredKeys={declaredKeys}
        declares={declarations.declares}
        changeHref={(changeId) => href({ kind: "experiment", changeId })}
      />
    </PageFrame>
  );

  if (org.isLoading || roster.isLoading || list.isLoading || declarations.loading) {
    return frame(
      <Card padding="none" aria-label="Loading" aria-busy="true">
        <SkeletonLoader variant="table-row" count={4} />
      </Card>
    );
  }
  if (!org.orgId) {
    return frame(<p className="text-sm text-ink-muted">Feature flags need an organization. Yours is still being set up; try again in a moment.</p>);
  }
  if (list.error) {
    const kind = changeErrorKind(list.error);
    return frame(
      <EmptyState
        icon={<FlaskConical className="h-7 w-7" aria-hidden="true" />}
        title={kind === "not-available" ? "Feature flags aren't available here yet" : "Couldn't load feature flags"}
        description={
          kind === "not-available"
            ? "This control plane doesn't run feature flags yet. Once it does, your flags appear here."
            : describeChangeError(list.error)
        }
      />
    );
  }
  if (unknownScope) {
    return frame(<p className="text-sm text-ink-muted">{`There is no deployed environment named ${env} in this project.`}</p>);
  }
  if (changes.length === 0 && declared.length === 0) {
    return frame(
      <>
        <EmptyState
          icon={<FlaskConical className="h-7 w-7" aria-hidden="true" />}
          // With a gap, "no flags" would be a claim nothing here can make.
          title={gaps.length > 0 ? "No flags to show" : "No flags yet"}
          description={
            envs.length === 0
              ? "Deploy an environment first: a flag lives in one environment and reaches the apps running there."
              : "A flag turns something on or off for your users without a deploy: for everyone, for a percentage, or as two versions you compare. Declare it in changes.yaml and deploy: it appears here, off."
          }
          actionLabel={envs.length > 0 && !lock.readOnly ? "New flag" : undefined}
          onAction={() => setCreating(true)}
        />
        <DeclarationGaps gaps={gaps} />
      </>
    );
  }

  return frame(
    <>
      <ChangeTable
        changes={changes}
        declared={{ flags: declared, actions, readOnly: lock.readOnly }}
        declares={declarations.declares}
        showEnv={!scoped}
        envNameById={envNameById}
        href={(c) => href({ kind: "experiment", changeId: c.id })}
        linksOf={linksOf}
      />
      <DeclarationGaps gaps={gaps} />
      {list.data?.truncated && (
        <p className="mt-3 text-meta text-ink-muted" data-testid="changes-truncated">
          {`Showing the first ${changes.length} flags. Pick an environment in the top bar to narrow the list.`}
        </p>
      )}
    </>
  );
}

/** A link inside a row whose name is stretched over it: lifted above the stretch so it opens its own page. */
const ROW_LINK = "relative z-10 text-ink underline decoration-ink-subtle underline-offset-2 hover:decoration-ink";

/** What the releases declare that could not be read, under the list. */
export function DeclarationGaps({ gaps }: { gaps: string[] }) {
  if (gaps.length === 0) return null;
  return (
    <div className="mt-3 space-y-1 text-meta text-ink-muted" data-testid="declaration-gaps">
      {gaps.map((gap) => (
        <p key={gap}>{gap}</p>
      ))}
    </div>
  );
}

export interface ChangeTableProps {
  changes: readonly Change[];
  /** Declared flags nobody has created yet: off, one row each beside the changes. */
  declared?: { flags: readonly DeclaredFlag[]; actions: DeclaredFlagActions; readOnly: boolean };
  /** Only a successful negative read establishes that a key is not declared. */
  declares?: (environmentId: string, key: string) => boolean | null;
  showEnv: boolean;
  envNameById: ReadonlyMap<string, string>;
  href: (c: Change) => string;
  linksOf: (at: Pick<Change, "environmentId">) => ChangeLinks;
  /** Each row's app, on a page across several apps: an App column leads, and the rows sort by key, app, environment. */
  app?: { tag: (row: Pick<Change, "project">) => ReactNode; key: (row: Pick<Change, "project">) => string };
}

type Row = { change: Change; flag?: never } | { flag: DeclaredFlag; change?: never };

const at = (row: Row) => row.change ?? row.flag;

/** The flags, by key then environment. A created flag's row opens it; a declared one's offers to turn it on. */
export function ChangeTable({ changes, declared, declares, showEnv, envNameById, href, linksOf, app }: ChangeTableProps) {
  const rows: Row[] = [...changes.map((change) => ({ change })), ...(declared?.flags ?? []).map((flag) => ({ flag }))];
  rows.sort(
    (a, b) =>
      at(a).key.localeCompare(at(b).key) ||
      (app ? app.key(at(a)).localeCompare(app.key(at(b))) : 0) ||
      (envNameById.get(at(a).environmentId) ?? "").localeCompare(envNameById.get(at(b).environmentId) ?? "")
  );
  return (
    <Card padding="none">
      <table className="w-full text-left text-ui" aria-label="Flags">
        <thead className="whitespace-nowrap text-ui text-ink-muted">
          <tr className="border-b border-border">
            {app && <th scope="col" className="px-4 py-2.5 font-medium">App</th>}
            <th scope="col" className="px-4 py-2.5 font-medium">Flag</th>
            {showEnv && <th scope="col" className="px-4 py-2.5 font-medium">Environment</th>}
            <th scope="col" className="px-4 py-2.5 font-medium">State</th>
            <th scope="col" className="px-4 py-2.5 font-medium">Who gets it</th>
            <th scope="col" className="px-4 py-2.5 font-medium">Running for</th>
            <th scope="col" className="px-4 py-2.5 font-medium">Release</th>
          </tr>
        </thead>
        <tbody>
          {rows.map((row) => {
            const { key, environmentId } = at(row);
            const { change, flag } = row;
            const envName = envNameById.get(environmentId) ?? environmentId;
            const links = linksOf(at(row));
            const description = change ? change.description : flag.declaration.description;
            const release = links.release && (
              <Link href={links.release.href} className={`${ROW_LINK} tabular-nums`} title={`${links.release.version} is running in ${envName} and declares this flag`}>
                {links.release.version}
              </Link>
            );
            return (
              // A created flag's name is the row's one link to it, stretched over the row (the cell's ::after);
              // the environment and release links sit above it.
              <tr
                key={change ? change.id : declaredRowId(flag)}
                className="relative border-b border-border-subtle align-top last:border-0 hover:bg-ink/5"
                data-testid={app ? `change-row-${app.key(at(row))}-${key}` : `change-row-${key}`}
              >
                {app && <td className="relative z-10 px-4 py-3">{app.tag(at(row))}</td>}
                <td className="max-w-md px-4 py-3">
                  {change ? (
                    <Link
                      href={href(change)}
                      className="font-mono font-medium text-ink underline-offset-2 after:absolute after:inset-0 after:content-[''] hover:underline focus-visible:outline-none focus-visible:after:ring-2 focus-visible:after:ring-inset focus-visible:after:ring-ring"
                    >
                      {key}
                    </Link>
                  ) : (
                    <span className="font-mono font-medium text-ink">{key}</span>
                  )}
                  {description && <p className="mt-0.5 line-clamp-2 text-ui text-ink-muted">{description}</p>}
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
                  {change ? (
                    <Tag>{stateLabel(change)}</Tag>
                  ) : (
                    <span className="flex items-center gap-2 whitespace-nowrap">
                      <Tag>{offLabel(flag.declaration)}</Tag>
                      {onVariantOf(flag.declaration) && (
                        <Button
                          variant="outline"
                          size="xs"
                          aria-label={`Turn on ${key} in ${envName}`}
                          onClick={() => declared!.actions.turnOn(flag)}
                          disabled={declared!.readOnly || declared!.actions.busy !== null}
                          loading={declared!.actions.busy === declaredRowId(flag)}
                        >
                          Turn on
                        </Button>
                      )}
                      <Button
                        variant="ghost"
                        size="xs"
                        aria-label={`Set up ${key} in ${envName}`}
                        onClick={() => declared!.actions.open(flag)}
                        disabled={declared!.readOnly || declared!.actions.busy !== null}
                      >
                        Set up
                      </Button>
                    </span>
                  )}
                </td>
                <td className="px-4 py-3 text-ink">{change ? deliveryPhrase(change) : "Everyone gets the default"}</td>
                <td className="px-4 py-3 tabular-nums text-ink">{change?.currentRun ? ageOf(change.currentRun.startedAt) : "—"}</td>
                <td className="px-4 py-3">
                  {change && !change.declaration ? (
                    declares?.(environmentId, key) == null ? (
                      <Tag title={`Couldn't read what the release running in ${envName} declares`}>Unknown</Tag>
                    ) : declares?.(environmentId, key) === false ? (
                      <Tag title="The release running in this environment doesn't declare this key yet">Not declared yet</Tag>
                    ) : (
                      release || <span className="text-ink">Declared</span>
                    )
                  ) : (
                    release || <span className="text-ink">Declared</span>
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
export function useChangeLinks(): (at: Pick<Change, "environmentId">) => ChangeLinks {
  const { roster, href } = useForgeConsole();
  return useMemo(() => {
    const byId = new Map(roster.envs.filter((candidate) => !!candidate.live?.id).map((candidate) => [candidate.live!.id, candidate]));
    return (change: Pick<Change, "environmentId">) => {
      const env = byId.get(change.environmentId);
      if (!env) return {};
      const version = (env.live?.release ?? "").trim();
      return {
        envHref: href({ kind: "environment", env: env.name }),
        release: version ? { version, href: href({ kind: "release", version }) } : undefined,
        siteHref: (name: string) => href({ kind: "service", name }, { env: env.name }),
        eventsHref: href({ kind: "events" }, { env: env.name }),
      };
    };
  }, [roster.envs, href]);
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
