// Copyright (c) 2025 Reliant Labs

/**
 * The apps a project holds, on its page: each app row's menu ("Move to another
 * project"), and the Settings tab's list of them. A project with a deployed app
 * lands on the app's console, not on its Overview, so Settings is where its
 * apps are reached.
 */
import { useState } from "react";

import type { AppChipModel, ProjectCatalogRow } from "@/services/projects/catalog";

import { RowMenu } from "../workflows/RowMenu";
import { AppChip } from "./AppChip";
import { useAppMoveSupport } from "./appMove";
import { MoveAppDialog } from "./MoveAppDialog";

/** The menu of one app the project holds; nothing for an app it only names. */
export function AppMoveMenu({ app, projectId, orgId }: { app: AppChipModel; projectId: string; orgId: string | undefined }) {
  const unsupported = useAppMoveSupport((s) => s.unsupported);
  const [moving, setMoving] = useState(false);
  if (!app.owns || !app.hosted || unsupported) return null;
  return (
    <>
      <RowMenu label={`Actions for ${app.name}`} actions={[{ label: "Move to another project", onSelect: () => setMoving(true) }]} />
      {moving && (
        <MoveAppDialog
          app={{ name: app.name, purgeAfter: app.hosted.purgeAfter }}
          fromProjectId={projectId}
          orgId={orgId}
          onClose={() => setMoving(false)}
        />
      )}
    </>
  );
}

/** Settings → the apps this project holds, once each. */
export function ProjectAppsSection({ row }: { row: ProjectCatalogRow }) {
  const unsupported = useAppMoveSupport((s) => s.unsupported);
  const owned = row.apps.filter((a, i) => a.owns && a.hosted && row.apps.findIndex((b) => b.name === a.name) === i);
  if (unsupported || owned.length === 0) return null;
  return (
    <section className="flex flex-col overflow-hidden rounded-xl border border-border bg-card" aria-label="Apps" data-testid="project-settings-apps">
      <div className="flex flex-col gap-0.5 border-b border-border px-4 py-3">
        <h2 className="text-ui font-medium text-foreground">Apps</h2>
        <p className="text-meta text-muted-foreground">Project sharing doesn’t limit who sees these apps.</p>
      </div>
      <ul className="divide-y divide-border-subtle">
        {owned.map((app) => (
          <li key={app.name} className="flex items-center justify-between gap-3 px-4 py-2" data-testid="project-settings-app" data-app={app.name}>
            <div className="flex min-w-0 items-center gap-2">
              <AppChip app={app} projectId={row.key} />
              <span className="truncate text-meta text-muted-foreground">
                {app.environments.length > 0 ? app.environments.join(", ") : "No live environment"}
              </span>
            </div>
            <AppMoveMenu app={app} projectId={row.key} orgId={row.project.org_id} />
          </li>
        ))}
      </ul>
    </section>
  );
}
