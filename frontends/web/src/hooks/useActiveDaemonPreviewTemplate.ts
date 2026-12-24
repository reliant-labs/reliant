import { DaemonStatus, type DaemonInfo } from "../gen/reliant/v1/daemon_registry_pb";
import { isManagedDaemon } from "../lib/daemonType";
import { fetchLocalDaemonId, useLocalDaemonId } from "../lib/localMachine";
import { logger } from "../lib/logger";
import { queryClient } from "../lib/query-client";
import { daemonServiceQueries, useGetDaemon } from "./controlplane/daemon-service-hooks_gen";
import { cachedDaemonList } from "./daemon-registry-queries";
import { useDaemonStatus } from "./useDaemonStatus";

/**
 * How the preview template reads control-plane GetDaemon: the machine's one
 * GetDaemon entry (daemonServiceKeys.getDaemon), which Settings › Machines and
 * MachineCost read too.
 */
export const DAEMON_PREVIEW_READ = {
  staleTime: 5 * 60_000, // the URL shape is static per daemon
  retry: 1,
} as const;

/**
 * The daemon whose dev servers need a preview URL, or "": a cloud machine, and
 * a self-hosted one on another computer while its preview tunnel is open. On
 * this computer (localDaemonId) localhost is the daemon's already, and without
 * a tunnel the control plane would still return a template that leads nowhere.
 * In the browser no machine is known to be this computer, so a tunnelled one
 * gets its preview URL, which works from there too.
 */
function previewDaemonId(daemon: DaemonInfo | undefined, localDaemonId: string | null): string {
  if (!daemon) return "";
  if (isManagedDaemon(daemon.daemonType)) return daemon.daemonId;
  return daemon.previewTunnelOpen && daemon.daemonId !== localDaemonId ? daemon.daemonId : "";
}

/**
 * The active daemon's preview URL template (`https://{port}-<id>.<domain>`),
 * when its dev servers are reached through one (previewDaemonId); undefined
 * otherwise.
 */
export function useActiveDaemonPreviewTemplate(): string | undefined {
  const { activeDaemon } = useDaemonStatus();
  const localDaemonId = useLocalDaemonId(activeDaemon?.daemonId);
  const daemonId = previewDaemonId(activeDaemon, localDaemonId);
  const { data } = useGetDaemon({ daemonId }, { ...DAEMON_PREVIEW_READ, enabled: Boolean(daemonId) });
  // A disabled query still returns what another reader cached for its key.
  return (daemonId && data?.workspaceBaseDomain) || undefined;
}

/**
 * useActiveDaemonPreviewTemplate for a non-React caller (a link click): the
 * daemon list as the app holds it, and the template from the shared cache
 * entry, fetched if it is not there. Undefined on any failure — the caller
 * then treats localhost as this machine's, as it did before cloud daemons.
 */
export async function readActiveDaemonPreviewTemplate(): Promise<string | undefined> {
  const activeDaemon = cachedDaemonList(queryClient)?.find((d) => d.status === DaemonStatus.ACTIVE);
  // Only a tunnelled machine can be this computer, so only it asks.
  const localDaemonId = activeDaemon?.previewTunnelOpen ? await fetchLocalDaemonId() : null;
  const daemonId = previewDaemonId(activeDaemon, localDaemonId);
  if (!daemonId) return undefined;
  try {
    // No retry: a click waits on this, and a miss only means localhost stays localhost.
    return (await queryClient.fetchQuery(daemonServiceQueries.getDaemon({ daemonId }, { ...DAEMON_PREVIEW_READ, retry: 0 }))).workspaceBaseDomain || undefined;
  } catch (error) {
    logger.warn("[preview] Could not read the active daemon's preview URL:", error);
    return undefined;
  }
}
