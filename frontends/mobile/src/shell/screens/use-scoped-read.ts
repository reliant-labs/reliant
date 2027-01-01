import { useCallback, useEffect, useLayoutEffect, useRef, useState } from "react";
import { AppState } from "react-native";
import { getIdentityEpoch } from "../../lib/auth/session-token";
import { ControlPlaneReadError } from "../../lib/control-plane-read";

export type ScopedRead<T> = {
  data?: T;
  /** Set when the last attempt failed; `data` is then the last known result. */
  error?: ControlPlaneReadError["kind"];
  loading: boolean;
  checkedAt?: Date;
  refresh: () => void;
};

// A result this old is read again when its screen is next shown.
const STALE_MS = 60_000;

/**
 * One console read for the scope its owner is keyed by. It runs when the screen
 * is first shown, again when shown with a stale result, and on refresh: never
 * on a timer, and never while hidden.
 */
export function useScopedRead<T>(
  shown: boolean,
  read: (signal: AbortSignal) => Promise<T>,
): ScopedRead<T> {
  const [state, setState] = useState<Omit<ScopedRead<T>, "refresh">>({ loading: true });
  const [request, setRequest] = useState(0);
  const latest = useRef(read);
  useLayoutEffect(() => {
    latest.current = read;
  });
  const succeededAt = useRef(0);
  const refresh = useCallback(() => setRequest((n) => n + 1), []);

  useEffect(() => {
    if (!shown) return;
    const readIfStale = () => {
      if (Date.now() - succeededAt.current > STALE_MS) refresh();
    };
    readIfStale();
    const listener = AppState.addEventListener("change", (next) => {
      if (next === "active") readIfStale();
    });
    return () => listener.remove();
  }, [shown, refresh]);

  useEffect(() => {
    if (request === 0) return;
    const controller = new AbortController();
    const epoch = getIdentityEpoch();
    const current = () => !controller.signal.aborted && getIdentityEpoch() === epoch;
    // eslint-disable-next-line react-hooks/set-state-in-effect
    setState((previous) => ({ ...previous, loading: true }));
    void latest
      .current(controller.signal)
      .then((data) => {
        if (!current()) return;
        succeededAt.current = Date.now();
        setState({ data, loading: false, checkedAt: new Date() });
      })
      .catch((err: unknown) => {
        if (!current()) return;
        const error = err instanceof ControlPlaneReadError ? err.kind : "unavailable";
        succeededAt.current = 0;
        // Only a transport failure may leave earlier rows up: a refusal must not.
        setState((previous) => ({
          data: error === "unavailable" ? previous.data : undefined,
          checkedAt: error === "unavailable" ? previous.checkedAt : undefined,
          error,
          loading: false,
        }));
      });
    return () => controller.abort();
  }, [request]);

  return { ...state, refresh };
}
