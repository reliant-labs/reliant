import Modal from "../forge-ui/modal";
import Button from "@/components/forge-ui/button";
import { useOrgAuthority } from "@/components/Forge/orgAuthority";
import { useArchivedChats, useChatList } from "@/hooks/chat-queries";
import { useProjectCatalog } from "@/hooks/project-catalog-queries";
import { useTriggers } from "@/hooks/trigger-queries";
import { PROJECT_RESTORE_DAYS } from "@/services/projects/bulkDelete";
import { isScheduledForDeletion, ownAppsOf, ownRepoOf, type ProjectCatalog } from "@/services/projects/catalog";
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

const sentenceList = (names: readonly string[]) =>
  names.length < 3 ? names.join(" and ") : `${names.slice(0, -1).join(", ")} and ${names[names.length - 1]}`;

/**
 * Whether the catalog shows `projectId` holding nothing but hosted apps it
 * owns: no machine, at most the one repository, and no other project of the
 * person's with that repository (an app they can't delete would move there).
 * Deleting such a project would only make the same project again for the app.
 * Chats and automations are read apart (RemoveProjectBody).
 */
export function holdsOnlyItsApps(catalog: ProjectCatalog | undefined, projectId: string): boolean {
  const rows = catalog?.rows ?? [];
  const row = rows.find((r) => r.kind === "project" && r.key === projectId);
  if (!row || row.kind !== "project" || row.partial || row.shared) return false;
  if (row.checkouts.length > 0 || row.repos.length > 1 || row.project.no_checkout) return false;
  // An app already scheduled for deletion is going, not staying.
  const apps = ownAppsOf(row).filter((app) => app.hosted && !isScheduledForDeletion(app));
  if (apps.length === 0 || apps.length !== row.apps.length || apps.some((app) => !app.owns)) return false;
  const remote = ownRepoOf(row)?.remote;
  return !remote || !rows.some((r) => r.kind === "project" && r.key !== projectId && !r.shared && ownRepoOf(r)?.remote === remote);
}

/**
 * Confirm forgetting ONE project. The consequence the user is worried about is
 * "will this delete my code" — so the answer leads, in plain words, and the
 * project being removed is shown as an identifier (name + path) so a user with
 * two checkouts of the same repo can tell which one this is. Its hosted apps
 * are deleted with it (owner, 2026-12-10), so the dialog names them. A person
 * who may not delete the org's apps is told they stay, and each gets a home;
 * and when the project holds nothing but such apps, no delete is offered.
 */
export function RemoveProjectModal({ isOpen, onClose, project, ...rest }: RemoveProjectModalProps) {
  if (!project) return null;
  return (
    <Modal open={isOpen} onClose={onClose} title={`Remove ${project.name}?`} size="sm">
      <RemoveProjectBody {...rest} onClose={onClose} project={project} />
    </Modal>
  );
}

/** The dialog's content, mounted only while it is open: its reads run then alone. */
function RemoveProjectBody({
  onClose,
  onConfirm,
  project,
  isRemoving = false,
}: Omit<RemoveProjectModalProps, "isOpen" | "project"> & { project: Project }) {
  const { catalog } = useProjectCatalog();
  const apps = appsThatGo(catalog, project.id);
  // Only an org owner or admin deletes an app; unknown is left to the server.
  const appsStay = useOrgAuthority() === "member" && apps.going.length > 0;
  const askWhatElse = appsStay && holdsOnlyItsApps(catalog, project.id);
  const chats = useChatList(askWhatElse ? project.id : undefined);
  const archived = useArchivedChats({ enabled: askWhatElse });
  const triggers = useTriggers(project.id, { enabled: askWhatElse });
  // Every read has to say "nothing": while one is out, or the archived list
  // has more pages than were read, delete is offered.
  const nothingElse =
    askWhatElse &&
    chats.data?.length === 0 &&
    triggers.data?.length === 0 &&
    archived.data !== undefined &&
    archived.hasNextPage === false &&
    !archived.data.some((chat) => chat.projectId === project.id);
  const one = apps.going.length === 1;

  if (nothingElse) {
    return (
      <div className="flex flex-col gap-4">
        <p className="text-sm leading-relaxed text-foreground text-pretty" data-testid="remove-project-stays">
          Only an admin can delete {sentenceList(apps.going)}, so this project stays.
        </p>
        <div className="flex justify-end">
          <Button variant="secondary" size="md" onClick={onClose}>
            Close
          </Button>
        </div>
      </div>
    );
  }

  return (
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
          {appsStay ? (
            <p className="text-pretty">
              <span className="font-medium text-foreground">{one ? "Its hosted app stays" : "Its hosted apps stay"}</span>{" "}
              — only an org owner or admin can delete {one ? "it" : "them"}. {one ? "It gets its own project" : "Each gets its own project"},
              or moves to the one of yours that has its code. Restoring this project brings {one ? "it" : "them"} back.
            </p>
          ) : (
            <p className="text-pretty">
              <span className="font-medium text-foreground">
                {one ? "Its hosted app is deleted too" : "Its hosted apps are deleted too"}
              </span>{" "}
              — stopped now and purged after 7 days. Restoring the project brings {one ? "it" : "them"} back until then.{" "}
              {one ? "If it has sign-in, its users' accounts go with it." : "If they have sign-in, their users' accounts go with them."}
            </p>
          )}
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
          {apps.going.length > 0 && !appsStay ? "Remove project and apps" : "Remove project"}
        </Button>
      </div>
    </div>
  );
}
