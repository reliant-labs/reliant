import Modal from "../forge-ui/modal";
import Button from "@/components/forge-ui/button";
import { useProjectCatalog } from "@/hooks/project-catalog-queries";
import { PROJECT_RESTORE_DAYS } from "@/services/projects/bulkDelete";
import { ownAppsOf, type ProjectCatalog } from "@/services/projects/catalog";
import { collapseHomePath } from "../../lib/pathUtils";
import type { Project } from "../../store/projectStore";

interface RemoveProjectModalProps {
  isOpen: boolean;
  onClose: () => void;
  onConfirm: () => void;
  project: Project | null;
  /** True while the removal request is in flight — disables both buttons. */
  isRemoving?: boolean;
}

/** The project's hosted apps a delete takes along, and the ones another project keeps. */
export interface AppsThatGo {
  going: string[];
  kept: string[];
}

/**
 * The org apps deleting `projectId` deletes with it, as the catalog shows
 * them: its own repository's apps the org hosts (ownAppsOf), less those
 * another project in the list still holds. The server decides for real
 * (DeleteProject's app_deletions); this is what the dialog can say before.
 */
export function appsThatGo(catalog: ProjectCatalog | undefined, projectId: string): AppsThatGo {
  const out: AppsThatGo = { going: [], kept: [] };
  const row = catalog?.rows.find((r) => r.kind === "project" && r.key === projectId);
  if (!catalog || !row || row.kind !== "project") return out;
  const heldElsewhere = new Set(
    catalog.rows.flatMap((r) => (r.kind === "project" && r.key !== projectId ? r.apps.map((a) => a.name) : [])),
  );
  for (const app of ownAppsOf(row)) {
    if (!app.hosted) continue;
    const list = heldElsewhere.has(app.name) ? out.kept : out.going;
    if (!list.includes(app.name)) list.push(app.name);
  }
  return out;
}

/**
 * Confirm forgetting ONE project. The consequence the user is worried about is
 * "will this delete my code" — so the answer leads, in plain words, and the
 * project being removed is shown as an identifier (name + path) so a user with
 * two checkouts of the same repo can tell which one this is. Its hosted apps
 * are deleted with it (owner, 2026-12-10), so the dialog names them.
 */
export function RemoveProjectModal({
  isOpen,
  onClose,
  onConfirm,
  project,
  isRemoving = false,
}: RemoveProjectModalProps) {
  const { catalog } = useProjectCatalog();
  if (!project) return null;
  const apps = appsThatGo(catalog, project.id);

  return (
    <Modal open={isOpen} onClose={onClose} title={`Remove ${project.name}?`} size="sm">
      <div className="flex flex-col gap-4">
        <p className="text-sm leading-relaxed text-muted-foreground text-pretty">
          {/* DeleteProject hides the project now and purges it after the
              restore window: chats, automations, settings and its project
              and repo memory. The app never asks to remove files, and the
              folder cannot be added again until the purge or a restore. */}
          Reliant removes this project with its chats, automations, settings and what it remembers
          about the project. You can restore it for {PROJECT_RESTORE_DAYS} days from Recently deleted
          on the Projects page; after that they are deleted for good. <span className="font-medium text-foreground">Nothing on disk is deleted</span> —
          your files and git history stay where they are.
        </p>

        <div className="rounded-md border border-border/60 bg-background px-3 py-2.5">
          <div className="truncate text-sm font-medium text-foreground">{project.name}</div>
          <div className="truncate font-mono text-xs text-muted-foreground" title={project.path}>
            {collapseHomePath(project.path)}
          </div>
        </div>

        {apps.going.length > 0 ? (
          <div className="flex flex-col gap-1.5 text-sm text-muted-foreground" data-testid="remove-project-apps">
            <p className="text-pretty">
              <span className="font-medium text-foreground">
                {apps.going.length === 1 ? "Its hosted app is deleted too" : "Its hosted apps are deleted too"}
              </span>{" "}
              — stopped now and purged after 7 days. Restoring the project brings{" "}
              {apps.going.length === 1 ? "it" : "them"} back until then.{" "}
              {apps.going.length === 1
                ? "If it has sign-in, its users' accounts go with it."
                : "If they have sign-in, their users' accounts go with them."}
            </p>
            <ul className="flex flex-wrap gap-1.5">
              {apps.going.map((name) => (
                <li key={name} className="rounded-md border border-border/60 px-2 py-0.5 font-mono text-xs text-foreground" data-testid="remove-project-app">
                  {name}
                </li>
              ))}
            </ul>
          </div>
        ) : null}
        {apps.kept.length > 0 ? (
          <p className="text-sm text-muted-foreground text-pretty" data-testid="remove-project-apps-kept">
            Kept, because another project holds {apps.kept.length === 1 ? "it" : "them"}: {apps.kept.join(", ")}.
          </p>
        ) : null}

        <div className="flex justify-end gap-2">
          <Button variant="ghost" size="md" onClick={onClose} disabled={isRemoving}>
            Cancel
          </Button>
          <Button
            variant="danger"
            size="md"
            onClick={onConfirm}
            loading={isRemoving}
            data-testid="remove-project-confirm"
          >
            {apps.going.length > 0 ? "Remove project and apps" : "Remove project"}
          </Button>
        </div>
      </div>
    </Modal>
  );
}
