import { ConnectError } from "@connectrpc/connect";
import {
  DAEMON_CONNECTING_REASONS,
  retryDaemonActionAcrossWake,
} from "@reliantlabs/app-core/daemon-retry";

import { DaemonWakingSchema } from "../gen/reliant/v1/daemon_registry_pb";

const POLL_MS = 2_000;

/**
 * Run an action that may find its machine asleep. When the server woke the
 * machine for it, the action did not run, so it is asked again until the
 * machine is up. Any other failure is thrown at once.
 */
export function retryAcrossWake<T>(action: () => Promise<T>, onWaking: () => void): Promise<T> {
  return retryDaemonActionAcrossWake(action, {
    onWaking,
    wakingDaemonId: (error) =>
      ConnectError.from(error).findDetails(DaemonWakingSchema)[0]?.daemonId || null,
    isRetryable: (error) => {
      const reason = ConnectError.from(error).metadata.get("x-forge-error-reason");
      return DAEMON_CONNECTING_REASONS.some((known) => known === reason);
    },
    wait: () => new Promise((resolve) => setTimeout(resolve, POLL_MS)),
  });
}
