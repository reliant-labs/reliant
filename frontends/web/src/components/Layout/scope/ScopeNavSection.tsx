// Copyright (c) 2026 Reliant Labs

/**
 * THE NAV'S SCOPE SECTION (mockups-nav nav-zoom-A.png, nav-zoom-A-service-
 * level.png): the nav adapts to the level the shell is at, under its rows.
 *
 *   a group or tag   "In Platform": its projects, each a zoom into it
 *   a project in it  the same, the project lit (its siblings one click away)
 *   one project      "Services in control-plane": its services
 *   a service        "Other services in control-plane" (in a group or not)
 *
 * At All projects, and for a choice of several, it draws nothing: the nav's
 * own rows are the level.
 */

import { Pencil, Server } from "lucide-react";

import { useActiveOrg } from "@/hooks/useOrgs";
import { groupNotSharedWithViewer, resolveLens } from "@/lib/projectGroups";
import { cn } from "@/lib/utils";
import type { ProjectCatalogRow } from "@/services/projects/catalog";

import { consolePageOf, consolePath } from "../../Forge/Console/paths";
import { isSampleApp } from "../../Forge/Sample/sampleApp";
import { ProjectMark } from "../ProjectMark";
import { SIDEBAR_HEADING_HOVER_ACTION, SidebarHeading, SidebarRow } from "../sidebar/primitives";
import { scopeProjectsOf, sectionsAppOf, type ShellProject } from "../sidebar/shellProject";
import { openGroupEditor } from "./groupEditorStore";
import { useScopeActions, useScopeGroups } from "./scopeActions";
import { useAppServices, type AppService } from "./useAppServices";

const HEALTH_DOT: Partial<Record<AppService["health"], string>> = {
  healthy: "bg-success",
  degraded: "bg-warning",
  pending: "bg-warning",
  crash_looping: "bg-destructive",
};

function Dot({ health }: { health: AppService["health"] | undefined }) {
  const tone = health ? HEALTH_DOT[health] : undefined;
  return tone ? <span role="img" aria-label={health?.replace("_", " ")} className={cn("size-2 rounded-full", tone)} /> : null;
}

export function ScopeNavSection({ shell, pathname, onNavigate }: { shell: ShellProject; pathname: string; onNavigate: (href: string) => void }) {
  const { groups } = useScopeGroups();
  const actions = useScopeActions(pathname);
  const consolePage = consolePageOf(pathname);
  const service = consolePage?.page.kind === "workload" ? consolePage.page.name : null;

  // A service of one project: its other services (the level under the project).
  if (service && shell.mode === "one" && shell.app && !isSampleApp(shell.app)) return <ServicesSection app={shell.app} name={shell.name ?? shell.app} current={service} onNavigate={onNavigate} />;
  if (shell.lens) {
    const resolved = resolveLens(shell.lens, groups, scopeProjectsOf(shell.catalog));
    const rows = resolved.ids.flatMap((id) => shell.catalog?.rows.find((row): row is ProjectCatalogRow => row.kind === "project" && row.project.id === id) ?? []);
    const group = resolved.group;
    // An org group whose projects are private to their owners: say why it is empty, never how many.
    if (rows.length === 0 && group && groupNotSharedWithViewer(group)) return <NotSharedSection name={group.name} />;
    if (rows.length === 0) return null;
    const zoomed = shell.mode === "one" ? shell.projectId : null;
    return (
      <section data-testid="scope-nav-section" aria-label={`In ${resolved.name ?? "this group"}`}>
        <SidebarHeading
          testId="scope-nav-heading"
          actions={
            group?.canEdit ? (
              <button type="button" className={SIDEBAR_HEADING_HOVER_ACTION} aria-label={`Edit ${group.name}`} onClick={() => openGroupEditor({ mode: "edit", group })}>
                <Pencil className="size-3.5" aria-hidden="true" />
              </button>
            ) : undefined
          }
        >
          In {resolved.name ?? "this group"}
        </SidebarHeading>
        <div className="space-y-0.5 px-2">
          {rows.map((row) => (
            <ScopeProjectRow key={row.project.id} row={row} current={row.project.id === zoomed} onOpen={() => actions.zoomInto(row)} />
          ))}
        </div>
      </section>
    );
  }
  // The forge tour's sample app reads its own scope (fixtures/scope.tsx), never the live services.
  if (shell.mode !== "one" || !shell.app || isSampleApp(shell.app)) return null;
  return <ServicesSection app={shell.app} name={shell.name ?? shell.app} current={service} onNavigate={onNavigate} />;
}

/** The lens of an org group none of whose projects is shared with the viewer. */
function NotSharedSection({ name }: { name: string }) {
  const { active } = useActiveOrg();
  return (
    <section data-testid="scope-nav-not-shared" aria-label={`In ${name}`}>
      <SidebarHeading testId="scope-nav-heading">In {name}</SidebarHeading>
      <p className="px-4 py-1 text-meta text-muted-foreground">
        Its projects aren’t shared with you yet. Ask the people who own them to share them with {active?.name ?? "your organization"}.
      </p>
    </section>
  );
}

/** A project of the lens: its mark, its name, and a dot when one of its services is not healthy. */
function ScopeProjectRow({ row, current, onOpen }: { row: ProjectCatalogRow; current: boolean; onOpen: () => void }) {
  const { services } = useAppServices(sectionsAppOf(row));
  const worst = services?.find((s) => s.health !== "healthy" && HEALTH_DOT[s.health])?.health ?? (services?.length ? "healthy" : undefined);
  return (
    <SidebarRow
      icon={<ProjectMark name={row.name} id={row.key} className="size-4" />}
      label={row.name}
      onClick={onOpen}
      current={current}
      trail={<Dot health={worst} />}
      testId={`scope-nav-project-${row.project.id}`}
    />
  );
}

function ServicesSection({ app, name, current, onNavigate }: { app: string; name: string; current: string | null; onNavigate: (href: string) => void }) {
  const { services } = useAppServices(app);
  const listed = (services ?? []).filter((s) => s.name !== current);
  if (listed.length === 0) return null;
  return (
    <section data-testid="scope-nav-services" aria-label={`Services in ${name}`}>
      <SidebarHeading>{current ? `Other services in ${name}` : `Services in ${name}`}</SidebarHeading>
      <div className="space-y-0.5 px-2">
        {listed.map((s) => {
          const href = consolePath(app, { kind: "workload", env: s.env || "prod", name: s.name });
          return (
            <SidebarRow
              key={s.name}
              icon={<Server className="size-4" aria-hidden="true" />}
              label={s.name}
              href={href}
              onClick={() => onNavigate(href)}
              trail={s.kind === "job" || s.kind === "cronjob" ? <span>{s.kind === "job" ? "job" : "cron"}</span> : <Dot health={s.health} />}
              testId={`scope-nav-service-${s.name}`}
            />
          );
        })}
      </div>
    </section>
  );
}
