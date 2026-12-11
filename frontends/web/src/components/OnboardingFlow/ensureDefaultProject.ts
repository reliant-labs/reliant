/**
 * ensureDefaultProject: the current project, else the first, else a new
 * default one. Its own module so callers outside onboarding (Apps/
 * startBuilding.ts) import it without useOnboardingComplete's lazy
 * `@/routes` import, which would pull the app layer into everything that
 * reaches them (fixtures/shop's console pack among them: appLayer.test.ts).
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
 * ensureProject outside onboarding: the current project, else the first one,
 * else a new default project (on a cloud machine's disk when `cloud`, else
 * under the machine's home). "Build an app" with no project yet starts here,
 * as onboarding's Build an app does (Apps/startBuilding.ts).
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
