// Copyright (c) 2026 Reliant Labs

/**
 * A project's sharing state in words, with the way to change it, wherever a
 * project is listed (Settings › Projects, the Projects page, the project's
 * header). People looked for "Share" on the projects list and found only
 * rename, hide and remove; the one control lived in the project's own
 * Settings tab (ProjectSharingSection).
 *
 *   ProjectShareStateButton   "Private · Share" or "Shared with Acme · Share":
 *                             the state, which opens the Share dialog
 *   ProjectShareControl       the state and a Share button, for Settings' table
 *   useShareProjectDialog     the one way to open a project's or a folder's
 *                             Share dialog (ShareDialog.tsx), mounted once per
 *                             list
 *
 * Offered on the same terms as ProjectSharingSection (canShareProject): a
 * control plane, a project of an org, and the caller owns it. A viewer of a
 * project shared with them never gets the action.
 */

import { useCallback, useState, type ReactNode } from "react";
import { Lock, Users } from "lucide-react";

import Button from "@/components/forge-ui/button";
import Tooltip from "@/components/forge-ui/tooltip";
import { useActiveOrg } from "@/hooks/useOrgs";
import { cn } from "@/lib/utils";
import type { ScopeGroup } from "@/lib/projectGroups";
import type { Project } from "@/store/projectStore";

import { ShareDialog, type ShareTarget } from "./ShareDialog";
import { orgNameOf } from "./shareTargets";

/** "Private" or "Shared with <org>": the state in words. */
export function projectShareStateLabel(project: Pick<Project, "visibility">, orgName: string): string {
  return project.visibility === "org" ? `Shared with ${orgName}` : "Private";
}

/**
 * The Share dialog for one project or folder at a time, for a list:
 * `openShare(project)` or `openFolderShare(group)` opens it, `dialog` is
 * mounted once beside the list, and `orgName(project)` names the project's
 * org.
 */
export function useShareProjectDialog({ onClosed }: { onClosed?: () => void } = {}): {
  openShare: (project: Project) => void;
  openFolderShare: (group: ScopeGroup) => void;
  orgName: (project: Pick<Project, "org_id">) => string;
  dialog: ReactNode;
} {
  const { orgs } = useActiveOrg();
  const [target, setTarget] = useState<ShareTarget | null>(null);
  const orgName = useCallback((project: Pick<Project, "org_id">) => orgNameOf(orgs, project.org_id), [orgs]);
  const openShare = useCallback((project: Project) => setTarget({ type: "project", project }), []);
  const openFolderShare = useCallback((group: ScopeGroup) => setTarget({ type: "folder", group }), []);
  const close = () => {
    setTarget(null);
    onClosed?.();
  };
  const dialog = target ? <ShareDialog target={target} onClose={close} /> : null;
  return { openShare, openFolderShare, orgName, dialog };
}

/**
 * The state and "Share" as one quiet button, for a project row; on a phone the
 * state is its icon. Only for a project the caller can share (canShareProject).
 */
export function ProjectShareStateButton({
  project,
  orgName,
  onShare,
  className,
  testId,
}: {
  project: Project;
  orgName: string;
  onShare: (project: Project) => void;
  className?: string;
  testId?: string;
}) {
  const shared = project.visibility === "org";
  const Icon = shared ? Users : Lock;
  return (
    <Tooltip content={shared ? `Everyone in ${orgName} can open it, read-only.` : "Only you can open it."} delay={300}>
      <button
        type="button"
        onClick={(event) => {
          event.stopPropagation();
          onShare(project);
        }}
        aria-label={`Share ${project.name} (${projectShareStateLabel(project, orgName)})`}
        data-testid={testId}
        data-shared={shared ? "true" : "false"}
        className={cn(
          "inline-flex h-7 max-w-full items-center gap-1.5 rounded-md px-2 text-meta transition-colors hover:bg-foreground/5 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring",
          shared ? "text-foreground" : "text-muted-foreground",
          className,
        )}
      >
        <Icon className="h-3.5 w-3.5 shrink-0" aria-hidden="true" />
        <span className={cn(shared ? "truncate" : "shrink-0", "max-sm:sr-only")}>{projectShareStateLabel(project, orgName)}</span>
        <span aria-hidden="true" className="max-sm:hidden">·</span>
        <span className="shrink-0 font-medium text-primary-ink">Share</span>
      </button>
    </Tooltip>
  );
}

/**
 * The state in words over a real button, for a narrow column: "Shared" alone,
 * the org named by its title and the button's accessible name. Only for a
 * project the caller can share (canShareProject).
 */
export function ProjectShareControl({
  project,
  orgName,
  onShare,
  testId,
}: {
  project: Project;
  orgName: string;
  onShare: (project: Project) => void;
  testId?: string;
}) {
  const shared = project.visibility === "org";
  const Icon = shared ? Users : Lock;
  return (
    <span className="flex items-center gap-2 md:flex-col md:items-start md:gap-1 md:py-1">
      <span className={cn("inline-flex items-center gap-1.5 text-meta", shared ? "text-foreground" : "text-muted-foreground")} title={projectShareStateLabel(project, orgName)}>
        <Icon className="h-3.5 w-3.5 shrink-0" aria-hidden="true" />
        {shared ? "Shared" : "Private"}
      </span>
      <Button
        variant="outline"
        size="sm"
        onClick={() => onShare(project)}
        aria-label={`Share ${project.name}`}
        data-testid={testId}
        data-shared={shared ? "true" : "false"}
      >
        Share
      </Button>
    </span>
  );
}
