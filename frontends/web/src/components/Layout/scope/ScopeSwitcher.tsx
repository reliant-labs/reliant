// Copyright (c) 2026 Reliant Labs

/**
 * THE SCOPE SWITCHER (project groups, owner 2026-11-29; mockups-nav
 * scope-switcher.png): what the shell is about, picked in one panel. It grew
 * out of the project selector (Projects/ProjectSelector.tsx) and reads the
 * same catalog (useSelectorCatalog) and pins; the selector itself stays the
 * picker of ONE project or app (a new chat's project, the console's app).
 *
 *   All projects
 *   Groups      each with its members (a run of initials and names, or its tag
 *               rule and count), "Just you" on a private one, a pencil on
 *               the ones the viewer may edit; + New group
 *   Projects    the projects in some group, pinned, or in view, each with the
 *               groups it is in; the rest folded under "N ungrouped" (Show),
 *               or listed when the person asked (Settings → Navigation & scope).
 *               A row the person hid (`sidebar.projects`, Projects → Hide) is
 *               left out unless it is in view; a search still finds it, as in
 *               the project selector
 *   Tags        every tag with its count: the projects carrying it
 *
 * A group or project with chats waiting on the person carries the sidebar's
 * needs-you dot; a group chat counts toward its group, never its primary
 * project (hooks/useNeedsYouCounts).
 *
 * Keys (the Switch Project shortcut opens it): type to search (every project, folded or not); ↑ ↓ move; ↵ opens;
 * ⇧↵ on a project adds it to the projects in view; ⌫ in an empty search zooms
 * out a level; Escape closes.
 *
 * Two presentations of one panel: anchored to the sidebar's scope row
 * (ProjectSwitcher.tsx), and over the page for ⌘K (ScopeSwitcherDialog).
 */

import React, { useEffect, useId, useMemo, useRef, useState } from "react";
import { AppWindow, Check, Lock, Pencil, Pin, Plus, Search } from "lucide-react";
import { createPortal } from "react-dom";

import { useObsReadOnly } from "@/components/Forge/Observability/obsReadOnly";
import { useModalDialog } from "@/components/forge-ui/modal";
import { ADD_PROJECT_LABEL } from "@/components/Projects/projectCopy";
import { useProjectTagCounts } from "@/hooks/project-group-queries";
import { useNeedsYouCounts } from "@/hooks/useNeedsYouCounts";
import { useSidebarProjectPrefs } from "@/hooks/sidebar-project-queries";
import { openAddProject } from "@/store/addProjectDialogStore";
import { useShortcutLabel } from "@/store/shortcutsStore";
import { foldUngrouped, groupNamesOf, groupNotSharedWithViewer, NOT_SHARED_WITH_YOU, tagCountsOf, tagRuleLabel, type ScopeGroup } from "@/lib/projectGroups";
import { lensKey } from "@/lib/urlState/shellScope";
import { cn } from "@/lib/utils";
import { compareByActivity, matchesQuery, type CatalogRow, type ProjectCatalogRow } from "@/services/projects/catalog";

import { useSelectorCatalog } from "../../Projects/ProjectSelector";
import { ProjectMark } from "../ProjectMark";
import { scopeProjectsOf } from "../sidebar/shellProject";
import { openGroupEditor } from "./groupEditorStore";
import { AllMark, GroupMark, MarkStack, TagText } from "./ScopeMarks";
import { useScopeActions, useScopeGroups, useScopeNow } from "./scopeActions";

// ── The items ───────────────────────────────────────────────────────────────

export type ScopeItem =
  | { type: "all"; key: "all"; count: number }
  | { type: "group"; key: string; group: ScopeGroup; memberNames: string[] }
  /** A project, or an app with no code here (its console). */
  | { type: "project"; key: string; row: CatalogRow; groupNames: string[]; pinned: boolean }
  | { type: "fold"; key: "fold"; folded: CatalogRow[]; expanded: boolean }
  | { type: "tag"; key: string; tag: string; count: number };

/** Projects listed while searching, at most. */
const SEARCH_MAX = 50;

export function buildScopeItems({
  rows,
  groups,
  tags,
  pinned,
  hidden = new Set<string>(),
  query,
  showUngrouped,
  expanded,
  keep,
}: {
  /** The catalog's rows: projects, and apps with no code here. */
  rows: readonly CatalogRow[];
  groups: readonly ScopeGroup[];
  tags: readonly { tag: string; count: number }[];
  pinned: ReadonlySet<string>;
  /** Rows the person hid: left out of browsing (not a search), unless kept. */
  hidden?: ReadonlySet<string>;
  query: string;
  /** The person's setting: list the projects in no group. */
  showUngrouped: boolean;
  /** "Show" pressed on the fold, this time the panel is open. */
  expanded: boolean;
  /** Projects listed even in no group (the one in view). */
  keep: readonly string[];
}): ScopeItem[] {
  const q = query.trim().toLowerCase();
  const projects = rows.filter((row): row is ProjectCatalogRow => row.kind === "project");
  const names = new Map(projects.map((row) => [row.project.id, row.name]));
  const items: ScopeItem[] = [];
  if (!q || "all projects".includes(q)) items.push({ type: "all", key: "all", count: projects.length });
  for (const group of groups) {
    if (q && !group.name.toLowerCase().includes(q) && !group.tagRule.some((tag) => tag.includes(q))) continue;
    items.push({ type: "group", key: lensKey({ kind: "group", groupId: group.id }), group, memberNames: group.memberIds.flatMap((id) => names.get(id) ?? []) });
  }
  const projectItem = (row: CatalogRow): ScopeItem => ({
    type: "project",
    key: row.key,
    row,
    groupNames: row.kind === "project" ? groupNamesOf(row.project.id, groups) : [],
    pinned: pinned.has(row.key),
  });
  if (q) {
    for (const row of rows.filter((candidate) => matchesQuery(candidate, q)).slice(0, SEARCH_MAX)) items.push(projectItem(row));
  } else {
    // Group order first (each project once), then the pinned, then the rest by activity.
    const byId = new Map(rows.map((row) => [row.key, row]));
    const ordered: CatalogRow[] = [];
    const seen = new Set<string>();
    const kept = new Set(keep);
    const add = (row: CatalogRow | undefined) => {
      if (!row || seen.has(row.key) || (hidden.has(row.key) && !kept.has(row.key))) return;
      seen.add(row.key);
      ordered.push(row);
    };
    for (const group of groups) for (const id of group.memberIds) add(byId.get(id));
    for (const row of rows) if (pinned.has(row.key)) add(row);
    for (const row of [...rows].sort(compareByActivity)) add(row);
    const { listed, folded } = foldUngrouped(ordered, groups, {
      keep: [...keep, ...rows.filter((row) => pinned.has(row.key)).map((row) => row.key)],
      showUngrouped,
      idOf: (row) => row.key,
    });
    for (const row of listed) items.push(projectItem(row));
    if (folded.length > 0) {
      if (expanded) for (const row of folded) items.push(projectItem(row));
      items.push({ type: "fold", key: "fold", folded, expanded });
    }
  }
  for (const { tag, count } of tags) {
    if (q && !tag.includes(q)) continue;
    items.push({ type: "tag", key: lensKey({ kind: "tag", tags: [tag] }), tag, count });
  }
  return items;
}

// ── The panel ───────────────────────────────────────────────────────────────

const ROW = "flex w-full cursor-pointer items-center gap-2.5 rounded-md px-2 text-left text-ui text-foreground";

function Kbd({ children }: { children: React.ReactNode }) {
  return <kbd className="inline-flex h-5 min-w-5 items-center justify-center rounded-md border border-border px-1 font-sans text-meta text-muted-foreground">{children}</kbd>;
}

/**
 * A scope with chats waiting on the person: the sidebar's needs-you dot (a
 * project's or group's section heading), with how many in its name.
 */
function NeedsYouDot({ count, testId }: { count: number; testId: string }) {
  if (count <= 0) return null;
  const label = count === 1 ? "A chat needs you" : `${count} chats need you`;
  return <span role="img" aria-label={label} title={label} className="size-2 shrink-0 rounded-full bg-warning" data-testid={testId} />;
}

function SectionHeader({ label, action }: { label: string; action?: React.ReactNode }) {
  return (
    <div role="presentation" className="flex items-center justify-between px-2 pb-1 pt-3 text-meta font-medium text-muted-foreground">
      <span>{label}</span>
      {action}
    </div>
  );
}

export interface ScopeSwitcherPanelProps {
  pathname: string;
  onClose: () => void;
  /** Runs after a pick has navigated (closes a drawer). */
  onPicked?: () => void;
  inputRef?: React.RefObject<HTMLInputElement | null>;
  /** Restores focus to the trigger after closing Add project. */
  addProjectFallbackFocus?: () => void;
}

export function ScopeSwitcherPanel({ pathname, onClose, onPicked, inputRef: givenInputRef, addProjectFallbackFocus }: ScopeSwitcherPanelProps) {
  const { catalog, loading } = useSelectorCatalog(undefined);
  const { groups, available } = useScopeGroups();
  const serverTags = useProjectTagCounts();
  const { prefs } = useSidebarProjectPrefs();
  const { unavailableReason } = useObsReadOnly();
  const now = useScopeNow();
  const actions = useScopeActions(pathname, onPicked);
  // Chats waiting on the person: a group's toward the group, never its primary project.
  const needsYou = useNeedsYouCounts();
  // The Switch Project shortcut (the registry's, so a remap shows), which opens this panel over the page.
  const shortcut = useShortcutLabel("switchProject");
  const [query, setQuery] = useState("");
  const [expanded, setExpanded] = useState(false);
  const ownInputRef = useRef<HTMLInputElement | null>(null);
  const inputRef = givenInputRef ?? ownInputRef;
  const listId = useId();

  const rows = useMemo(() => catalog?.rows ?? [], [catalog]);
  const tags = useMemo(() => serverTags ?? tagCountsOf(scopeProjectsOf(catalog) ?? []), [serverTags, catalog]);
  const zoomed = now.scope?.mode === "one" ? now.scope.projectId : null;
  const items = useMemo(
    () =>
      buildScopeItems({
        rows,
        groups,
        tags,
        pinned: prefs.pinned,
        hidden: prefs.hidden,
        query,
        showUngrouped: prefs.showUngrouped,
        expanded,
        keep: zoomed ? [zoomed] : [],
      }),
    [rows, groups, tags, prefs.pinned, prefs.hidden, prefs.showUngrouped, query, expanded, zoomed],
  );

  // What is checked: the lens in view, else All, else the one project.
  const currentKey = now.lens ? lensKey(now.lens) : now.scope?.mode === "all" ? "all" : zoomed;

  const [activeKey, setActiveKey] = useState<string | null>(null);
  const active = useMemo(() => {
    let i = activeKey ? items.findIndex((it) => it.key === activeKey) : -1;
    if (i < 0 && !query.trim() && currentKey) i = items.findIndex((it) => it.key === currentKey);
    return i < 0 ? 0 : i;
  }, [items, activeKey, query, currentKey]);

  const scrollRef = useRef<HTMLDivElement | null>(null);
  useEffect(() => {
    const el = scrollRef.current?.querySelector<HTMLElement>(`[data-index="${active}"]`);
    el?.scrollIntoView?.({ block: "nearest" });
  }, [active]);

  const pick = (item: ScopeItem, combine = false) => {
    if (item.type === "fold") {
      setExpanded(!item.expanded);
      return;
    }
    onClose();
    if (item.type === "all") actions.goAll();
    else if (item.type === "group") actions.goLens({ kind: "group", groupId: item.group.id });
    else if (item.type === "tag") actions.goLens({ kind: "tag", tags: [item.tag] });
    else if (item.row.kind === "app") actions.goApp(item.row);
    else if (combine) actions.combine(item.row);
    else actions.goProject(item.row);
  };

  const onKeyDown = (e: React.KeyboardEvent<HTMLInputElement>) => {
    switch (e.key) {
      case "ArrowDown":
        e.preventDefault();
        setActiveKey(items[Math.min(active + 1, items.length - 1)]?.key ?? null);
        break;
      case "ArrowUp":
        e.preventDefault();
        setActiveKey(items[Math.max(active - 1, 0)]?.key ?? null);
        break;
      case "Enter": {
        const item = items[active];
        if (!item) break;
        e.preventDefault();
        pick(item, e.shiftKey);
        break;
      }
      case "Backspace":
        if (query === "") {
          e.preventDefault();
          onClose();
          actions.zoomOut();
        }
        break;
    }
  };

  const optionId = (i: number) => `${listId}-o-${i}`;
  const edit = (group: ScopeGroup) => {
    onClose();
    openGroupEditor({ mode: "edit", group });
  };

  const rendered: React.ReactNode[] = [];
  const groupsHeader = (
    <SectionHeader
      key="h:groups"
      label="Groups"
      action={
        available ? (
          <button
            type="button"
            data-testid="scope-new-group"
            onClick={() => {
              onClose();
              openGroupEditor({ mode: "new" });
            }}
            className="inline-flex items-center gap-1 rounded-md px-1 text-meta font-medium text-primary-ink hover:bg-foreground/5"
          >
            <Plus className="size-3.5" aria-hidden="true" />
            New group
          </button>
        ) : undefined
      }
    />
  );
  let groupsHeaderShown = false;
  const showGroupsHeader = () => {
    if (groupsHeaderShown) return;
    rendered.push(groupsHeader);
    groupsHeaderShown = true;
  };
  let lastType: ScopeItem["type"] | null = null;
  items.forEach((item, index) => {
    const section = item.type === "fold" ? "project" : item.type;
    const lastSection = lastType === "fold" ? "project" : lastType;
    if (section !== "all") showGroupsHeader();
    if (section !== lastSection) {
      if (section === "project") rendered.push(<SectionHeader key="h:projects" label="Projects" action={<span className="font-normal">⇧↵ to combine</span>} />);
      if (section === "tag") rendered.push(<SectionHeader key="h:tags" label="Tags" />);
    }
    lastType = item.type;
    if (item.type === "tag") return; // drawn together below
    const isActive = index === active;
    const selected = item.key === currentKey;
    const common = {
      id: optionId(index),
      role: "option" as const,
      "aria-selected": selected,
      "data-index": index,
      "data-active": isActive || undefined,
      onPointerDown: (e: React.PointerEvent) => e.preventDefault(),
      onPointerMove: () => !isActive && setActiveKey(item.key),
      onClick: (e: React.MouseEvent) => pick(item, e.shiftKey),
    };
    if (item.type === "all") {
      rendered.push(
        <div key={item.key} {...common} data-testid="shell-switcher-all-projects" className={cn(ROW, "h-10", isActive && "bg-foreground/5")}>
          <AllMark className="size-7" />
          <span className="min-w-0 flex-1 truncate font-medium text-foreground">All projects</span>
          {selected ? <Check className="size-4 text-primary-ink" aria-hidden="true" /> : <span className="text-meta text-muted-foreground">{item.count}</span>}
        </div>,
      );
    } else if (item.type === "group") {
      const { group } = item;
      rendered.push(
        <div key={item.key} {...common} data-testid={`scope-group-${group.id}`} className={cn(ROW, "group/row h-11", (isActive || selected) && "bg-foreground/5")}>
          <GroupMark className="size-7" />
          <span className="flex min-w-0 flex-1 flex-col">
            <span className="truncate font-medium text-foreground">{group.name}</span>
            <span className="flex min-w-0 items-center gap-1.5 text-meta text-muted-foreground">
              {group.membership === "tag_rule" ? (
                <span className="truncate">
                  <TagText tag={tagRuleLabel(group.tagRule)} className="text-meta" /> · {group.memberIds.length} {group.memberIds.length === 1 ? "project" : "projects"}
                </span>
              ) : groupNotSharedWithViewer(group) ? (
                // An org group whose projects are all private to their owners: say so, never how many.
                <span className="truncate" data-testid={`scope-group-not-shared-${group.id}`}>
                  {NOT_SHARED_WITH_YOU}
                </span>
              ) : (
                <>
                  <MarkStack names={item.memberNames} />
                  <span className="truncate">{item.memberNames.join(", ") || "No projects"}</span>
                </>
              )}
            </span>
          </span>
          {group.canEdit ? (
            <button
              type="button"
              tabIndex={-1}
              aria-label={`Edit ${group.name}`}
              data-testid={`scope-group-edit-${group.id}`}
              onClick={(e) => {
                e.stopPropagation();
                edit(group);
              }}
              className={cn(
                "grid size-7 shrink-0 place-items-center rounded-md text-muted-foreground hover:bg-foreground/10 hover:text-foreground",
                isActive ? "visible" : "invisible group-hover/row:visible",
              )}
            >
              <Pencil className="size-3.5" aria-hidden="true" />
            </button>
          ) : null}
          <NeedsYouDot count={needsYou.byGroup.get(group.id) ?? 0} testId={`scope-group-needs-you-${group.id}`} />
          {selected ? (
            <Check className="size-4 shrink-0 text-primary-ink" aria-hidden="true" />
          ) : group.visibility === "private" ? (
            <span className="flex shrink-0 items-center gap-1 text-meta text-muted-foreground">
              <Lock className="size-3.5" aria-hidden="true" />
              Just you
            </span>
          ) : null}
        </div>,
      );
    } else if (item.type === "project") {
      rendered.push(
        <div key={item.key} {...common} data-testid={`project-selector-row-${item.row.key}`} className={cn(ROW, "h-8", (isActive || selected) && "bg-foreground/5")}>
          {item.row.kind === "app" ? (
            <AppWindow className="mx-0.5 size-4 shrink-0 text-muted-foreground" aria-label="App without code here" />
          ) : (
            <ProjectMark name={item.row.name} id={item.row.key} className="size-5 text-meta" />
          )}
          <span className="min-w-0 flex-1 truncate text-foreground">{item.row.name}</span>
          <span className="flex shrink-0 items-center gap-1.5 text-meta text-muted-foreground">
            {item.groupNames.join(", ")}
            {item.pinned ? <Pin className="size-3.5" aria-label="Pinned" /> : null}
            {item.row.kind === "project" ? (
              <NeedsYouDot count={needsYou.byProject.get(item.row.project.id) ?? 0} testId={`scope-project-needs-you-${item.row.project.id}`} />
            ) : null}
          </span>
          {selected ? <Check className="size-4 shrink-0 text-primary-ink" aria-hidden="true" /> : null}
        </div>,
      );
    } else {
      const names = item.folded.map((row) => row.name);
      rendered.push(
        <div key={item.key} {...common} aria-selected={false} data-testid="scope-fold" className={cn(ROW, "h-8", isActive && "bg-foreground/5")}>
          <span className="size-5 shrink-0" aria-hidden="true" />
          <span className="min-w-0 flex-1 truncate text-meta text-muted-foreground">
            {item.expanded ? "Ungrouped projects" : `${names.length} ungrouped · ${names.join(", ")}`}
          </span>
          <span className="shrink-0 text-meta font-medium text-muted-foreground">{item.expanded ? "Hide" : "Show"}</span>
        </div>,
      );
    }
  });
  showGroupsHeader();
  const tagItems = items.map((item, index) => ({ item, index })).filter((x): x is { item: Extract<ScopeItem, { type: "tag" }>; index: number } => x.item.type === "tag");
  if (tagItems.length > 0) {
    rendered.push(
      <div key="tags" className="flex flex-wrap gap-1.5 px-2 pb-2 pt-0.5" data-testid="scope-tags">
        {tagItems.map(({ item, index }) => {
          const isActive = index === active;
          const selected = item.key === currentKey;
          return (
            <div
              key={item.key}
              id={optionId(index)}
              role="option"
              aria-selected={selected}
              data-index={index}
              data-testid={`scope-tag-${item.tag}`}
              onPointerDown={(e) => e.preventDefault()}
              onPointerMove={() => !isActive && setActiveKey(item.key)}
              onClick={() => pick(item)}
              className={cn(
                "inline-flex h-7 cursor-pointer items-center gap-1.5 rounded-md border px-2 [&>*:first-child]:text-foreground",
                selected ? "border-primary" : "border-border",
                isActive ? "bg-foreground/10" : "bg-foreground/[0.04]",
              )}
            >
              <TagText tag={item.tag} className="text-meta" />
              <span className="text-meta text-muted-foreground">{item.count}</span>
            </div>
          );
        })}
      </div>,
    );
  }

  return (
    <div className="flex w-[min(25rem,calc(100vw-1rem))] flex-col" data-testid="scope-switcher">
      <div className="flex items-center gap-2 border-b border-border px-3">
        <Search aria-hidden className="size-4 shrink-0 text-muted-foreground" />
        <input
          ref={inputRef}
          role="combobox"
          aria-expanded
          aria-controls={listId}
          aria-autocomplete="list"
          aria-activedescendant={items.length > 0 ? optionId(active) : undefined}
          aria-label="Switch scope"
          data-testid="scope-switcher-search"
          value={query}
          onChange={(e) => {
            setQuery(e.target.value);
            setActiveKey(null);
          }}
          onKeyDown={onKeyDown}
          placeholder="Switch scope…"
          className="h-11 min-w-0 flex-1 bg-transparent text-ui text-foreground placeholder:text-muted-foreground focus:outline-none"
          autoComplete="off"
          spellCheck={false}
        />
        {shortcut ? <Kbd>{shortcut}</Kbd> : null}
      </div>
      <div ref={scrollRef} id={listId} role="listbox" aria-label="Scopes" className="max-h-[min(42rem,74vh)] overflow-y-auto overscroll-contain p-1">
        {loading ? (
          <p className="px-3 py-4 text-meta text-muted-foreground">Loading projects…</p>
        ) : items.length === 0 ? (
          <>
            {rendered}
            <p className="px-3 py-4 text-meta text-muted-foreground" data-testid="scope-switcher-empty">
              Nothing matches “{query.trim()}”.
            </p>
          </>
        ) : (
          rendered
        )}
      </div>
      <div className="flex shrink-0 flex-wrap items-center justify-between gap-x-3 gap-y-1 border-t border-border px-2 py-1.5">
        <button
          type="button"
          disabled={!!unavailableReason}
          title={unavailableReason}
          className="inline-flex min-h-8 items-center gap-1.5 rounded-md px-2 text-ui font-medium text-primary-ink not-disabled:hover:bg-foreground/5 disabled:opacity-50"
          onClick={() => {
            onClose();
            openAddProject(undefined, { fallbackFocus: addProjectFallbackFocus });
          }}
        >
          <Plus className="size-4" aria-hidden="true" />
          {ADD_PROJECT_LABEL}
        </button>
        <div className="ml-auto hidden items-center gap-2 text-meta text-muted-foreground sm:flex">
          <span className="flex items-center gap-1"><Kbd>↑</Kbd><Kbd>↓</Kbd> move</span>
          <span className="flex items-center gap-1"><Kbd>↵</Kbd> open</span>
          <span className="flex items-center gap-1"><Kbd>⌫</Kbd> zoom out</span>
        </div>
      </div>
    </div>
  );
}

/** The switcher over the page, top-centre: ⌘K's Switch scope…, the Switch Project shortcut. */
export function ScopeSwitcherDialog({ open, onClose, pathname }: { open: boolean; onClose: () => void; pathname: string }) {
  const panelRef = useRef<HTMLDivElement | null>(null);
  const inputRef = useRef<HTMLInputElement | null>(null);
  useModalDialog({ open, panelRef, onClose, initialFocus: () => inputRef.current });
  if (!open || typeof document === "undefined") return null;
  return createPortal(
    <div
      className="fixed inset-0 z-50 flex items-start justify-center bg-background/70 px-2 pt-[10vh]"
      data-testid="scope-switcher-dialog"
      onPointerDown={(e) => e.target === e.currentTarget && onClose()}
    >
      <div ref={panelRef} role="dialog" aria-modal="true" aria-label="Switch scope" className="overflow-hidden rounded-xl border border-border bg-popover shadow-lg">
        <ScopeSwitcherPanel pathname={pathname} onClose={onClose} inputRef={inputRef} />
      </div>
    </div>,
    document.body,
  );
}
