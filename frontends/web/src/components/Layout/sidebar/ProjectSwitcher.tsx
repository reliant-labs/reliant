// Copyright (c) 2026 Reliant Labs

/**
 * The sidebar's header (U6, owner, after Vercel and Cloudflare), top to bottom:
 *
 *   [A] Org / [■] Scope ⇕          the org, then what every row below is about (ShellScopeHeaderRow)
 *   Find…                    F     the command palette (FindBox)
 *
 * One chip on the nav's top bar (project groups, owner 2026-11-29; mockups-nav
 * scope-switcher.png): its org half opens the org menu, its scope half the
 * scope switcher (Layout/scope/ScopeSwitcher.tsx):
 * All projects, a group, a project or a tag (project groups, owner
 * 2026-11-29). A project switches the whole nav to it: on an app's page, to
 * the same section of its app; else to its chats. Apps without a project are
 * not listed: one row leads to them on the Projects page. ⇧↵ adds a project
 * to the ones in view (a choice of several, hooks/useChatProjectFilter).
 *
 * This is the app's one project filter: the chat list follows it, and has
 * no project filter of its own.
 *
 * Where the nav always shows one project's sections (the public demo, which
 * sets `useObsReadOnly().unavailableReason`), "All projects" and "Select
 * several…" stay listed, disabled with that reason as their title.
 */

import { useRef, useState } from "react";
import { AppWindow, ChevronsUpDown } from "lucide-react";

import Popover from "@/components/forge-ui/popover";
import { useActiveOrg } from "@/hooks/useOrgs";
import { cn } from "@/lib/utils";

import { useObsReadOnly } from "../../Forge/Observability/obsReadOnly";
import { ReliantCloudBrand } from "../../ForgeShell/ReliantCloudBrand";
import { OrgSwitcher } from "../../Orgs/OrgSwitcher";
import { isForgeShell } from "../../../lib/shell";
import { ProjectMark } from "../ProjectMark";
import { GroupEditor } from "../scope/GroupEditor";
import { AllMark, GroupMark, TagMark } from "../scope/ScopeMarks";
import { ScopeSwitcherPanel } from "../scope/ScopeSwitcher";
import { useShareProjectDialog } from "../../Sharing/ProjectShareState";
import { SIDEBAR_ORG_TRIGGER, SIDEBAR_PROJECT_TRIGGER, SidebarOrgLabel, SidebarOrgRow, SidebarProjectRow } from "./primitives";
import { ShellBrandLogo, useShellBrandSpot } from "./shellBrand";

/**
 * The org row: the org switcher at full width (avatar, name, plan, ⇕), on the
 * nav's 48px bar so its edge lines up with the page's. With no org (no control
 * plane, or a person in none) it is the brand, and opens nothing.
 */
export function OrgHeaderRow({ onSwitched }: { onSwitched?: (orgId: string) => void } = {}) {
  return (
    <SidebarOrgRow>
      <OrgSwitcher
        variant="sidebar-header"
        onSwitched={onSwitched}
        fallback={
          <div className={cn(SIDEBAR_ORG_TRIGGER, "h-9 px-1.5 hover:bg-transparent")} data-testid="org-header-brand">
            {isForgeShell() ? <ReliantCloudBrand /> : <SidebarOrgLabel name="Reliant" />}
          </div>
        }
      />
    </SidebarOrgRow>
  );
}
import { useNavDrawer } from "../shell/shellFrame";
import { releaseNavDrawerHold } from "./navDrawerHold";
import type { ShellProject } from "./shellProject";

// Where a pick goes lives with the other scope moves (scope/scopeActions.ts).
export { pickTarget } from "../scope/scopeActions";

/** A pick opens a page: the narrow window's drawer closes, as for any row of the nav (shell/AppShell.tsx). */
function closeNavDrawer(): void {
  releaseNavDrawerHold();
  useNavDrawer.getState().setOpen(false);
}

/** What the scope row says: the lens, the one project, or All. */
export function scopeLabelOf(shell: ShellProject): { label: string; kind: "all" | "group" | "tag" | "several" | "project" | "app" } {
  if (shell.lens && shell.mode === "many") {
    if (shell.lens.kind === "group") return { label: shell.lensName ?? "Folder", kind: "group" };
    return { label: shell.lensName ?? shell.lens.tags.join(" or "), kind: "tag" };
  }
  if (shell.mode === "all") return { label: "All projects", kind: "all" };
  if (shell.mode === "many") return { label: `${shell.ids.length} projects`, kind: "several" };
  const appOnly = shell.row?.kind === "app" || (!shell.projectId && !!shell.name);
  return { label: shell.name ?? "Choose a project", kind: appOnly ? "app" : "project" };
}

const KIND_WORD: Partial<Record<ReturnType<typeof scopeLabelOf>["kind"], string>> = { group: "Folder", tag: "Tag", project: "Project" };

/**
 * The nav's top bar: the org (its menu) / the scope (the switcher). With no
 * org (no control plane, or a person in none) the brand's mark stands in for
 * the org half. With one, the mark stands before it wherever there is no
 * macOS title strip to carry the brand (shellBrand.tsx).
 */
export function ShellScopeHeaderRow({
  shell,
  pathname,
  onPicked,
  onOrgSwitched,
}: {
  shell: ShellProject;
  pathname: string;
  onPicked?: () => void;
  onOrgSwitched?: (orgId: string) => void;
}) {
  const brandSpot = useShellBrandSpot();
  const { active } = useActiveOrg();
  return (
    <SidebarOrgRow>
      <div className="flex min-w-0 flex-1 items-center gap-0.5" data-testid="shell-scope-header">
        {active && brandSpot === "scope-row" && <ShellBrandLogo className="pl-1.5" data-testid="shell-scope-brand" />}
        <OrgSwitcher
          variant="sidebar-scope"
          onSwitched={onOrgSwitched}
          fallback={<ShellBrandLogo className="px-1.5" data-testid="org-header-brand" />}
        />
        <span aria-hidden="true" className="shrink-0 select-none text-muted-foreground/60">
          /
        </span>
        <ProjectSwitcherRow shell={shell} pathname={pathname} onPicked={onPicked} inline />
      </div>
    </SidebarOrgRow>
  );
}

export function ProjectSwitcherRow({
  shell,
  pathname,
  onPicked = closeNavDrawer,
  inline = false,
}: {
  shell: ShellProject;
  pathname: string;
  /** Closes the host's drawer after a pick (the phone's, Mobile/MobileNavDrawer); by default the narrow window's. */
  onPicked?: () => void;
  /** In the header's chip (ShellScopeHeaderRow), not a row of its own. */
  inline?: boolean;
}) {
  const [open, setOpen] = useState(false);
  const inputRef = useRef<HTMLInputElement | null>(null);
  const triggerRef = useRef<HTMLButtonElement | null>(null);
  const { label, kind } = scopeLabelOf(shell);
  const word = inline ? undefined : KIND_WORD[kind];

  const unavailable = useObsReadOnly().unavailableReason;
  // A row's Share: mounted outside the popover, which closes under the dialog.
  const share = useShareProjectDialog();
  const control = (
    <>
      <Popover
        open={open}
        onOpenChange={setOpen}
        align="left"
        label="Switch scope"
        panelClassName="overflow-hidden"
        onOpenFocus={() => inputRef.current?.focus({ preventScroll: true })}
        trigger={(props) => (
          <button
            {...props}
            ref={(node) => {
              props.ref(node);
              triggerRef.current = node;
            }}
            type="button"
            data-testid="shell-project-switcher"
            data-mode={shell.mode}
            data-scope-kind={kind}
            aria-label={`Scope: ${label}. Switch scope`}
            // Tight in the chip: beside the mark and the org, "All projects" just fits the
            // nav's default width (e2e/shell-header.spec.ts).
            // 36px, or the host's row height where that is taller: the
            // phone's drawer sets 44px rows, and this was its one 38px target.
            className={inline ? cn(SIDEBAR_ORG_TRIGGER, "h-[max(2.25rem,var(--row-h))] gap-1.5 pl-1.5 pr-1") : SIDEBAR_PROJECT_TRIGGER}
          >
            {kind === "group" ? (
              <GroupMark />
            ) : kind === "tag" ? (
              <TagMark />
            ) : kind === "all" || kind === "several" ? (
              <AllMark />
            ) : kind === "app" ? (
              <AppWindow className="size-4 shrink-0 text-muted-foreground" aria-hidden="true" />
            ) : (
              <ProjectMark name={shell.name ?? "?"} id={shell.key ?? undefined} className="size-5 text-meta" />
            )}
            <span className="min-w-0 truncate font-semibold" data-testid="shell-project-name">
              {label}
            </span>
            {word ? <span className={cn("ml-auto shrink-0 text-meta text-muted-foreground")}>{word}</span> : null}
            <ChevronsUpDown className={cn("shrink-0 text-muted-foreground", inline ? "size-3.5" : "size-4", !word && "ml-auto")} aria-hidden="true" />
          </button>
        )}
      >
        {({ close }) => (
          <fieldset
            disabled={!!unavailable}
            aria-disabled={!!unavailable}
            title={unavailable}
            onClickCapture={unavailable ? (event) => { event.preventDefault(); event.stopPropagation(); } : undefined}
            onKeyDownCapture={unavailable ? (event) => { if (event.key !== "Escape") { event.preventDefault(); event.stopPropagation(); } } : undefined}
          >
            <ScopeSwitcherPanel
              pathname={pathname}
              onClose={close}
              onPicked={onPicked}
              inputRef={inputRef}
              addProjectFallbackFocus={() => triggerRef.current?.focus({ preventScroll: true })}
              onShare={(target) => {
                close();
                if (target.type === "project") share.openShare(target.project);
                else if (target.type === "folder") share.openFolderShare(target.group);
              }}
            />
          </fieldset>
        )}
      </Popover>
      {/* The one folder editor (New folder, the pencil and the breadcrumb's Edit folder open it). */}
      <GroupEditor />
      {share.dialog}
    </>
  );
  if (inline) return <div className="flex min-w-0 flex-1" data-testid="shell-switcher">{control}</div>;
  return <SidebarProjectRow testId="shell-switcher">{control}</SidebarProjectRow>;
}
