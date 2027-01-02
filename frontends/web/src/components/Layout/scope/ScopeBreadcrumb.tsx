// Copyright (c) 2026 Reliant Labs

/**
 * THE BREADCRUMB ZOOM BAR (folders, owner 2026-11-29; mockups-nav
 * nav-zoom-A.png, nav-zoom-A-service-level.png): the levels the shell is at,
 * at the top of the content, each one a way to move.
 *
 *   All projects / Platform ⌄ / Project ⌄                 a folder (or a tag)
 *   All projects / Platform / control-plane ⌄ / Service ⌄ one project in it
 *   All projects / Platform / control-plane / admin-server ⌄   one service
 *
 * The deepest level is a dropdown of its siblings (the other folders and tags;
 * the folder's other projects; the project's other services); the levels above
 * it are links up. A placeholder after it ("Project", "Service") zooms in:
 * its menu lists what is below, a project's services one › away. Without a
 * lens the trail is All projects / <project> / <service>, and several chosen
 * by hand read "N projects".
 *
 * The page's own trail (Releases › v1.18.0) follows the levels. Every move is
 * scope/scopeActions.ts's, so the switcher and this bar agree.
 *
 * At phone width only the current level keeps its name: the levels above it
 * are their icons (named for assistive technology), and the placeholders and
 * the page's trail go. Inside a folder or tag All projects goes too: the
 * folder's icon leads up to it. The nav's drawer lists what a placeholder does
 * (ScopeNavSection), and the page carries its own title.
 */

import React, { useMemo, useRef, useState } from "react";
import { Check, ChevronDown, ChevronRight, LayoutGrid, Pencil, Search, Server, Users } from "lucide-react";

import Link from "@/components/forge-ui/link";
import Popover from "@/components/forge-ui/popover";
import { useFolderCreators } from "@/hooks/useFolderCreators";
import { latestSearch } from "@/lib/chatRoute";
import { resolveLens, tagRuleLabel, type ScopeGroup } from "@/lib/projectGroups";
import { lensKey, type ScopeLens } from "@/lib/urlState/shellScope";
import { cn } from "@/lib/utils";
import type { ProjectCatalogRow } from "@/services/projects/catalog";

import type { ConsoleScopeBarProps } from "../../Forge/Console/consoleScopeBar";
import { consolePath, type ConsolePage } from "../../Forge/Console/paths";
import { appDisplayName } from "../../Forge/Sample/sampleApp";
import { useSelectorCatalog } from "../../Projects/ProjectSelector";
import { useShareProjectDialog } from "../../Sharing/ProjectShareState";
import { canShareFolder } from "../../Sharing/shareTargets";
import { ProjectMark, ProjectMarkScope } from "../ProjectMark";
import { navigateWithLens, navigateWithShellScope } from "../shellScopeNav";
import { rowForRef, scopeProjectsOf, sectionsAppOf, useScopeMarkPeers } from "../sidebar/shellProject";
import { openGroupEditor } from "./groupEditorStore";
import { GroupMark, TagMark, TagText } from "./ScopeMarks";
import { useScopeActions, useScopeGroups, useScopeNow } from "./scopeActions";
import { useAppServices, type AppService } from "./useAppServices";
import { useCanEditFolder } from "./useCanEditFolder";

// ── The levels ──────────────────────────────────────────────────────────────

export type ScopeLevel =
  | { kind: "all"; current: boolean }
  | { kind: "several"; count: number; current: boolean }
  | { kind: "lens"; lens: ScopeLens; current: boolean }
  /** A placeholder: zoom into one of the lens's projects. */
  | { kind: "pick-project" }
  | { kind: "project"; app: string; current: boolean }
  /** A placeholder: zoom into one of the project's services. */
  | { kind: "pick-service"; app: string }
  | { kind: "service"; app: string; name: string; env: string };

/**
 * The bar's levels for the scope on screen and the console page. `across`:
 * the page shows every project in scope (severalModeOf is not "one"), so the
 * console's app is the focus, not a level.
 */
export function scopeLevels({
  mode,
  lens,
  count,
  app,
  page,
  across,
}: {
  mode: "one" | "many" | "all";
  lens: ScopeLens | null;
  count: number;
  app: string;
  page: ConsolePage;
  across: boolean;
}): ScopeLevel[] {
  const service = page.kind === "workload" ? { name: page.name, env: page.env } : page.kind === "service" ? { name: page.name, env: "" } : null;
  const projectShown = mode === "one" || !across;
  const levels: ScopeLevel[] = [{ kind: "all", current: mode === "all" && !projectShown }];
  if (lens) levels.push({ kind: "lens", lens, current: mode === "many" && !projectShown });
  else if (mode === "many" && !projectShown) levels.push({ kind: "several", count, current: true });
  if (!projectShown) {
    if (lens) levels.push({ kind: "pick-project" });
    return levels;
  }
  levels.push({ kind: "project", app, current: !service });
  if (service) levels.push({ kind: "service", app, name: service.name, env: service.env });
  else if (page.kind === "overview") levels.push({ kind: "pick-service", app });
  return levels;
}

// ── The bar ─────────────────────────────────────────────────────────────────

const SEGMENT =
  "inline-flex h-7 min-w-0 items-center gap-1.5 rounded-md px-1.5 text-ui text-muted-foreground transition-colors hover:bg-foreground/5 hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring";
const CURRENT = "font-medium text-foreground";
/** A level above the current one, at phone width: its icon, with its label for assistive technology only. */
const ABOVE = "max-sm:shrink-0";
const ABOVE_LABEL = "max-sm:sr-only";

const isPlaceholder = (level: ScopeLevel) => level.kind === "pick-project" || level.kind === "pick-service";

function Slash({ className }: { className?: string }) {
  return (
    <span aria-hidden="true" className={cn("select-none px-0.5 text-muted-foreground/60", className)}>
      /
    </span>
  );
}

export function ScopeBreadcrumb({ app, page, crumbs, across, pathname }: ConsoleScopeBarProps) {
  const now = useScopeNow();
  const mode = now.scope?.mode ?? "one";
  const count = now.scope?.mode === "many" ? now.scope.projectIds.length : 0;
  const levels = useMemo(() => scopeLevels({ mode, lens: now.lens, count, app, page, across }), [mode, now.lens, count, app, page, across]);
  // A workload's own crumbs ("Overview › api") are the levels already.
  const pageCrumbs = page.kind === "workload" || page.kind === "service" ? [] : crumbs;
  const actions = useScopeActions(pathname);
  // Inside a folder or tag there is one level more: at phone width All projects gives its room to the names.
  const inLens = levels.some((level) => level.kind === "lens" && !level.current);
  // The scope's projects, so a project's mark here is the one the nav draws (ProjectMark.tsx).
  const markPeers = useScopeMarkPeers();

  const bar = (
    <nav aria-label="Breadcrumb" className="flex min-w-0 flex-1 items-center gap-0.5" data-testid="scope-breadcrumb">
      {levels.map((level, i) => (
        <React.Fragment key={`${level.kind}:${i}`}>
          {i > 0 ? <Slash className={isPlaceholder(level) || (inLens && i === 1) ? "max-sm:hidden" : undefined} /> : null}
          <LevelSegment level={level} pathname={pathname} actions={actions} inLens={inLens} />
        </React.Fragment>
      ))}
      {pageCrumbs.map((crumb, index) => (
        <span key={`${crumb.label}:${index}`} className="flex min-w-0 items-center gap-0.5 max-sm:hidden">
          <span aria-hidden="true" className="px-0.5 text-muted-foreground/60">
            ›
          </span>
          {crumb.href ? (
            <Link href={crumb.href} className="truncate px-1 text-ui text-muted-foreground hover:text-foreground">
              {crumb.label}
            </Link>
          ) : (
            <span aria-current="page" className="truncate px-1 text-ui font-medium text-foreground">
              {crumb.label}
            </span>
          )}
        </span>
      ))}
    </nav>
  );
  return <ProjectMarkScope projects={markPeers}>{bar}</ProjectMarkScope>;
}

type Actions = ReturnType<typeof useScopeActions>;

function LevelSegment({ level, pathname, actions, inLens }: { level: ScopeLevel; pathname: string; actions: Actions; inLens: boolean }) {
  const now = useScopeNow();
  const { groups } = useScopeGroups();
  const { catalog: full } = useSelectorCatalog(undefined);
  switch (level.kind) {
    case "all":
      return (
        <button type="button" className={cn(SEGMENT, "shrink-0", level.current && CURRENT, inLens && "max-sm:hidden")} aria-current={level.current ? "page" : undefined} onClick={actions.goAll} data-testid="scope-crumb-all">
          <LayoutGrid className="size-4 shrink-0" aria-hidden="true" />
          <span className={level.current ? undefined : ABOVE_LABEL}>All projects</span>
        </button>
      );
    case "several":
      return (
        <span className={cn(SEGMENT, CURRENT, "hover:bg-transparent")} aria-current="page">
          {level.count} projects
        </span>
      );
    case "lens": {
      const resolved = resolveLens(level.lens, groups, scopeProjectsOf(full));
      const label = resolved.name ?? (level.lens.kind === "group" ? "Folder" : tagRuleLabel(level.lens.tags));
      const mark = level.lens.kind === "group" ? <GroupMark className="size-4 rounded" /> : <TagMark className="size-4 rounded border-0" />;
      if (!level.current) {
        return (
          <button type="button" className={cn(SEGMENT, ABOVE)} onClick={() => navigateWithLens(level.lens)} data-testid="scope-crumb-lens">
            {mark}
            <span className={cn("truncate", ABOVE_LABEL)}>{label}</span>
          </button>
        );
      }
      return <FolderCrumb label={label} icon={mark} lens={level.lens} actions={actions} />;
    }
    case "pick-project":
      return (
        <CrumbMenu label="Project" placeholder testId="scope-crumb-project" menuLabel="Zoom into a project">
          {(close) => <ZoomMenu lens={now.lens} onClose={close} actions={actions} pathname={pathname} />}
        </CrumbMenu>
      );
    case "project": {
      const row = rowForRef(full, { kind: "app", name: level.app });
      const name = row?.name ?? appDisplayName(level.app);
      const mark = <ProjectMark name={name} id={row?.key} className="size-4" />;
      if (!level.current) {
        return (
          <button
            type="button"
            className={cn(SEGMENT, ABOVE)}
            onClick={() => {
              if (row?.kind === "project") actions.zoomInto(row, consolePath(level.app, { kind: "overview" }));
              else navigateWithShellScope(undefined, { to: consolePath(level.app, { kind: "overview" }) });
            }}
            data-testid="scope-crumb-project"
          >
            {mark}
            <span className={cn("truncate", ABOVE_LABEL)}>{name}</span>
          </button>
        );
      }
      return (
        <CrumbMenu label={name} icon={mark} current testId="scope-crumb-project" menuLabel="Switch project">
          {(close) => <ZoomMenu lens={now.lens} onClose={close} actions={actions} pathname={pathname} selectedApp={level.app} />}
        </CrumbMenu>
      );
    }
    case "pick-service":
      return (
        <CrumbMenu label="Service" placeholder testId="scope-crumb-service" menuLabel="Zoom into a service">
          {(close) => <ServiceMenu app={level.app} onClose={close} />}
        </CrumbMenu>
      );
    case "service":
      return (
        <CrumbMenu label={level.name} icon={<Server className="size-4 shrink-0" aria-hidden="true" />} current testId="scope-crumb-service" menuLabel="Switch service">
          {(close) => <ServiceMenu app={level.app} selected={level.name} onClose={close} />}
        </CrumbMenu>
      );
  }
}

// ── A segment's menu ────────────────────────────────────────────────────────

/** The folder on screen. Its menu closes as the Share dialog opens, so the dialog is mounted here. */
function FolderCrumb({ label, icon, lens, actions }: { label: string; icon: React.ReactNode; lens: ScopeLens; actions: Actions }) {
  const share = useShareProjectDialog();
  return (
    <>
      <CrumbMenu label={label} icon={icon} current testId="scope-crumb-lens" menuLabel="Switch folder">
        {(close) => <LensMenu current={lens} onClose={close} actions={actions} onShare={share.openFolderShare} />}
      </CrumbMenu>
      {share.dialog}
    </>
  );
}

function CrumbMenu({
  label,
  icon,
  current,
  placeholder,
  testId,
  menuLabel,
  children,
}: {
  label: string;
  icon?: React.ReactNode;
  current?: boolean;
  placeholder?: boolean;
  testId: string;
  menuLabel: string;
  children: (close: () => void) => React.ReactNode;
}) {
  const [open, setOpen] = useState(false);
  return (
    <Popover
      open={open}
      onOpenChange={setOpen}
      align="left"
      label={menuLabel}
      panelClassName="overflow-hidden"
      onOpenFocus={(panel) => panel.querySelector<HTMLElement>("input,[role=option]")?.focus({ preventScroll: true })}
      trigger={(props) => (
        <button
          {...props}
          type="button"
          data-testid={testId}
          aria-current={current ? "page" : undefined}
          className={cn(SEGMENT, current && CURRENT, placeholder && "bg-foreground/[0.06] text-muted-foreground max-sm:hidden", open && "bg-foreground/10")}
        >
          {icon}
          <span className="truncate">{label}</span>
          <ChevronDown className="size-3.5 shrink-0 text-muted-foreground" aria-hidden="true" />
        </button>
      )}
    >
      {({ close }) => <div className="w-[min(21rem,calc(100vw-1rem))]">{children(close)}</div>}
    </Popover>
  );
}

function MenuFooter({ children }: { children: React.ReactNode }) {
  return <div className="flex items-center gap-3 border-t border-border px-3 py-2 text-meta text-muted-foreground">{children}</div>;
}

function Kbd({ children }: { children: React.ReactNode }) {
  return <kbd className="inline-flex h-5 min-w-5 items-center justify-center rounded-md border border-border px-1 font-sans text-meta text-muted-foreground">{children}</kbd>;
}

const OPTION = "flex w-full cursor-pointer items-center gap-2.5 rounded-md px-2 text-left text-ui text-foreground hover:bg-foreground/5 focus:bg-foreground/5 focus:outline-none";

/** The other folders and tags, to switch the lens; Share, and Edit folder where the editor has something for the viewer. Two folders of one name show their creators. */
function LensMenu({ current, onClose, actions, onShare }: { current: ScopeLens; onClose: () => void; actions: Actions; onShare: (group: ScopeGroup) => void }) {
  const { groups } = useScopeGroups();
  const currentKey = lensKey(current);
  const creators = useFolderCreators(groups);
  const canEditFolder = useCanEditFolder();
  const shown = current.kind === "group" ? groups.find((g) => g.id === current.groupId) : undefined;
  const shareable = shown && canShareFolder(shown) ? shown : undefined;
  const editable = shown && canEditFolder(shown) ? shown : undefined;
  const go = (lens: ScopeLens) => {
    onClose();
    actions.goLens(lens);
  };
  return (
    <div data-testid="scope-lens-menu">
      <div role="listbox" aria-label="Folders" className="max-h-80 overflow-y-auto p-1">
        {groups.map((group) => {
          const key = lensKey({ kind: "group", groupId: group.id });
          return (
            <button key={group.id} type="button" role="option" aria-selected={key === currentKey} className={cn(OPTION, "h-9")} onClick={() => go({ kind: "group", groupId: group.id })}>
              <GroupMark className="size-5" />
              <span className="min-w-0 flex-1 truncate text-foreground">{group.name}</span>
              {creators.has(group.id) ? <span className="max-w-[10rem] truncate text-meta text-muted-foreground">by {creators.get(group.id)}</span> : null}
              <span className="text-meta text-muted-foreground">{group.memberIds.length}</span>
              <Check className={cn("size-4 text-primary-ink", key !== currentKey && "invisible")} aria-hidden="true" />
            </button>
          );
        })}
        {current.kind === "tag" ? (
          <div className={cn(OPTION, "h-9 cursor-default hover:bg-transparent")} aria-current="true">
            <TagMark className="size-5" />
            <TagText tag={tagRuleLabel(current.tags)} className="min-w-0 flex-1 truncate" />
            <Check className="size-4 text-primary-ink" aria-hidden="true" />
          </div>
        ) : null}
      </div>
      {shareable || editable ? (
        <div className="border-t border-border p-1">
          {shareable ? (
            <button
              type="button"
              className={cn(OPTION, "h-8 text-muted-foreground")}
              onClick={() => {
                onClose();
                onShare(shareable);
              }}
              data-testid="scope-crumb-share-group"
            >
              <Users className="size-3.5" aria-hidden="true" />
              Share
            </button>
          ) : null}
          {editable ? (
            <button
              type="button"
              className={cn(OPTION, "h-8 text-muted-foreground")}
              onClick={() => {
                onClose();
                openGroupEditor({ mode: "edit", group: editable });
              }}
              data-testid="scope-crumb-edit-group"
            >
              <Pencil className="size-3.5" aria-hidden="true" />
              Edit folder
            </button>
          ) : null}
        </div>
      ) : null}
    </div>
  );
}

const HEALTH_DOT: Partial<Record<AppService["health"], string>> = {
  healthy: "bg-success",
  degraded: "bg-warning",
  pending: "bg-warning",
  crash_looping: "bg-destructive",
};

function HealthDot({ health }: { health: AppService["health"] }) {
  const tone = HEALTH_DOT[health];
  return tone ? <span role="img" aria-label={health.replace("_", " ")} className={cn("size-2 shrink-0 rounded-full", tone)} /> : <span className="size-2 shrink-0" />;
}

/**
 * Zoom into a project: the lens's projects (else every project), each with
 * its services a › away. ↵ opens the project, → shows its services, ⌫ in an
 * empty search goes up a level.
 */
function ZoomMenu({
  lens,
  onClose,
  actions,
  pathname,
  selectedApp,
}: {
  lens: ScopeLens | null;
  onClose: () => void;
  actions: Actions;
  pathname: string;
  selectedApp?: string;
}) {
  const { catalog } = useSelectorCatalog(undefined);
  const { groups } = useScopeGroups();
  const [query, setQuery] = useState("");
  const [expanded, setExpanded] = useState<string | null>(null);
  const [active, setActive] = useState(0);
  const inputRef = useRef<HTMLInputElement | null>(null);
  const resolved = lens ? resolveLens(lens, groups, scopeProjectsOf(catalog)) : null;
  const rows = useMemo(() => {
    const all = (catalog?.rows ?? []).filter((row): row is ProjectCatalogRow => row.kind === "project");
    const inScope = resolved ? resolved.ids.flatMap((id) => all.find((row) => row.project.id === id) ?? []) : all;
    const q = query.trim().toLowerCase();
    return q ? inScope.filter((row) => row.name.toLowerCase().includes(q)) : inScope;
  }, [catalog, resolved, query]);
  const open = (row: ProjectCatalogRow) => {
    onClose();
    actions.zoomInto(row);
  };
  const openService = (row: ProjectCatalogRow, service: AppService) => {
    onClose();
    const app = sectionsAppOf(row) ?? row.name;
    actions.zoomInto(row, consolePath(app, { kind: "workload", env: service.env || "prod", name: service.name }));
  };
  const onKeyDown = (e: React.KeyboardEvent<HTMLInputElement>) => {
    const row = rows[active];
    if (e.key === "ArrowDown") {
      e.preventDefault();
      setActive(Math.min(active + 1, rows.length - 1));
    } else if (e.key === "ArrowUp") {
      e.preventDefault();
      setActive(Math.max(active - 1, 0));
    } else if (e.key === "ArrowRight" && row) {
      e.preventDefault();
      setExpanded(row.project.id);
    } else if (e.key === "ArrowLeft") {
      setExpanded(null);
    } else if (e.key === "Enter" && row) {
      e.preventDefault();
      open(row);
    } else if (e.key === "Backspace" && query === "") {
      e.preventDefault();
      onClose();
      actions.zoomOut();
    }
  };
  const placeholder = resolved?.name ? `Zoom into ${resolved.name}…` : "Find a project…";
  return (
    <div data-testid="scope-zoom-menu">
      <div className="flex items-center gap-2 border-b border-border px-3">
        <Search className="size-4 shrink-0 text-muted-foreground" aria-hidden="true" />
        <input
          ref={inputRef}
          value={query}
          onChange={(e) => {
            setQuery(e.target.value);
            setActive(0);
          }}
          onKeyDown={onKeyDown}
          placeholder={placeholder}
          aria-label={placeholder}
          className="h-10 min-w-0 flex-1 bg-transparent text-ui text-foreground placeholder:text-muted-foreground focus:outline-none"
          autoComplete="off"
          spellCheck={false}
        />
      </div>
      <div role="listbox" aria-label="Projects" className="max-h-96 overflow-y-auto p-1">
        {rows.map((row, i) => (
          <ZoomRow
            key={row.project.id}
            row={row}
            active={i === active}
            selected={!!selectedApp && sectionsAppOf(row) === selectedApp}
            expanded={expanded === row.project.id}
            onHover={() => setActive(i)}
            onOpen={() => open(row)}
            onToggle={() => setExpanded(expanded === row.project.id ? null : row.project.id)}
            onService={(service) => openService(row, service)}
            pathname={pathname}
          />
        ))}
        {rows.length === 0 ? <p className="px-2 py-3 text-meta text-muted-foreground">No projects match.</p> : null}
      </div>
      <MenuFooter>
        <span className="flex items-center gap-1">
          <Kbd>›</Kbd> services
        </span>
        <span className="flex items-center gap-1">
          <Kbd>↵</Kbd> open
        </span>
        <span className="ml-auto flex items-center gap-1">
          <Kbd>⌫</Kbd> up a level
        </span>
      </MenuFooter>
    </div>
  );
}

/** Services shown under an expanded project before "+ N more". */
const SERVICES_SHOWN = 4;

function ZoomRow({
  row,
  active,
  selected,
  expanded,
  onHover,
  onOpen,
  onToggle,
  onService,
}: {
  row: ProjectCatalogRow;
  active: boolean;
  selected: boolean;
  expanded: boolean;
  onHover: () => void;
  onOpen: () => void;
  onToggle: () => void;
  onService: (service: AppService) => void;
  pathname: string;
}) {
  const app = sectionsAppOf(row);
  const { services } = useAppServices(app);
  const [showAll, setShowAll] = useState(false);
  const count = services?.length;
  const shown = services ? (showAll ? services : services.slice(0, SERVICES_SHOWN)) : [];
  const worst = services?.find((s) => s.health !== "healthy" && HEALTH_DOT[s.health])?.health;
  return (
    <div data-testid={`scope-zoom-${row.project.id}`}>
      <div
        role="option"
        aria-selected={selected}
        onPointerMove={onHover}
        onClick={onOpen}
        className={cn(OPTION, "h-9 pr-1", (active || expanded) && "bg-foreground/5")}
      >
        <ProjectMark name={row.name} id={row.key} className="size-5 text-meta" />
        <span className={cn("min-w-0 flex-1 truncate text-foreground", (selected || expanded) && "font-medium")}>{row.name}</span>
        {count !== undefined ? (
          <span className="shrink-0 text-meta text-muted-foreground">
            {count} {count === 1 ? "service" : "services"}
          </span>
        ) : null}
        {worst ? <HealthDot health={worst} /> : null}
        {count ? (
          <button
            type="button"
            tabIndex={-1}
            aria-label={expanded ? `Hide ${row.name}'s services` : `Show ${row.name}'s services`}
            aria-expanded={expanded}
            data-testid={`scope-zoom-expand-${row.project.id}`}
            onClick={(e) => {
              e.stopPropagation();
              onToggle();
            }}
            className="grid size-6 shrink-0 place-items-center rounded-md text-muted-foreground hover:bg-foreground/10 hover:text-foreground"
          >
            <ChevronRight className={cn("size-3.5 transition-transform", expanded && "rotate-90")} aria-hidden="true" />
          </button>
        ) : (
          <span className="size-6 shrink-0" />
        )}
      </div>
      {expanded && services ? (
        <div className="pb-1">
          {shown.map((service) => (
            <button key={service.name} type="button" className={cn(OPTION, "h-8 pl-9 pr-3")} onClick={() => onService(service)} data-testid={`scope-zoom-service-${service.name}`}>
              <Server className="size-4 shrink-0 text-muted-foreground" aria-hidden="true" />
              <span className="min-w-0 flex-1 truncate">{service.name}</span>
              <HealthDot health={service.health} />
            </button>
          ))}
          {!showAll && services.length > SERVICES_SHOWN ? (
            <button type="button" className={cn(OPTION, "h-8 pl-9 text-muted-foreground")} onClick={() => setShowAll(true)}>
              + {services.length - SERVICES_SHOWN} more
            </button>
          ) : null}
        </div>
      ) : null}
    </div>
  );
}

/** The app's services: open one (its page in the environment that names it first). */
function ServiceMenu({ app, selected, onClose }: { app: string; selected?: string; onClose: () => void }) {
  const { services } = useAppServices(app);
  const [query, setQuery] = useState("");
  const shown = (services ?? []).filter((s) => s.name.toLowerCase().includes(query.trim().toLowerCase()));
  const go = (service: AppService) => {
    onClose();
    // The scope rides along (the root keeps it); only the page changes.
    navigateWithShellScopeKeeping(consolePath(app, { kind: "workload", env: service.env || "prod", name: service.name }));
  };
  return (
    <div data-testid="scope-service-menu">
      <div className="flex items-center gap-2 border-b border-border px-3">
        <Search className="size-4 shrink-0 text-muted-foreground" aria-hidden="true" />
        <input
          value={query}
          onChange={(e) => setQuery(e.target.value)}
          onKeyDown={(e) => {
            if (e.key === "Enter" && shown[0]) {
              e.preventDefault();
              go(shown[0]);
            }
          }}
          placeholder={`Services in ${appDisplayName(app)}…`}
          aria-label={`Services in ${appDisplayName(app)}`}
          className="h-10 min-w-0 flex-1 bg-transparent text-ui text-foreground placeholder:text-muted-foreground focus:outline-none"
        />
      </div>
      <div role="listbox" aria-label="Services" className="max-h-80 overflow-y-auto p-1">
        {services === undefined ? <p className="px-2 py-3 text-meta text-muted-foreground">Loading services…</p> : null}
        {services?.length === 0 ? <p className="px-2 py-3 text-meta text-muted-foreground">Nothing deployed yet.</p> : null}
        {shown.map((service) => (
          <button key={service.name} type="button" role="option" aria-selected={service.name === selected} className={cn(OPTION, "h-8")} onClick={() => go(service)}>
            <Server className="size-4 shrink-0 text-muted-foreground" aria-hidden="true" />
            <span className="min-w-0 flex-1 truncate text-foreground">{service.name}</span>
            {service.kind === "job" || service.kind === "cronjob" ? <span className="text-meta text-muted-foreground">{service.kind === "job" ? "job" : "cron"}</span> : null}
            <HealthDot health={service.health} />
          </button>
        ))}
      </div>
    </div>
  );
}

/** Go to `to`, the shell's scope (projects, lens, focus) carried as it is. */
function navigateWithShellScopeKeeping(to: string): void {
  const router = (globalThis as { __RELIANT_ROUTER?: { navigate: (opts: { to: string; search?: unknown }) => unknown } }).__RELIANT_ROUTER;
  const carried = latestSearch();
  const keep = Object.fromEntries(["projects", "focus", "group", "tag", "env"].flatMap((key) => (carried[key] === undefined ? [] : [[key, carried[key]]])));
  void router?.navigate({ to, search: () => keep });
}
