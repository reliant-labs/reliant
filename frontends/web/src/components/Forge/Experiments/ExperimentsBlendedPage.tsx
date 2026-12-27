// Copyright (c) 2026 Reliant Labs

/**
 * Feature flags and experiments across several apps, BLENDED
 * (dev-docs/design/group-console.md): the one-app page's table with every
 * shown app's flags in it, one row per flag per environment, each tagged with
 * its app and environment.
 *
 * ONE ListChanges read over the shown apps (ListChangesRequest.projects,
 * hooks/changes-queries.ts useChangesAcross), each change naming its app
 * (Change.project). The top bar's environment narrows it: a change is kept
 * when its environment is one of the shown apps' environments of that name
 * (strict: no app is shown in another environment); All keeps every one.
 *
 * A flag an app's release declares is listed, off, before anyone creates it
 * (declaredFlags.ts).
 *
 * "New flag" asks which app, then opens that app's new-flag form
 * (NewChangeDialog) over its environments: a flag lives in one app's
 * environment.
 */

import { useMemo, useState, type ReactNode } from "react";
import { FlaskConical, Plus } from "lucide-react";

import Button from "@/components/forge-ui/button";
import Card from "@/components/forge-ui/card";
import EmptyState from "@/components/forge-ui/empty_state";
import Modal from "@/components/forge-ui/modal";
import SkeletonLoader from "@/components/forge-ui/skeleton_loader";
import { ProjectMark } from "@/components/Layout/ProjectMark";
import { CHANGES_MAX_PROJECTS, useChangesAcross, useChangesOrg } from "@/hooks/changes-queries";
import type { Change } from "@/services/controlPlane/changes/changesTypes";
import { changeErrorKind, describeChangeError } from "@/services/controlPlane/changes/errors";

import { AppTag, BlendHeader, blendTagged, useBlendScope, type BlendedApp, type BlendedPageProps } from "../Console/blend";
import { ENV_ALL } from "../Console/envScope";
import { consolePath, withSearch } from "../Console/paths";
import { useObsReadOnly } from "../Observability/obsReadOnly";
import type { ChangeLinks } from "./changeLinks";
import { undraftedFlags, useDeclarations } from "./declaredFlags";
import { ChangeTable, DeclarationGaps } from "./ExperimentsPage";
import { NewChangeDialog, type NewChangeEnv } from "./NewChangeDialog";
import { useDeclaredFlagActions } from "./useDeclaredFlagActions";

/** An app's environments a change can live in: its long-lived ones (useApps), prod first. */
function liveEnvsOf(app: BlendedApp): NewChangeEnv[] {
  return (app.summary?.envs ?? []).filter((env) => !env.preview && !!env.id).map((env) => ({ id: env.id, name: env.name }));
}

export function ExperimentsBlendedPage(props: BlendedPageProps) {
  const scope = useBlendScope(props);
  const lock = useObsReadOnly();
  const org = useChangesOrg();
  const names = useMemo(() => scope.shown.map((app) => app.app), [scope.shown]);
  const list = useChangesAcross(org.orgId, names);
  const appByName = useMemo(() => new Map(scope.shown.map((app) => [app.app, app])), [scope.shown]);
  // Every environment of the shown apps, by id: a change's environment name and links.
  const envById = useMemo(() => {
    const byId = new Map<string, { app: BlendedApp; name: string; release: string }>();
    for (const app of scope.shown) for (const env of app.summary?.envs ?? []) byId.set(env.id, { app, name: env.name, release: env.release });
    return byId;
  }, [scope.shown]);
  const envNameById = useMemo(() => new Map([...envById].map(([id, env]) => [id, env.name])), [envById]);
  const inScope = useMemo(() => new Set(scope.shown.flatMap((app) => app.envs.map((env) => env.id))), [scope.shown]);
  const changes = useMemo(
    () => (list.data?.changes ?? []).filter((change) => appByName.has(change.project ?? "") && (scope.env === ENV_ALL || inScope.has(change.environmentId))),
    [list.data, appByName, scope.env, inScope]
  );
  // Previews are asked about only when selected, just as on the single-app page.
  const declarationEnvs = useMemo(
    () => (list.tooMany ? [] : scope.shown.flatMap((app) => (app.summary?.envs ?? [])
      .filter((env) => !!env.id && (!env.preview || env.name === scope.env))
      .map((env) => ({ id: env.id, name: scope.shown.length > 1 ? `${app.name} ${env.name}` : env.name })))),
    [scope.shown, scope.env, list.tooMany]
  );
  const declarations = useDeclarations(declarationEnvs);
  const shownIds = useMemo(() => new Set(declarationEnvs.filter((env) => scope.env === ENV_ALL || inScope.has(env.id)).map((env) => env.id)), [declarationEnvs, scope.env, inScope]);
  const declared = useMemo(
    () =>
      undraftedFlags(declarations.environments, list.data?.changes ?? [])
        .filter((flag) => shownIds.has(flag.environmentId))
        .map((flag) => ({ ...flag, project: envById.get(flag.environmentId)?.app.app ?? flag.project })),
    [declarations.environments, list.data, shownIds, envById]
  );
  const gaps = declarations.gaps(shownIds);
  const actions = useDeclaredFlagActions({
    hrefOf: (flag, changeId, search) => withSearch(consolePath(flag.project, { kind: "experiment", changeId }), search),
    envNameOf: (id) => envNameById.get(id) ?? id,
  });
  const linksOf = useMemo(
    () =>
      (change: Pick<Change, "environmentId">): ChangeLinks => {
        const env = envById.get(change.environmentId);
        if (!env) return {};
        const app = env.app.app;
        const version = env.release.trim();
        return {
          envHref: consolePath(app, { kind: "environment", env: env.name }),
          release: version ? { version, href: consolePath(app, { kind: "release", version }) } : undefined,
        };
      },
    [envById]
  );

  const [picking, setPicking] = useState(false);
  const [creatingFor, setCreatingFor] = useState<BlendedApp | null>(null);
  const creatable = scope.shown.filter((app) => liveEnvsOf(app).length > 0);
  const canCreate = creatable.length > 0 && !!org.orgId && !lock.readOnly;
  const startNew = () => {
    if (creatable.length === 1) setCreatingFor(creatable[0]!);
    else setPicking(true);
  };
  const createEnvs = creatingFor ? liveEnvsOf(creatingFor) : [];
  const declaredKeys = useMemo(
    () =>
      creatingFor
        ? [
            ...new Set([
              ...changes.filter((c) => c.project === creatingFor.app && c.declaration).map((c) => c.key),
              ...declarations.environments.filter((e) => envById.get(e.environmentId)?.app.app === creatingFor.app).flatMap((e) => e.changes.map((c) => c.key)),
            ]),
          ].sort()
        : [],
    [changes, creatingFor, declarations.environments, envById]
  );
  const unavailable = !!list.error && changeErrorKind(list.error) === "not-available";

  let body: ReactNode;
  if (scope.shown.length === 0) body = null;
  else if (list.tooMany) {
    body = (
      <p className="text-ui text-ink-muted" data-testid="experiments-too-many">{`One list covers at most ${CHANGES_MAX_PROJECTS} apps. Narrow the selection to see their changes together.`}</p>
    );
  } else if (!org.isLoading && !org.orgId) {
    body = <p className="text-ui text-ink-muted">Feature flags need an organization. Yours is still being set up; try again in a moment.</p>;
  } else if (list.error && !list.data) {
    body = (
      <EmptyState
        icon={<FlaskConical className="h-7 w-7" aria-hidden="true" />}
        title={unavailable ? "Feature flags aren't available here yet" : "Couldn't load feature flags"}
        description={unavailable ? "This control plane doesn't run feature flags yet. Once it does, every app's flags appear here." : describeChangeError(list.error)}
      />
    );
  } else if (org.isLoading || scope.loading || !list.data || declarations.loading) {
    body = (
      <Card padding="none" aria-label="Loading" aria-busy="true">
        <SkeletonLoader variant="table-row" count={4} />
      </Card>
    );
  } else if (changes.length === 0 && declared.length === 0 && list.data.incomplete) {
    body = (
      <EmptyState
        icon={<FlaskConical className="h-7 w-7" aria-hidden="true" />}
        title="Flags across apps aren't available here yet"
        description="This control plane lists flags one app at a time. Each app's own page lists its flags."
      />
    );
  } else if (changes.length === 0 && declared.length === 0) {
    body = (
      <>
        <EmptyState
          icon={<FlaskConical className="h-7 w-7" aria-hidden="true" />}
          title={gaps.length > 0 ? "No flags to show" : "No flags yet"}
          description="A flag turns something on or off for your users without a deploy: for everyone, for a percentage, or as two versions you compare. Declare it in an app's changes.yaml and deploy: it appears here, off."
          actionLabel={canCreate ? "New flag" : undefined}
          onAction={startNew}
        />
        <DeclarationGaps gaps={gaps} />
      </>
    );
  } else {
    body = (
      <>
        <ChangeTable
          changes={changes}
          declared={{ flags: declared, actions, readOnly: lock.readOnly }}
          declares={declarations.declares}
          showEnv
          envNameById={envNameById}
          href={(change) => consolePath(change.project ?? "", { kind: "experiment", changeId: change.id })}
          linksOf={linksOf}
          app={
            blendTagged(scope)
              ? {
                  key: (row) => row.project,
                  tag: (row) => {
                    const app = appByName.get(row.project);
                    return app ? <AppTag app={app} href={consolePath(app.app, props.page)} /> : null;
                  },
                }
              : undefined
          }
        />
        <DeclarationGaps gaps={gaps} />
        {list.data.incomplete && (
          <p className="mt-3 text-meta text-ink-muted" data-testid="changes-incomplete">
            This control plane lists flags one app at a time, so this list may miss some. Each app&apos;s own page lists all of its flags.
          </p>
        )}
        {list.data.truncated && (
          <p className="mt-3 text-meta text-ink-muted" data-testid="changes-truncated">
            {`Showing the first ${list.data.changes.length} flags. Pick an environment in the top bar or narrow the apps.`}
          </p>
        )}
      </>
    );
  }

  return (
    <div className="min-w-0 space-y-4" data-testid="experiments-blended">
      <BlendHeader
        title="Feature flags & experiments"
        scope={scope}
        controls={
          <Button variant="primary" size="sm" onClick={startNew} disabled={!canCreate} data-testid="experiments-new" leftIcon={<Plus />}>
            New flag
          </Button>
        }
      />
      {actions.ui}
      {body}
      <Modal open={picking} onClose={() => setPicking(false)} title="New flag" description="A flag lives in one app's environment. Which app is it for?" size="sm">
        <ul className="space-y-1" data-testid="experiments-pick-app">
          {creatable.map((app) => (
            <li key={app.key}>
              <button
                type="button"
                className="flex w-full items-center gap-2 rounded-md px-2 py-2 text-left text-ui text-ink hover:bg-ink/5 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
                onClick={() => {
                  setPicking(false);
                  setCreatingFor(app);
                }}
                data-testid={`experiments-pick-${app.app}`}
              >
                <ProjectMark name={app.name} id={app.key} />
                {app.name}
              </button>
            </li>
          ))}
        </ul>
      </Modal>
      {creatingFor && (
        <NewChangeDialog
          key={creatingFor.app}
          open
          onClose={() => setCreatingFor(null)}
          envs={createEnvs}
          defaultEnvId={createEnvs.find((env) => env.name === scope.env)?.id ?? createEnvs[0]?.id ?? ""}
          declaredKeys={declaredKeys}
          declares={declarations.declares}
          changeHref={(changeId) => consolePath(creatingFor.app, { kind: "experiment", changeId })}
        />
      )}
    </div>
  );
}
