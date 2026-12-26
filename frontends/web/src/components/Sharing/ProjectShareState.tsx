// Copyright (c) 2026 Reliant Labs

/**
 * A project's sharing state in words, with the way to change it, wherever a
 * project is listed (Settings › Projects, the Projects page, the project's
 * header). People looked for "Share" on the projects list and found only
 * rename, hide and remove; the one control lived in the project's own
 * Settings tab (ProjectSharingSection).
 *
 *   ProjectShareStateButton   "Private · Share" or "Shared with Acme": the
 *                             state, which opens ShareProjectDialog
 *   useShareProjectDialog     the dialog, mounted once per list
 *
 * Offered on the same terms as ProjectSharingSection (canShareProject): a
 * control plane, a project of an org, and the caller owns it. A viewer of a
 * project shared with them never gets the action.
 */

import { useCallback, useState, type ReactNode } from "react";
import { Lock, Users } from "lucide-react";

import Tooltip from "@/components/forge-ui/tooltip";
import { useActiveOrg } from "@/hooks/useOrgs";
import { cn } from "@/lib/utils";
import type { Project } from "@/store/projectStore";

import { ShareProjectDialog } from "./ShareProjectDialog";

/** The org's name for `orgId`, else a generic one. */
export function orgNameOf(orgs: readonly { id: string; name: string }[], orgId: string | undefined): string {
  return orgs.find((org) => org.id === orgId)?.name ?? "your organization";
}

/** "Private" or "Shared with <org>": the state in words. */
export function projectShareStateLabel(project: Pick<Project, "visibility">, orgName: string): string {
  return project.visibility === "org" ? `Shared with ${orgName}` : "Private";
}

/**
 * The share dialog for one project at a time, for a list: `openShare(project)`
 * opens it, `dialog` is mounted once beside the list, and `orgName(project)`
 * names the project's org.
 */
export function useShareProjectDialog(): {
  openShare: (project: Project) => void;
  orgName: (project: Pick<Project, "org_id">) => string;
  dialog: ReactNode;
} {
  const { orgs } = useActiveOrg();
  const [target, setTarget] = useState<Project | null>(null);
  const orgName = useCallback((project: Pick<Project, "org_id">) => orgNameOf(orgs, project.org_id), [orgs]);
  const dialog = target ? (
    <ShareProjectDialog project={target} orgName={orgNameOf(orgs, target.org_id)} open onClose={() => setTarget(null)} />
  ) : null;
  return { openShare: setTarget, orgName, dialog };
}

/**
 * The state as a quiet button: "Private · Share" opens the dialog that shares
 * it, "Shared with Acme" the one that stops. Only for a project the caller
 * can share (canShareProject).
 */
export function ProjectShareStateButton({
  project,
  orgName,
  onShare,
  className,
  testId,
  compact = false,
}: {
  project: Project;
  orgName: string;
  onShare: (project: Project) => void;
  className?: string;
  testId?: string;
  /** A narrow column: "Shared" alone, the org named by the tooltip and the accessible label. */
  compact?: boolean;
}) {
  const shared = project.visibility === "org";
  const Icon = shared ? Users : Lock;
  return (
    <Tooltip content={shared ? `Shared with ${orgName}: members can see it, read-only. Click to stop sharing.` : `Only you can see it. Click to share it with ${orgName}.`} delay={300}>
      <button
        type="button"
        onClick={(event) => {
          event.stopPropagation();
          onShare(project);
        }}
        aria-label={shared ? `${project.name} is shared with ${orgName}: stop sharing` : `${project.name} is private: share it with ${orgName}`}
        data-testid={testId}
        data-shared={shared ? "true" : "false"}
        className={cn(
          "inline-flex h-7 max-w-full items-center gap-1.5 rounded-md px-2 text-meta transition-colors hover:bg-foreground/5 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring",
          shared ? "text-foreground" : "text-muted-foreground",
          className,
        )}
      >
        <Icon className="h-3.5 w-3.5 shrink-0" aria-hidden="true" />
        <span className={shared && !compact ? "truncate" : "shrink-0"}>{compact && shared ? "Shared" : projectShareStateLabel(project, orgName)}</span>
        {!shared && (
          <>
            <span aria-hidden="true">·</span>
            <span className="shrink-0 font-medium text-primary-ink">Share</span>
          </>
        )}
      </button>
    </Tooltip>
  );
}
