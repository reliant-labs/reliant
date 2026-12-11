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
import { logger } from "@/lib/logger";
import type { Project } from "@/store/projectStore";

const DEFAULT_PROJECT_NAME = "my-project";
const CLOUD_DEFAULT_PROJECT_PATH = `/home/workspace/projects/${DEFAULT_PROJECT_NAME}`;

async function defaultProjectPath(isCloud: boolean): Promise<string> {
  if (isCloud) return CLOUD_DEFAULT_PROJECT_PATH;
  try {
    const { fetchDirectoryListing } = await import("@/hooks/file-system-queries");
    const result = await fetchDirectoryListing("");
    const home = result.path || "~";
    return `${home}/Projects/${DEFAULT_PROJECT_NAME}`;
  } catch {
    return CLOUD_DEFAULT_PROJECT_PATH;
  }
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
