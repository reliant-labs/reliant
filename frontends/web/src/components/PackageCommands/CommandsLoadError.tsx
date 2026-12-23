import { useDaemonWait } from "../../hooks/useDaemonWait";
import { isNoMachineError, isReadWaitingOnMachine } from "../../lib/daemon-errors";
import { DaemonWaitState } from "../DaemonWaitState";
import { NoMachineState } from "../NoMachineState";

/**
 * Why the Commands panel's lists did not load. A machine that is asleep,
 * starting, reconnecting or not there is a state with its own copy and retry,
 * as in the file tree; only what is left is an error.
 */
export function CommandsLoadError({ error, onRetry }: { error: Error | null; onRetry: () => void }) {
  const waiting = isReadWaitingOnMachine(error);
  const wait = useDaemonWait({ waiting, onRetry });

  if (!error) return null;
  if (waiting) {
    return wait.state ? (
      <DaemonWaitState state={wait.state} variant="inline" secondary onRetry={wait.retryNow} />
    ) : null;
  }
  if (isNoMachineError(error)) {
    return <NoMachineState purpose="run this project's commands" onMachineConnected={onRetry} />;
  }
  return <div className="px-4 py-2 bg-destructive/10 text-destructive-ink text-sm">{error.message}</div>;
}
