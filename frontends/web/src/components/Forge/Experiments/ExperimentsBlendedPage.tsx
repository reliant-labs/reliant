// Copyright (c) 2026 Reliant Labs

/**
 * Experiments across several apps, BLENDED (dev-docs/design/group-console.md):
 * the one-app page's changes table with every shown app's changes in it, one
 * row per change per environment, each tagged with its app and environment.
 *
 * ONE ListChanges read over the shown apps (ListChangesRequest.projects,
 * hooks/changes-queries.ts useChangesAcross), each change naming its app
 * (Change.project). The top bar's environment narrows it: a change is kept
 * when its environment is one of the shown apps' environments of that name
 * (strict: no app is shown in another environment); All keeps every one.
 *
 * "New change" asks which app, then opens that app's new-change form
 * (NewChangeDialog) over its environments: a change lives in one app's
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
import { consolePath } from "../Console/paths";
import { useObsReadOnly } from "../Observability/obsReadOnly";
import type { ChangeLinks } from "./changeLinks";
import { ChangeTable } from "./ExperimentsPage";
import { NewChangeDialog, type NewChangeEnv } from "./NewChangeDialog";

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
  const linksOf = useMemo(
    () =>
      (change: Change): ChangeLinks => {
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
    () => (creatingFor ? [...new Set(changes.filter((c) => c.project === creatingFor.app && c.declaration).map((c) => c.key))].sort() : []),
    [changes, creatingFor]
  );
  const unavailable = !!list.error && changeErrorKind(list.error) === "not-available";

  let body: ReactNode;
  if (scope.shown.length === 0) body = null;
  else if (list.tooMany) {
    body = (
      <p className="text-ui text-ink-muted" data-testid="experiments-too-many">{`One list covers at most ${CHANGES_MAX_PROJECTS} apps. Narrow the selection to see their changes together.`}</p>
    );
  } else if (!org.isLoading && !org.orgId) {
    body = <p className="text-ui text-ink-muted">Experiments need an organization. Yours is still being set up; try again in a moment.</p>;
  } else if (list.error && !list.data) {
    body = (
      <EmptyState
        icon={<FlaskConical className="h-7 w-7" aria-hidden="true" />}
        title={unavailable ? "Experiments aren't available here yet" : "Couldn't load experiments"}
        description={unavailable ? "This control plane doesn't run Forge Changes yet. Once it does, every app's changes appear here." : describeChangeError(list.error)}
      />
    );
  } else if (org.isLoading || scope.loading || !list.data) {
    body = (
      <Card padding="none" aria-label="Loading" aria-busy="true">
        <SkeletonLoader variant="table-row" count={4} />
      </Card>
    );
  } else if (changes.length === 0 && list.data.incomplete) {
    body = (
      <EmptyState
        icon={<FlaskConical className="h-7 w-7" aria-hidden="true" />}
        title="Changes across apps aren't available here yet"
        description="This control plane lists changes one app at a time. Each app's own Experiments page lists its changes."
      />
    );
  } else if (changes.length === 0) {
    body = (
      <EmptyState
        icon={<FlaskConical className="h-7 w-7" aria-hidden="true" />}
        title="No changes yet"
        description="A change lets you turn something on for everyone, for a share of your users, or compare two versions — without a deploy. Declare it in an app's changes.yaml, then decide who gets it here."
        actionLabel={canCreate ? "New change" : undefined}
        onAction={startNew}
      />
    );
  } else {
    body = (
      <>
        <ChangeTable
          changes={changes}
          showEnv
          envNameById={envNameById}
          href={(change) => consolePath(change.project ?? "", { kind: "experiment", changeId: change.id })}
          linksOf={linksOf}
          app={
            blendTagged(scope)
              ? {
                  key: (change) => change.project ?? "",
                  tag: (change) => {
                    const app = appByName.get(change.project ?? "");
                    return app ? <AppTag app={app} href={consolePath(app.app, props.page)} /> : null;
                  },
                }
              : undefined
          }
        />
        {list.data.incomplete && (
          <p className="mt-3 text-meta text-ink-muted" data-testid="changes-incomplete">
            This control plane lists changes one app at a time, so this list may miss some. Each app&apos;s own Experiments page lists all of its changes.
          </p>
        )}
        {list.data.truncated && (
          <p className="mt-3 text-meta text-ink-muted" data-testid="changes-truncated">
            {`Showing the first ${list.data.changes.length} changes. Pick an environment in the top bar or narrow the apps.`}
          </p>
        )}
      </>
    );
  }

  return (
    <div className="min-w-0 space-y-4" data-testid="experiments-blended">
      <BlendHeader
        title="Experiments"
        scope={scope}
        controls={
          <Button variant="primary" size="sm" onClick={startNew} disabled={!canCreate} data-testid="experiments-new" leftIcon={<Plus />}>
            New change
          </Button>
        }
      />
      {body}
      <Modal open={picking} onClose={() => setPicking(false)} title="New change" description="A change lives in one app's environment. Which app is it for?" size="sm">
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
          changeHref={(changeId) => consolePath(creatingFor.app, { kind: "experiment", changeId })}
        />
      )}
    </div>
  );
}
