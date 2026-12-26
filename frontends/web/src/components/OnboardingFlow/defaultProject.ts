/**
 * The project a person builds in when they have none yet: the one onboarding's
 * Build an app starts in (useOnboardingComplete.ts ensureProject), and the one
 * Apps/startBuilding.ts makes outside onboarding.
 *
 * Its own module, not useOnboardingComplete.ts: that one imports the app's
 * router (navigateToChatAfterTour), and the project selector reaches this
 * through startBuilding.ts. Importing it from there put the whole app, and
 * the fixtures' app layer, in the import graph of everything that imports the
 * selector, the console's shop pack included
 * (fixtures/shop/__tests__/appLayer.test.ts, "the packs' boundaries").
 */

import { ConnectError, Code } from "@connectrpc/connect";
import { projectsFolderIn } from "@/components/Projects/newProjectPath";
import { CLOUD_PROJECT_ROOT } from "@/lib/cloudProjectPath";
import { logger } from "@/lib/logger";
import { joinPath } from "@/lib/pathUtils";
import { DEFAULT_PROJECT_NAME } from "@/lib/starterProject";
import type { Project } from "@/store/projectStore";

export const HOME_UNREADABLE_MESSAGE =
  "Reliant couldn't read your computer's home folder. Check that it's on and connected, then try again.";

/** Whether the machine a project made with none named lands on is a cloud one. */
async function defaultMachineIsCloud(): Promise<boolean> {
  try {
    const [{ fetchDaemonList }, { queryClient }, { defaultMachineDaemon }, { isCloudDaemon }] = await Promise.all([
      import("@/hooks/daemon-registry-queries"),
      import("@/lib/query-client"),
      import("@/lib/chatMachine"),
      import("@/components/Projects/picker/format"),
    ]);
    return isCloudDaemon(defaultMachineDaemon(await fetchDaemonList(queryClient))?.daemonType);
  } catch (err) {
    logger.warn("[OnboardingComplete] could not read the machine list", err);
    return false;
  }
}

/**
 * A cloud machine has one projects folder; a person's own computer is asked for
 * its home. When it can't say, this fails: a cloud path means nothing there.
 */
async function defaultProjectPath(isCloud: boolean): Promise<string> {
  // Callers judge `cloud` by the connected machine, so a sleeping cloud machine
  // arrives here as not cloud: ask the machine list before asking its disk.
  if (isCloud || (await defaultMachineIsCloud())) return joinPath(CLOUD_PROJECT_ROOT, DEFAULT_PROJECT_NAME);
  const { fetchDirectoryListing } = await import("@/hooks/file-system-queries");
  let home: string;
  try {
    home = (await fetchDirectoryListing("")).path;
  } catch (err) {
    logger.warn("[OnboardingComplete] could not read the home folder", err);
    throw new Error(HOME_UNREADABLE_MESSAGE);
  }
  const projects = projectsFolderIn(home);
  if (!projects) throw new Error(HOME_UNREADABLE_MESSAGE);
  return joinPath(projects, DEFAULT_PROJECT_NAME);
}

/**
 * The current project, else the first one, else a new default project (on a
 * cloud machine's disk when `cloud`, else under the machine's home), selected.
 * "Build an app" with no project yet starts here, as onboarding's Build an app
 * does (Apps/startBuilding.ts).
 */
export async function ensureDefaultProject({ cloud }: { cloud: boolean }): Promise<string> {
  const { useProjectStore } = await import("@/store/projectStore");
  const { fetchProjects } = await import("@/hooks/project-queries");
  const store = useProjectStore.getState();

  if (store.currentProject) {
    return store.currentProject.id;
  }

  const projects = await fetchProjects();
  if (projects.length > 0) {
    const first = projects[0];
    await useProjectStore.getState().selectProject(first);
    return first.id;
  }

  const projectPath = await defaultProjectPath(cloud);
  const projectName = DEFAULT_PROJECT_NAME;

  logger.info("[OnboardingComplete] Creating default project", { projectName, projectPath });

  let created: Project;
  try {
    created = await store.createProject({
      name: projectName,
      path: projectPath,
      description: "",
      is_git_repo: false,
      default_branch: "main",
    });
  } catch (err) {
    // The default folder is already registered (an earlier attempt got as far
    // as creating it, or another client did). Open that one rather than fail.
    if (!(err instanceof ConnectError && err.code === Code.AlreadyExists)) throw err;
    const existing = (await fetchProjects({ fresh: true })).find((p) => p.path === projectPath);
    if (!existing) throw err;
    created = existing;
  }

  await useProjectStore.getState().selectProject(created);

  return created.id;
}
