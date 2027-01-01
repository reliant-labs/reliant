/**
 * Scheduling for one-shot daemon actions. Platforms own error classification,
 * sleeping and cancellation: only retry errors known not to have run the action.
 */
export const DAEMON_ACTION_RETRY_MS = 120_000;

export interface RetryDaemonActionOptions<T> {
  action: () => Promise<T>;
  isRetryable: (error: unknown) => boolean;
  wait: () => Promise<void>;
  onWaiting?: () => void;
  onResolved?: () => void;
  timeoutMs?: number;
}

export async function retryDaemonAction<T>({
  action, isRetryable, wait, onWaiting, onResolved,
  timeoutMs = DAEMON_ACTION_RETRY_MS,
}: RetryDaemonActionOptions<T>): Promise<T> {
  const startedAt = Date.now();
  let deferred = false;
  for (;;) {
    try {
      const result = await action();
      if (deferred) onResolved?.();
      return result;
    } catch (error) {
      if (!isRetryable(error)) throw error;
      if (Date.now() - startedAt >= timeoutMs) throw error;
      if (!deferred) {
        deferred = true;
        onWaiting?.();
      }
      await wait();
    }
  }
}

/** The initial wake must be positively identified by the platform adapter. */
export async function retryDaemonActionAcrossWake<T>(
  action: () => Promise<T>,
  options: Omit<RetryDaemonActionOptions<T>, "action" | "onWaiting" | "onResolved"> & {
    wakingDaemonId: (error: unknown) => string | null;
    onWaking?: (daemonId: string) => void;
  },
): Promise<T> {
  try {
    return await action();
  } catch (error) {
    const daemonId = options.wakingDaemonId(error);
    if (!daemonId) throw error;
    options.onWaking?.(daemonId);
    await options.wait();
    return retryDaemonAction({ ...options, action });
  }
}
