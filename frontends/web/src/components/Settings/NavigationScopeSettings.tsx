// Copyright (c) 2026 Reliant Labs

/**
 * SETTINGS → NAVIGATION & SCOPE (folders, owner 2026-11-29; mockups-nav
 * default-scope.png): where a fresh tab opens, and what the scope switcher
 * folds.
 *
 *   Open Reliant in   Where I left off (the default: each tab keeps its own
 *                     scope, a fresh one starts from the last one shown), or
 *                     Always open in <a project, a folder, a tag, All projects>.
 *                     A shared link names its own scope and is never changed.
 *   In the switcher   Show ungrouped projects (else folded under "N ungrouped").
 *
 * Both are the person's, per org: `sidebar.projects`' `default_scope` and
 * `show_ungrouped` (lib/sidebarProjectPrefs.ts). The org admin's default for
 * new members is a follow-up, not here yet.
 */

import { useId, useMemo } from "react";

import { ChevronDown, LayoutGrid } from "lucide-react";
import { useState } from "react";

import Popover from "@/components/forge-ui/popover";
import ToggleSwitch from "@/components/forge-ui/toggle_switch";
import { useSidebarProjectPrefs } from "@/hooks/sidebar-project-queries";
import { foldUngrouped } from "@/lib/projectGroups";
import { defaultScopeOfView, seededScope, useShellScopeStore, viewOfDefaultScope } from "@/lib/urlState/shellScopeStore";
import { cn } from "@/lib/utils";
import type { ProjectCatalogRow } from "@/services/projects/catalog";

import { ProjectMark } from "../Layout/ProjectMark";
import { GroupMark, TagMark } from "../Layout/scope/ScopeMarks";
import { useScopeGroups } from "../Layout/scope/scopeActions";
import { useSelectorCatalog } from "../Projects/ProjectSelector";
import { SettingsPageHeader } from "./SettingsPageHeader";

/** A section: its title and why on the left, its control on the right. */
function Row({ title, description, children, testId }: { title: string; description: string; children: React.ReactNode; testId?: string }) {
  return (
    <section className="grid gap-4 border-b border-border py-6 first:pt-0 sm:grid-cols-[minmax(0,15rem)_1fr] sm:gap-10" data-testid={testId}>
      <div>
        <h2 className="text-ui font-semibold text-foreground">{title}</h2>
        <p className="mt-1 text-ui text-muted-foreground">{description}</p>
      </div>
      <div className="min-w-0">{children}</div>
    </section>
  );
}

function Radio({ checked, onSelect, label, hint, children, testId, name }: { checked: boolean; onSelect: () => void; label: string; hint?: React.ReactNode; children?: React.ReactNode; testId: string; name: string }) {
  const id = useId();
  return (
    <div className="flex items-start gap-3">
      <input id={id} type="radio" name={name} checked={checked} onChange={onSelect} className="mt-1 size-4 accent-primary" data-testid={testId} />
      <div className="min-w-0 flex-1 space-y-2">
        <label htmlFor={id} className="block cursor-pointer">
          <span className="block text-ui font-medium text-foreground">{label}</span>
          {hint ? <span className="block text-ui text-muted-foreground">{hint}</span> : null}
        </label>
        {children}
      </div>
    </div>
  );
}

/** The choices "Always open in" offers: All projects, each folder, each project, each tag. */
function scopeOptions(rows: readonly ProjectCatalogRow[], groups: ReturnType<typeof useScopeGroups>["groups"]) {
  const tags = [...new Set(rows.flatMap((row) => row.project.tags ?? []))].sort();
  return [
    { group: "", options: [{ value: "all", label: "All projects" }] },
    { group: "Folders", options: groups.map((g) => ({ value: `group:${g.id}`, label: g.name })) },
    { group: "Projects", options: [...rows].sort((a, b) => a.name.localeCompare(b.name)).map((row) => ({ value: `project:${row.project.id}`, label: row.name })) },
    { group: "Tags", options: tags.map((tag) => ({ value: `tag:${tag}`, label: tag })) },
  ].filter((section) => section.options.length > 0);
}

/** "Platform", "forge", "team:mobile": what a stored default scope names, for the "Last used" line. */
function describeScope(value: string, rows: readonly ProjectCatalogRow[], groups: ReturnType<typeof useScopeGroups>["groups"]): string | null {
  const view = viewOfDefaultScope(value);
  if (!view) return null;
  if (view.kind === "lens") {
    if (view.lens.kind === "group") {
      const groupId = view.lens.groupId;
      return groups.find((g) => g.id === groupId)?.name ?? null;
    }
    return view.lens.tags.join(" or ");
  }
  if (view.scope.mode === "all") return "All projects";
  if (view.scope.mode === "one") {
    const id = view.scope.projectId;
    return rows.find((row) => row.project.id === id)?.name ?? null;
  }
  return `${view.scope.projectIds.length} projects`;
}

export function NavigationScopeSettings() {
  const { prefs, writable, setDefaultScope, setShowUngrouped } = useSidebarProjectPrefs();
  const { catalog } = useSelectorCatalog(undefined);
  const { groups } = useScopeGroups();
  const name = useId();
  const rows = useMemo(() => (catalog?.rows ?? []).filter((row): row is ProjectCatalogRow => row.kind === "project"), [catalog]);
  const options = useMemo(() => scopeOptions(rows, groups), [rows, groups]);
  const always = prefs.defaultScope;
  // The scope on screen now (the nav publishes it), else this tab's last: what "Where I left off" opens a fresh tab in.
  const published = useShellScopeStore((state) => state.published);
  const lastUsed = useMemo(() => {
    const seeded = seededScope();
    const lens = published?.lens ?? (published ? undefined : seeded.lens);
    const scope = published?.scope ?? seeded.scope;
    const value = lens ? defaultScopeOfView({ kind: "lens", lens }) : scope ? defaultScopeOfView({ kind: "scope", scope }) : "";
    return value ? describeScope(value, rows, groups) : null;
  }, [published, rows, groups]);
  const folded = useMemo(() => foldUngrouped(rows, groups, { idOf: (row) => row.project.id }).folded, [rows, groups]);
  // A first pick when switching to "Always open in": the first folder, else All projects.
  const firstChoice = groups[0] ? `group:${groups[0].id}` : "all";

  return (
    <div data-testid="navigation-scope-settings">
      <SettingsPageHeader title="Navigation & scope" description="What the app shows when you open it. Applies to you only." />

      <Row title="Open Reliant in" description="Each tab keeps its own scope. This decides a fresh tab or a new device." testId="default-scope">
        <div className="space-y-4" role="radiogroup" aria-label="Open Reliant in">
          <Radio
            name={name}
            checked={!always}
            onSelect={() => writable && setDefaultScope("")}
            label="Where I left off"
            hint={lastUsed ? `Last used: ${lastUsed}` : "The scope you last had open."}
            testId="default-scope-left-off"
          />
          <Radio name={name} checked={!!always} onSelect={() => writable && !always && setDefaultScope(firstChoice)} label="Always open in" testId="default-scope-always">
            <ScopePicker value={always || firstChoice} disabled={!always || !writable} options={options} rows={rows} groups={groups} onChange={setDefaultScope} />
            <p className="text-meta text-muted-foreground">Links someone shares still open in their own scope.</p>
          </Radio>
        </div>
      </Row>

      <Row title="In the switcher" description="Projects not in a folder are folded away to keep the list short." testId="show-ungrouped">
        <ToggleSwitch
          className="forge-ui"
          size="lg"
          checked={prefs.showUngrouped}
          disabled={!writable}
          onChange={setShowUngrouped}
          label="Show projects not in a folder"
          description={
            groups.length === 0
              ? "You have no folders yet, so every project is listed."
              : folded.length === 0
                ? "Every project is in a folder."
                : `${folded.length} ${prefs.showUngrouped ? "listed" : "hidden"}: ${folded.map((row) => row.name).join(", ")}`
          }
        />
      </Row>
    </div>
  );
}

type ScopeOptions = ReturnType<typeof scopeOptions>;

/** A scope's mark and kind word, as the switcher shows them. */
function markOf(value: string, label: string) {
  if (value.startsWith("group:")) return { mark: <GroupMark className="size-5" />, kind: "Folder" };
  if (value.startsWith("tag:")) return { mark: <TagMark className="size-5" />, kind: "Tag" };
  if (value.startsWith("project:")) return { mark: <ProjectMark name={label} id={value.slice("project:".length)} className="size-5 text-meta" />, kind: "Project" };
  return { mark: <LayoutGrid className="size-4 text-muted-foreground" aria-hidden="true" />, kind: "" };
}

/** "Always open in": a scope, picked from All projects, the folders, the projects and the tags. */
function ScopePicker({
  value,
  disabled,
  options,
  rows,
  groups,
  onChange,
}: {
  value: string;
  disabled: boolean;
  options: ScopeOptions;
  rows: readonly ProjectCatalogRow[];
  groups: ReturnType<typeof useScopeGroups>["groups"];
  onChange: (value: string) => void;
}) {
  const [open, setOpen] = useState(false);
  const label = options.flatMap((section) => section.options).find((o) => o.value === value)?.label ?? describeScope(value, rows, groups) ?? "Not available any more";
  const { mark, kind } = markOf(value, label);
  return (
    <Popover
      open={open}
      onOpenChange={setOpen}
      disabled={disabled}
      align="left"
      label="Always open in"
      panelClassName="max-h-80 w-[min(24rem,calc(100vw-1rem))] overflow-y-auto p-1"
      trigger={(props) => (
        <button
          {...props}
          type="button"
          disabled={disabled}
          aria-label={`Always open in: ${label}`}
          data-testid="default-scope-picker"
          className="flex h-10 w-full max-w-sm items-center gap-2.5 rounded-lg border border-border bg-background px-3 text-left text-ui text-foreground hover:border-foreground/30 focus-visible:ring-2 focus-visible:ring-ring disabled:cursor-not-allowed disabled:opacity-60"
        >
          {mark}
          {kind ? <span className="text-muted-foreground">{kind}</span> : null}
          <span className="min-w-0 flex-1 truncate font-medium">{label}</span>
          <ChevronDown className="size-4 shrink-0 text-muted-foreground" aria-hidden="true" />
        </button>
      )}
    >
      {({ close }) => (
        <div role="listbox" aria-label="Scopes">
          {options.map((section) => (
            <div key={section.group || "all"}>
              {section.group ? <div className="px-2 pb-1 pt-2 text-meta font-medium text-muted-foreground">{section.group}</div> : null}
              {section.options.map((option) => {
                const { mark: optionMark } = markOf(option.value, option.label);
                return (
                  <button
                    key={option.value}
                    type="button"
                    role="option"
                    aria-selected={option.value === value}
                    onClick={() => {
                      close();
                      onChange(option.value);
                    }}
                    className={cn(
                      "flex h-9 w-full items-center gap-2.5 rounded-md px-2 text-left text-ui text-foreground hover:bg-foreground/5",
                      option.value === value && "bg-foreground/5 font-medium",
                    )}
                  >
                    {optionMark}
                    <span className={cn("min-w-0 flex-1 truncate", option.value.startsWith("tag:") && "font-mono text-code")}>{option.label}</span>
                  </button>
                );
              })}
            </div>
          ))}
        </div>
      )}
    </Popover>
  );
}
