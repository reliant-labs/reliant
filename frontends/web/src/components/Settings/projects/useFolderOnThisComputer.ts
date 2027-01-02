import { useQueryClient } from "@tanstack/react-query";

import { ProjectInstallState, type ProjectDaemon } from "@/gen/reliant/v1/project_pb";
import { projectServiceQueries, useListProjectDaemons } from "@/hooks/project-service-hooks_gen";
import { fetchLocalDaemonId, useLocalDaemonId } from "@/lib/localMachine";

/** The project's folder on that machine, or null when it has none there. */
function checkoutPath(rows: ProjectDaemon[], projectId: string, daemonId: string): string | null {
  const row = rows.find(
    (r) =>
      r.projectId === projectId &&
      r.daemonId === daemonId &&
      // A clone still landing, or failed, has no folder yet. Rows from before
      // install_state read as installed.
      (r.installState === ProjectInstallState.INSTALLED || r.installState === ProjectInstallState.UNSPECIFIED),
  );
  return row?.path || null;
}

/**
 * Where a project is on this computer. A project can lie in a different folder
 * on each machine, and `project.path` is the one on the machine that created it.
 * Without an id for this computer (the browser, an older desktop app) that path
 * is all there is.
 */
export function useFolderOnThisComputer(project: { id: string; path: string }) {
  const localDaemonId = useLocalDaemonId(project.id);
  const queryClient = useQueryClient();
  const { data } = useListProjectDaemons({}, { enabled: !!localDaemonId });
  const here = localDaemonId && data ? checkoutPath(data.projectDaemons, project.id, localDaemonId) : undefined;

  return {
    /** The folder to show: this computer's when it has one. */
    path: here || project.path,
    /** This computer is known not to hold the project. */
    missing: here === null,
    /** The folder to open, asked again at the click; null when there is none here. */
    resolve: async (): Promise<string | null> => {
      const daemonId = await fetchLocalDaemonId();
      if (!daemonId) return project.path;
      const rows = await queryClient.fetchQuery(projectServiceQueries.listProjectDaemons({}, { staleTime: 0 }));
      return checkoutPath(rows.projectDaemons, project.id, daemonId);
    },
  };
}
