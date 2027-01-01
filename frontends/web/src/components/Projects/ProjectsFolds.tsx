// Copyright (c) 2026 Reliant Labs

/**
 * The Projects page's folded sections (services/projects/projectsPage.ts):
 *
 *   SectionFoldHeading     a section's heading as a disclosure: its label, its
 *                          count, a chevron, and for an org owner or admin a
 *                          button that opens it and selects some of its rows,
 *                          saying which ("Select 42 not deployed"; the bulk
 *                          bar then deletes them through BulkDeleteDialog,
 *                          with all its confirmations).
 *   RecentlyDeletedSection what was deleted and can still come back, folded:
 *                          first the projects the server lets this person
 *                          restore, each with the date it is deleted for good
 *                          and a Restore button (RestoreProject decides again,
 *                          and its refusal is shown as it says it); then the
 *                          org's apps scheduled for deletion, each with the
 *                          date it will be purged and a link to its page,
 *                          where Cancel deletion lives
 *                          (Forge/Overview/AppDeletion.tsx). Only an org owner
 *                          or admin may cancel an app's deletion
 *                          (control-plane roleDeleteApp), so only they are
 *                          shown those: the page passes no app rows to anyone
 *                          else.
 */

import { useState } from "react";
import { Link } from "@tanstack/react-router";
import { useQueryClient } from "@tanstack/react-query";
import { AppWindow, ChevronRight, FolderGit2 } from "lucide-react";

import { userMessage } from "@reliantlabs/forge-web-runtime";

import Button from "@/components/forge-ui/button";
import type { Project as DeletedProject } from "@/gen/reliant/v1/project_pb";
import { invalidateAfterAppDeletionWrite } from "@/hooks/forge-app-deletion-queries";
import { restoreProject } from "@/hooks/project-queries";
import { appPath } from "@/lib/paths";
import { collapseHomePath } from "@/lib/pathUtils";
import { formatAbsoluteTime, formatRelativeTime } from "@/lib/relativeTime";
import { cn } from "@/lib/utils";
import { formatDeletionTime } from "@/services/forge/appDeletion";
import type { AppOnlyCatalogRow } from "@/services/projects/catalog";
import { restoreReport, type RestoreReport } from "@/services/projects/restore";

interface FoldHeadingProps {
  id: string;
  label: string;
  count: number;
  open: boolean;
  onToggle: () => void;
  /** The element the heading shows and hides. */
  controls: string;
  /**
   * Select `count` of the section's rows (opening it), named by what they are
   * ("Select 42 not deployed"); absent, or with none to select, no button.
   */
  selectSome?: { count: number; label: string; onSelect: () => void };
}

/** A folded section's heading: a disclosure button, and its select button for whoever may delete. */
export function SectionFoldHeading({ id, label, count, open, onToggle, controls, selectSome }: FoldHeadingProps) {
  return (
    // Wraps: on a phone the button takes its own line rather than squeeze the heading.
    <div className="flex flex-wrap items-center gap-x-2 gap-y-1 px-1">
      {/* The margin: a link that scrolls here must not land under the page's sticky bulk bar. */}
      <h2 id={id} className="scroll-mt-20 text-ui font-medium text-muted-foreground">
        <button
          type="button"
          onClick={onToggle}
          aria-expanded={open}
          aria-controls={controls}
          className="inline-flex items-center gap-1.5 rounded-md hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
          data-testid={`${id}-toggle`}
        >
          <ChevronRight aria-hidden className={cn("h-3.5 w-3.5 shrink-0 transition-transform", open && "rotate-90")} />
          {label}
          <span className="text-meta tabular-nums">({count})</span>
        </button>
      </h2>
      {selectSome && selectSome.count > 0 && (
        <button
          type="button"
          onClick={selectSome.onSelect}
          className="ml-auto rounded-md px-1 text-meta text-muted-foreground hover:text-foreground hover:underline focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
          data-testid={`${id}-select`}
        >
          Select {selectSome.count} {selectSome.label}
        </button>
      )}
    </div>
  );
}

interface RecentlyDeletedProps {
  /** The deleted projects the server lets this person restore (useDeletedProjects), listed first. */
  projects: readonly DeletedProject[];
  /** The scheduled apps to list (catalog listScheduled). With no project either, nothing renders. */
  rows: readonly AppOnlyCatalogRow[];
  open: boolean;
  onToggle: () => void;
  /** A project came back: say what did and what didn't. */
  onRestored: (report: RestoreReport) => void;
}

/**
 * "Recently deleted": the projects that can still be restored, each with the
 * date it is deleted for good and Restore; then the apps scheduled for
 * deletion, each with its purge date and a way to its Cancel deletion.
 */
export function RecentlyDeletedSection({ projects, rows, open, onToggle, onRestored }: RecentlyDeletedProps) {
  const count = projects.length + rows.length;
  if (count === 0) return null;
  const headingId = "projects-section-recently_deleted";
  const listId = `${headingId}-list`;
  const listClass = "divide-y divide-border-subtle overflow-hidden rounded-xl border border-border bg-card";
  return (
    <section aria-labelledby={headingId} className="flex flex-col gap-2" data-testid={headingId} data-open={String(open)}>
      <SectionFoldHeading id={headingId} label="Recently deleted" count={count} open={open} onToggle={onToggle} controls={listId} />
      {open && (
        <div id={listId} className="flex flex-col gap-2">
          {projects.length > 0 && (
            <>
              <p className="px-1 text-meta text-muted-foreground">
                Restoring a project brings back its chats and automations, and cancels the deletion of apps deleted with it that haven’t been purged yet. A purged app is gone for good.
              </p>
              <ul className={listClass}>
                {projects.map((project) => (
                  <DeletedProjectRow key={project.id} project={project} onRestored={onRestored} />
                ))}
              </ul>
            </>
          )}
          {rows.length > 0 && (
            <>
              <p className="px-1 text-meta text-muted-foreground">
                {projects.length > 0 ? "Apps are stopped" : "Stopped"}, and purged with their environments, data, domains and secrets after the date shown. Sign-in accounts of their users go too. Open one to cancel its deletion.
              </p>
              <ul className={listClass}>
                {rows.map((row) => (
                  <RecentlyDeletedRow key={row.key} row={row} />
                ))}
              </ul>
            </>
          )}
        </div>
      )}
    </section>
  );
}

function DeletedProjectRow({ project, onRestored }: { project: DeletedProject; onRestored: (report: RestoreReport) => void }) {
  const queryClient = useQueryClient();
  const [restoring, setRestoring] = useState(false);
  const [refusal, setRefusal] = useState("");
  const deleteAfter = project.deleteAfter ?? "";
  const date = formatDeletionTime(deleteAfter);
  const relative = deleteAfter ? formatRelativeTime(deleteAfter) : "";
  // Tells two projects of one name apart. A project with no checkout has no folder to show.
  const folder = project.noCheckout ? "" : collapseHomePath(project.path);

  const restore = async () => {
    setRestoring(true);
    setRefusal("");
    try {
      const response = await restoreProject(project.id);
      invalidateAfterAppDeletionWrite(queryClient);
      onRestored(restoreReport(project.name, response.triggersResumed, response.appDeletions));
    } catch (error) {
      setRefusal(userMessage(error, "The server did not answer."));
    } finally {
      setRestoring(false);
    }
  };

  return (
    <li className="flex min-h-12 flex-wrap items-center gap-x-3 gap-y-1 py-2.5 pl-4 pr-3" data-testid="projects-deleted-project" data-row-key={project.id}>
      <FolderGit2 aria-hidden className="h-4 w-4 shrink-0 text-muted-foreground" />
      <span className="flex min-w-0 flex-1 flex-col">
        <span className="truncate text-ui font-medium text-foreground">{project.name}</span>
        {/* Wraps: at phone width the date must not be cut off beside the button. */}
        <span className="text-meta text-muted-foreground" title={deleteAfter ? formatAbsoluteTime(deleteAfter) : undefined} data-testid="projects-deleted-purge">
          {date ? `Deleted for good after ${date}${relative ? ` (${relative})` : ""}` : "Scheduled for deletion"}
        </span>
        {folder && <span className="truncate text-meta text-muted-foreground" title={project.path}>{folder}</span>}
      </span>
      <Button variant="outline" size="sm" loading={restoring} onClick={() => void restore()} aria-label={`Restore ${project.name}`} data-testid="projects-restore">
        Restore
      </Button>
      {refusal && (
        <p role="alert" className="w-full pl-7 text-meta text-danger-ink" data-testid="projects-restore-error">
          {refusal}
        </p>
      )}
    </li>
  );
}

function RecentlyDeletedRow({ row }: { row: AppOnlyCatalogRow }) {
  const purgeAfter = row.app.hosted?.purgeAfter ?? "";
  const purgeDate = formatDeletionTime(purgeAfter);
  const relative = purgeAfter ? formatRelativeTime(purgeAfter) : "";
  return (
    <li className="group flex min-h-12 items-center pr-2 hover:bg-foreground/5" data-testid="projects-deleted-row" data-row-key={row.key}>
      <Link
        to={appPath(row.name)}
        className="no-color flex min-w-0 flex-1 items-center gap-3 self-stretch rounded-md py-2.5 pl-4 focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-ring"
        aria-label={`Open the ${row.name} app to cancel its deletion`}
      >
        <AppWindow aria-hidden className="h-4 w-4 shrink-0 text-muted-foreground" />
        <span className="flex min-w-0 flex-1 flex-col">
          <span className="truncate text-ui font-medium text-foreground group-hover:underline">{row.name}</span>
          <span className="truncate text-meta text-muted-foreground" title={purgeAfter ? formatAbsoluteTime(purgeAfter) : undefined} data-testid="projects-deleted-purge">
            {purgeDate ? `Purged after ${purgeDate}${relative ? ` (${relative})` : ""}` : "Scheduled for deletion"}
          </span>
        </span>
        <span className="shrink-0 text-meta text-primary-ink max-sm:hidden">Open to cancel</span>
      </Link>
    </li>
  );
}
