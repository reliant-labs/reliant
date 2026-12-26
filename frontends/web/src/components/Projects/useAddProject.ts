// Copyright (c) 2025 Reliant Labs

/**
 * The ways to add a project — new, clone a repository, open a folder — as one
 * hook, so the Add project dialog and the first-run state offer exactly the
 * same actions with the same availability rules.
 *
 * Adding a project opens it: the new project becomes the context of a fresh
 * new-chat view (openNewChat). If the sidebar is filtered to another project,
 * the filter moves to the new one, so the project just added is the one the
 * list shows.
 */

import { useCallback, useMemo, useState } from "react";
import { defaultMachineDaemon } from "../../lib/chatMachine";
import { useCurrentMachineStore } from "../../store/currentMachineStore";
import { useQueryClient } from "@tanstack/react-query";
import { Code, ConnectError } from "@connectrpc/connect";
import { Cloud, FolderOpen, GitFork, Plus } from "lucide-react";

import { useDaemonStatus } from "../../hooks/useDaemonStatus";
import { fileSystemServiceQueries } from "../../hooks/file-system-service-hooks_gen";
import { useListProjectDaemons } from "../../hooks/project-service-hooks_gen";
import { invalidateDaemonList } from "../../hooks/daemon-registry-queries";
import { useGitHubCredential } from "../../hooks/useGitHubCredential";
import { createProjectFromRepo, createProjectWithResult, fetchProjects, type Project } from "../../hooks/project-queries";
import { machineDisplayName } from "../../lib/machineName";
import { markMachineGone, useGoneMachinesVersion, withoutGoneMachines } from "../../lib/goneMachines";
import { basename, dirname, joinPath } from "../../lib/pathUtils";
import { toast } from "../../lib/toast-manager";
import { cloudPathForRepo, repoNameFromUrl } from "../../lib/cloudProjectPath";
import { capabilities } from "../../services/controlPlane/capabilities";
import type { GitRepo } from "../../services/controlPlane/git";
import { openNewChat } from "../../store/openChat";
import { useProjectStore } from "../../store/projectStore";
import { shellProjectNow } from "../../lib/urlState/shellScopeStore";
import { addProjectLead } from "./addProjectActions";
import type { AddProjectAction } from "./picker/addProjectActionModel";
import { isCloudDaemon } from "./picker/format";
import {
  cloneAvailability,
  cloneDescription,
  describeCloneError,
  isCloneTargetGone,
  pickCloneTarget,
} from "./cloneTargets";
import { isMissingFolderError, listedNames, newFolderName, takenNames } from "./newProjectPath";
import { retryWhileRecovering } from "./machineFolderErrors";
import {
  CLONE_REPOSITORY_LABEL,
  NEW_PROJECT_COPY,
  NEW_PROJECT_LABEL,
  NEW_PROJECT_NO_MACHINE_COPY,
  NO_CHECKOUT_PROJECT_COPY,
  NO_CHECKOUT_PROJECT_LABEL,
  OPEN_FOLDER_LABEL,
} from "./projectCopy";

/** A new project's folder: named under `parent`, or at exactly `path`. */
export type NewFolderRequest = { name: string; daemonId: string } & (
  | { parent: string; avoid?: ReadonlyArray<string>; path?: undefined }
  | { path: string; parent?: undefined; avoid?: undefined }
);

/** How many numbered names to try when the server says one is a project's already. */
const NEW_FOLDER_ATTEMPTS = 5;

// The server classifies a duplicate path as AlreadyExists; the code is the
// signal, not the message.
function isAlreadyExistsError(error: unknown): boolean {
  return error instanceof ConnectError && error.code === Code.AlreadyExists;
}

/**
 * Open a project that was just added (or that already existed), with a new
 * chat on `daemonId` when one is named: the machine the folder or clone is
 * on. Without it, a folder that attached to a project already installed on
 * the default machine would open a chat there instead.
 */
export async function openAddedProject(project: Pick<Project, "id">, daemonId?: string): Promise<void> {
  const filter = shellProjectNow();
  if (filter && filter !== project.id) {
    await useProjectStore.getState().setProjectFilter(project.id);
  }
  await openNewChat({ projectId: project.id, daemonId });
}

interface UseAddProjectOptions {
  /** Called once a project was added and opened (close a dialog). */
  onAdded?: (project: Project) => void;
  /** Called when the user picks Clone a repository (show the repo list). */
  onChooseClone: () => void;
  /** Called when the browser must show the in-app folder browser. */
  onChooseFolderInBrowser: () => void;
  /** Called when the user picks Start without a repo (ask for its name). */
  onChooseNew?: () => void;
  /** Called when the user picks New project. Given, it leads the actions. */
  onChooseCreate?: () => void;
}

export function useAddProject({ onAdded, onChooseClone, onChooseFolderInBrowser, onChooseNew, onChooseCreate }: UseAddProjectOptions) {
  const queryClient = useQueryClient();
  const { refetch: refetchProjectMachines } = useListProjectDaemons({});
  const { daemons, activeDaemon, loading: daemonLoading } = useDaemonStatus();
  const currentMachineId = useCurrentMachineStore((state) => state.daemonId);
  const folderDaemonId = currentMachineId ?? defaultMachineDaemon(daemons)?.daemonId;
  // Offline machines remain selectable: browsing explains how to reconnect.
  const machineReachable = daemons.length > 0 || daemonLoading;
  const { hasToken: hasGitHubCredential } = useGitHubCredential();
  const [cloneStatus, setCloneStatus] = useState<string | null>(null);

  // Cloud machines are the only valid clone targets. Machines the control
  // plane has already said are gone this session are never offered again
  // (lib/goneMachines).
  const goneVersion = useGoneMachinesVersion();
  const cloudDaemons = useMemo(
    () => withoutGoneMachines(daemons.filter((d) => isCloudDaemon(d.daemonType))),
    // goneVersion re-runs the filter when a machine is marked gone.
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [daemons, goneVersion],
  );
  const machineNameFor = useCallback(
    (daemonId: string) => {
      const d = daemons.find((x) => x.daemonId === daemonId);
      return d ? machineDisplayName(d) : `machine ${daemonId.slice(0, 8)}`;
    },
    [daemons],
  );

  const cloneState = useMemo(() => cloneAvailability(cloudDaemons), [cloudDaemons]);
  const showClone = capabilities.cloudDaemons;
  const cloneLeads =
    showClone &&
    addProjectLead({ hasCloudDaemons: cloudDaemons.length > 0, activeDaemonType: activeDaemon?.daemonType }) ===
      "clone";

  // The machine the next clone uses: the user's explicit choice while it is
  // still on offer, else the most recently used one, else any that will
  // drain the queue.
  const [chosenCloneDaemonId, setChosenCloneDaemonId] = useState<string | null>(null);
  const chosenStillOffered =
    chosenCloneDaemonId !== null && cloudDaemons.some((d) => d.daemonId === chosenCloneDaemonId);
  const effectiveCloneDaemonId =
    (chosenStillOffered ? chosenCloneDaemonId : null) ??
    pickCloneTarget(cloudDaemons)?.daemonId ??
    (cloneState.kind === "ready" ? cloneState.target.daemonId : null);

  const finish = useCallback(
    async (project: Project, daemonId?: string) => {
      await openAddedProject(project, daemonId);
      onAdded?.(project);
    },
    [onAdded],
  );

  // CreateProjectFromRepo owns clone + create + install server-side. It
  // returns once the clone is QUEUED: the machine may still be asleep, so the
  // copy never claims the checkout exists yet.
  const cloneRepo = useCallback(
    async (repo: GitRepo) => {
      const targetDaemonId = effectiveCloneDaemonId;
      if (!targetDaemonId) {
        toast.error(cloneState.kind === "blocked" ? cloneState.reason : "No machine available to clone onto");
        return;
      }
      const projectName = repoNameFromUrl(repo.cloneUrl) || repo.fullName;
      const targetHost = machineNameFor(targetDaemonId);
      setCloneStatus(`Queueing ${projectName} for ${targetHost}…`);
      try {
        const result = await createProjectFromRepo({
          cloneUrl: repo.cloneUrl,
          daemonId: targetDaemonId,
          name: projectName,
          branch: repo.defaultBranch || "main",
          path: cloudPathForRepo(repo),
        });
        if (result.queued) {
          toast.info(`Queued — ${projectName} will clone when ${result.daemonName || targetHost} is ready`);
        }
        if (result.project) {
          const openedId = result.project.id;
          const opened = (await fetchProjects({ fresh: true })).find((p) => p.id === openedId);
          if (opened) await finish(opened, result.projectDaemon?.daemon_id || targetDaemonId);
        }
      } catch (err) {
        if (isCloneTargetGone(err)) {
          // Stop offering a machine the control plane does not have.
          markMachineGone(targetDaemonId);
          setChosenCloneDaemonId(null);
          invalidateDaemonList(queryClient);
        }
        toast.error(describeCloneError(err, machineNameFor(targetDaemonId)));
      } finally {
        setCloneStatus(null);
      }
    },
    [cloneState, effectiveCloneDaemonId, finish, machineNameFor, queryClient],
  );

  // Register (or reopen) a project for a folder the user picked.
  const openFolderPath = useCallback(
    async (selectedPath: string, daemonId: string | undefined = folderDaemonId) => {
      const projectName = basename(selectedPath) || selectedPath || "Untitled project";
      const loadingToast = toast.loading(`Opening ${projectName}…`);
      try {
        const created = await createProjectWithResult({
          name: projectName,
          path: selectedPath,
          description: "",
          default_branch: "main",
          daemon_id: daemonId,
        });
        await finish(created.project, created.projectDaemon?.daemon_id || daemonId);
      } catch (error) {
        if (isAlreadyExistsError(error)) {
          const machines = await refetchProjectMachines();
          const existing = machines.data?.projectDaemons.find((row) => row.daemonId === daemonId && row.path === selectedPath);
          const found = (await fetchProjects({ fresh: true })).find((p) => existing ? p.id === existing.projectId : !daemonId && p.path === selectedPath);
          if (found) {
            toast.success(`Opening ${found.name}, which is already a project`);
            await finish(found, existing?.daemonId || daemonId);
            return;
          }
        }
        // createProject suppresses AlreadyExists for this recovery path.
        if (isAlreadyExistsError(error)) toast.error(error);
      } finally {
        toast.dismiss(loadingToast);
      }
    },
    [finish, folderDaemonId, refetchProjectMachines],
  );

  // New project: a folder that is not there yet. The server makes whatever
  // path it is given, existing or not, so this reads the parent first (fresh:
  // the preview may be old) and numbers a taken name. A typed path that exists
  // is refused: working in an existing folder is Open a folder.
  const createNewProject = useCallback(
    async ({ name, daemonId, parent, path, avoid = [] }: NewFolderRequest) => {
      const folderParent = path === undefined ? parent : dirname(path);
      const readEntries = async (): Promise<string[]> => {
        try {
          const listing = await queryClient.fetchQuery(
            fileSystemServiceQueries.listDirectory(
              { path: folderParent, daemonId },
              { staleTime: 0, retry: retryWhileRecovering, retryDelay: 1000 },
            ),
          );
          return listedNames(listing, daemonId);
        } catch (error) {
          // The server creates the parent along with the folder.
          if (isMissingFolderError(error)) return [];
          throw error;
        }
      };
      const [entries, projects, checkouts] = await Promise.all([
        readEntries(),
        fetchProjects({ fresh: true }),
        refetchProjectMachines(),
      ]);
      const taken = takenNames(folderParent, entries, [
        ...projects.map((p) => p.path),
        ...(checkouts?.data?.projectDaemons ?? []).filter((row) => row.daemonId === daemonId).map((row) => row.path),
        ...avoid,
      ]);
      if (path !== undefined && taken.has(basename(path).toLowerCase())) {
        throw new Error(`${path} already exists. Choose another folder, or use Open a folder to work in it.`);
      }

      for (let attempt = 1; ; attempt += 1) {
        const folder =
          path === undefined ? newFolderName(name, taken, projects.map((p) => p.name)) : basename(path);
        let created;
        try {
          created = await createProjectWithResult({
            name: name.trim() || folder,
            path: path ?? joinPath(folderParent, folder),
            description: "",
            default_branch: "main",
            daemon_id: daemonId,
          });
        } catch (error) {
          // A project this list does not show holds the path.
          if (path === undefined && isAlreadyExistsError(error) && attempt < NEW_FOLDER_ATTEMPTS) {
            taken.add(folder.toLowerCase());
            continue;
          }
          throw error;
        }
        await finish(created.project, created.projectDaemon?.daemon_id || daemonId);
        return;
      }
    },
    [finish, queryClient, refetchProjectMachines],
  );

  // A project with no checkout: the server picks its path and contacts no
  // machine, so this works with none connected.
  const createNoCheckoutProject = useCallback(
    async (name: string) => {
      const created = await createProjectWithResult({ name: name.trim(), path: "", description: "", no_checkout: true });
      await finish(created.project);
    },
    [finish],
  );

  // Always pick the machine first. DirectoryPicker offers the native dialog
  // only when the desktop app can identify that machine as this computer.
  const chooseFolder = useCallback(() => {
    onChooseFolderInBrowser();
  }, [onChooseFolderInBrowser]);

  // The methods, the leading one first. Each stays visible and says why when
  // it cannot be used, so there is never a state with no way to add a project.
  const actions: AddProjectAction[] = [];
  if (onChooseCreate) {
    // Never disabled: with no machine, it leads to connecting one.
    actions.push({
      kind: "create",
      label: NEW_PROJECT_LABEL,
      description: machineReachable ? NEW_PROJECT_COPY : NEW_PROJECT_NO_MACHINE_COPY,
      icon: Plus,
      onClick: onChooseCreate,
      disabled: false,
      lead: true,
      testId: "add-project-create",
    });
  }
  // Which of the two ways to bring code in comes first.
  if (showClone) {
    actions.push({
      kind: "clone",
      label: CLONE_REPOSITORY_LABEL,
      description: cloneDescription({ cloneState, hasGitHubCredential }),
      icon: GitFork,
      onClick: onChooseClone,
      disabled: cloneState.kind === "blocked",
      lead: !onChooseCreate && cloneLeads,
      testId: "add-project-clone",
    });
  }
  actions.push({
    kind: "open",
    label: OPEN_FOLDER_LABEL,
    description: !machineReachable
      ? "Connect the machine that holds it first."
      : "Choose a machine, then browse to a folder or type its path. Reliant works in it where it is.",
    icon: FolderOpen,
    onClick: () => void chooseFolder(),
    disabled: !machineReachable,
    lead: !onChooseCreate && !cloneLeads,
    testId: "add-project-open-folder",
  });
  // With no machine, New project offers this itself, saying what it gives up.
  if (onChooseNew && (machineReachable || !onChooseCreate)) {
    actions.push({
      quiet: !!onChooseCreate,
      kind: "new",
      label: NO_CHECKOUT_PROJECT_LABEL,
      description: NO_CHECKOUT_PROJECT_COPY,
      icon: Cloud,
      onClick: onChooseNew,
      disabled: false,
      lead: false,
      testId: "add-project-no-checkout",
    });
  }
  const rank = (a: AddProjectAction) => (a.lead ? 0 : a.kind === (cloneLeads ? "clone" : "open") ? 1 : 2);
  actions.sort((a, b) => rank(a) - rank(b));

  return {
    actions,
    daemons,
    machineReachable,
    daemonLoading,
    folderDaemonId,
    cloudDaemons,
    effectiveCloneDaemonId,
    setChosenCloneDaemonId,
    cloneRepo,
    openFolderPath,
    createNewProject,
    createNoCheckoutProject,
    cloneStatus,
  };
}
