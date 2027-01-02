// Copyright (c) 2026 Reliant Labs

/**
 * What a new chat is started on: ONE project or ONE project group
 * (lib/chatScope.ts; mockups-nav/new-chat-scope.png). The chip names the
 * scope (`Group Platform ⌄`, `Project reliant ⌄`) and opens a single-select
 * picker: the person's groups (each with its members' marks and count), then
 * their projects. Every row says what starting there does to the chat's
 * machine (the one the header names): checked out, or cloned there first,
 * for a project as for a group's members. A group with a member that
 * cannot be put on the machine (a plain folder elsewhere), and any group on
 * a chat with no machine, cannot be picked, and says why.
 *
 * The footer's "+ New group" opens the shell's group editor
 * (lib/groupEditorRequest.ts), and the group it creates becomes the chat's
 * scope: the way to work across a different set of repositories, which
 * replaced attaching projects to a chat one by one. A server without groups
 * offers no footer.
 */

import { useMemo, useState } from "react";
import { toast } from "sonner";
import { Check, ChevronDown, Layers, Plus, Search, Tag } from "lucide-react";

import Popover from "../forge-ui/popover";
import Tooltip from "../forge-ui/tooltip";
import { ProjectMark } from "../Layout/ProjectMark";
import type { Project } from "../../hooks/project-queries";
import {
  groupCheckoutLabel,
  groupMemberCheckout,
  groupMembers,
  memberCheckout,
  projectCheckoutLabel,
  type ChatScope,
  type CheckoutLabel,
  type ScopeMember,
} from "../../lib/chatScope";
import { requestGroupEditor } from "../../lib/groupEditorRequest";
import type { ScopeGroup } from "../../lib/projectGroups";
import type { InstallRow } from "../../lib/projectPlacement";
import { cn } from "../../lib/utils";

/** The mark of a group: a stack of layers, the shell's group glyph. */
export function GroupMark({ className }: { className?: string }) {
  return (
    <span
      aria-hidden="true"
      data-testid="group-mark"
      className={cn("flex size-4 shrink-0 items-center justify-center rounded-md bg-foreground text-background", className)}
    >
      <Layers className="h-2.5 w-2.5" strokeWidth={2.4} />
    </span>
  );
}

/** Up to four members' marks side by side (the group's projects at a glance). */
export function MemberMarks({ names, className }: { names: ReadonlyArray<string>; className?: string }) {
  if (names.length === 0) return null;
  return (
    <span aria-hidden="true" className={cn("flex shrink-0 items-center gap-0.5", className)}>
      {names.slice(0, 4).map((name, index) => (
        <ProjectMark key={`${name}-${index}`} name={name} className="size-3.5" />
      ))}
    </span>
  );
}

export interface ScopeGroupRow {
  group: ScopeGroup;
  members: ScopeMember[];
  label: CheckoutLabel;
}

/** The groups as the picker lists them, each with its members on `daemonId` and its label. */
export function scopeGroupRows(options: {
  groups: ReadonlyArray<ScopeGroup>;
  projects: ReadonlyArray<Project>;
  installs: ReadonlyArray<InstallRow>;
  daemonId: string | undefined;
  noMachine: boolean;
}): ScopeGroupRow[] {
  const { groups, projects, installs, daemonId, noMachine } = options;
  return groups.map((group) => {
    const members = groupMembers(group, projects).map((p) => ({ ...p, checkout: groupMemberCheckout(installs, p, daemonId) }));
    const label: CheckoutLabel = members.length > 11
      ? { text: "At most 11 projects per chat", tone: "muted", blocked: true }
      : noMachine
      ? { text: "Needs a machine", tone: "muted", blocked: true }
      : groupCheckoutLabel(members);
    return { group, members, label };
  });
}

function LabelText({ label, testId }: { label: CheckoutLabel; testId?: string }) {
  if (!label.text) return null;
  return (
    <span
      data-testid={testId}
      className={cn(
        "ml-2 flex shrink-0 items-center gap-1 text-meta",
        label.tone === "ok" ? "text-success-ink" : "text-muted-foreground",
      )}
    >
      {label.tone === "ok" && <Check className="h-3 w-3" aria-hidden />}
      {label.text}
    </span>
  );
}

function RadioDot({ on }: { on: boolean }) {
  return (
    <span
      aria-hidden="true"
      className={cn(
        "size-3.5 shrink-0 rounded-full border-[1.5px] border-input",
        on && "border-[4.5px] border-primary",
      )}
    />
  );
}

const ROW =
  "flex w-full min-w-0 items-center gap-2.5 rounded-md px-2 text-left text-ui text-foreground hover:bg-foreground/5 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring disabled:cursor-not-allowed disabled:opacity-60 disabled:hover:bg-transparent";

export interface NewChatScopeChipProps {
  scope: ChatScope | null;
  /** Every group the person can see (undefined while loading). */
  groups: ReadonlyArray<ScopeGroup> | undefined;
  /** The projects the person can start a chat in. */
  projects: ReadonlyArray<Project>;
  installs: ReadonlyArray<InstallRow>;
  /** The machine the chat will run on, when known. */
  machine?: { daemonId: string; name: string };
  noMachine: boolean;
  onPickGroup: (groupId: string) => void;
  onPickProject: (project: Project) => void;
  /** Whether the server answers groups at all (false: no "+ New group"). */
  canCreateGroups?: boolean;
  disabled?: boolean;
}

export function NewChatScopeChip({
  scope,
  groups,
  projects,
  installs,
  machine,
  noMachine,
  onPickGroup,
  onPickProject,
  canCreateGroups = true,
  disabled = false,
}: NewChatScopeChipProps) {
  const [open, setOpen] = useState(false);
  const [query, setQuery] = useState("");
  const daemonId = noMachine ? undefined : machine?.daemonId;

  const groupRows = useMemo(
    () => scopeGroupRows({ groups: groups ?? [], projects, installs, daemonId, noMachine }),
    [groups, projects, installs, daemonId, noMachine],
  );

  const needle = query.trim().toLowerCase();
  const shownGroups = needle
    ? groupRows.filter((row) => row.group.name.toLowerCase().includes(needle) || row.members.some((m) => m.name.toLowerCase().includes(needle)))
    : groupRows;
  const shownProjects = needle ? projects.filter((p) => p.name.toLowerCase().includes(needle)) : projects;

  const projectRowLabel = (project: Project): CheckoutLabel => projectCheckoutLabel(memberCheckout(installs, project, daemonId));

  const currentGroup = scope?.kind === "group" ? groups?.find((g) => g.id === scope.groupId) : undefined;
  const currentProject = scope?.kind === "project" ? projects.find((p) => p.id === scope.projectId) : undefined;
  if (!scope) return null;

  const kindLabel = scope.kind === "group" ? "Folder" : "Project";
  const name = scope.kind === "group" ? (currentGroup?.name ?? "…") : (currentProject?.name ?? "…");

  const close = () => {
    setOpen(false);
    setQuery("");
  };
  const newGroup = () => {
    close();
    const opened = requestGroupEditor({ onCreated: (groupId) => onPickGroup(groupId) });
    // Only the shell mounts the editor: a surface without its nav says so.
    if (!opened) toast.info("Folders are made from the project switcher", { description: "Open it from the sidebar's header, then pick New folder." });
  };

  return (
    <Popover
      open={open}
      onOpenChange={(next) => (next ? setOpen(true) : close())}
      align="left"
      disabled={disabled}
      label="Start this chat in"
      panelClassName="overflow-hidden p-0"
      trigger={(props) => (
        <Tooltip content="What this chat works in: one project, or a folder of them" side="top">
          <button
            type="button"
            {...props}
            disabled={disabled}
            data-testid="new-chat-scope-chip"
            data-scope={scope.kind}
            aria-label={`${kindLabel}: ${name}. Change what this chat starts in`}
            className={cn(
              "flex items-center gap-2 rounded-lg border border-border/70 bg-background px-4 py-2.5 text-sm font-medium text-foreground",
              "transition-colors hover:border-border hover:bg-foreground/5 disabled:cursor-not-allowed disabled:opacity-60",
              open && "border-border bg-foreground/5",
            )}
          >
            {scope.kind === "group" ? <GroupMark /> : <ProjectMark name={name} id={currentProject?.id} />}
            <span className="font-normal text-muted-foreground">{kindLabel}</span>
            <span className="max-w-[180px] truncate">{name}</span>
            <ChevronDown className="h-3.5 w-3.5 opacity-60" aria-hidden="true" />
          </button>
        </Tooltip>
      )}
    >
      <div className="flex w-[min(24rem,calc(100vw-1rem))] flex-col" data-testid="new-chat-scope-picker">
        <div className="flex items-center gap-2 border-b border-border px-3">
          <Search aria-hidden className="h-4 w-4 shrink-0 text-muted-foreground" />
          <input
            autoFocus
            value={query}
            onChange={(e) => setQuery(e.target.value)}
            placeholder="Start this chat in…"
            aria-label="Find a folder or project"
            className="h-10 min-w-0 flex-1 bg-transparent text-ui text-foreground placeholder:text-muted-foreground focus:outline-none"
          />
        </div>
        {/* Short enough that the panel opens below the chip, mid-page, rather
            than being pushed up over it: the list scrolls instead. */}
        <div className="max-h-[min(22rem,40vh)] overflow-y-auto overscroll-contain p-1.5" role="radiogroup" aria-label="Start this chat in">
          {shownGroups.length > 0 && (
            <>
              <div className="flex items-end px-2 pb-1 pt-1.5 text-meta font-medium text-muted-foreground">
                Folders
                {machine && !noMachine && <span className="ml-auto font-normal">on {machine.name}</span>}
              </div>
              {shownGroups.map(({ group, members, label }) => {
                const on = scope.kind === "group" && scope.groupId === group.id;
                const tagRule = group.membership === "tag_rule";
                return (
                  <button
                    key={group.id}
                    type="button"
                    role="radio"
                    aria-checked={on}
                    disabled={label.blocked}
                    data-testid={`scope-group-${group.id}`}
                    onClick={() => {
                      onPickGroup(group.id);
                      close();
                    }}
                    className={cn(ROW, "py-1.5", on && "bg-foreground/5")}
                  >
                    <RadioDot on={on} />
                    <span className="flex min-w-0 flex-1 flex-col">
                      <span className="truncate font-medium">{group.name}</span>
                      <span className="flex min-w-0 items-center gap-1.5 text-meta text-muted-foreground">
                        {tagRule ? (
                          <>
                            <Tag className="h-3 w-3 shrink-0" aria-hidden />
                            <span className="truncate font-mono">{group.tagRule.join(" or ")}</span>
                            <span aria-hidden>·</span>
                          </>
                        ) : (
                          <MemberMarks names={members.map((m) => m.name)} />
                        )}
                        <span className="shrink-0">
                          {members.length} {members.length === 1 ? "project" : "projects"}
                        </span>
                      </span>
                    </span>
                    <LabelText label={label} testId={`scope-group-label-${group.id}`} />
                  </button>
                );
              })}
            </>
          )}
          {shownProjects.length > 0 && (
            <>
              <div className="px-2 pb-1 pt-2.5 text-meta font-medium text-muted-foreground">Projects</div>
              {shownProjects.map((project) => {
                const on = scope.kind === "project" && scope.projectId === project.id;
                const label = projectRowLabel(project);
                return (
                  <button
                    key={project.id}
                    type="button"
                    role="radio"
                    aria-checked={on}
                    disabled={label.blocked}
                    data-testid={`scope-project-${project.id}`}
                    onClick={() => {
                      onPickProject(project);
                      close();
                    }}
                    className={cn(ROW, "h-8", on && "bg-foreground/5")}
                  >
                    <RadioDot on={on} />
                    <ProjectMark name={project.name} id={project.id} />
                    <span className="min-w-0 flex-1 truncate">{project.name}</span>
                    <LabelText label={label} testId={`scope-project-label-${project.id}`} />
                  </button>
                );
              })}
            </>
          )}
          {shownGroups.length === 0 && shownProjects.length === 0 && (
            <p className="px-3 py-4 text-meta text-muted-foreground">Nothing matches “{query.trim()}”.</p>
          )}
        </div>
        {canCreateGroups && (
        <div className="flex items-center gap-2 border-t border-border px-3 py-1.5 text-meta text-muted-foreground">
          <span>Need a different set of repos?</span>
          <button
            type="button"
            onClick={newGroup}
            data-testid="scope-new-group"
            className="ml-auto inline-flex h-7 items-center gap-1 rounded-md px-1.5 font-medium text-primary-ink hover:bg-foreground/5 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
          >
            <Plus className="h-3.5 w-3.5" aria-hidden />
            New folder
          </button>
        </div>
        )}
      </div>
    </Popover>
  );
}
