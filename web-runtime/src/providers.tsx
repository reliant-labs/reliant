"use client";

// Part of @reliantlabs/forge-web-runtime — the web twin of forge/pkg.
//
// RuntimeShell is the provider set the app shell mounts INSIDE its existing
// providers (QueryClient + event bus + auth). It adds, in one place:
//
//   - SessionProvider     — the signed-in user derived from the JWT
//   - RuntimeErrorBoundary — a designed crash fallback (not a white screen)
//   - RuntimeToastHost     — the toast queue behind "toast:show" events
//                            (mutation errors, success toasts) that were
//                            previously emitted into the void, plus the
//                            "update available" toast when the backend
//                            reports a release this tab did not load
//                            (release.ts, the frontend's skew.reload =
//                            "prompt")
//
// Everything app-shaped arrives as a PROP: the auth state, the event
// subscription, the toast markup. The runtime never reaches into src/lib or
// src/components, so renaming or deleting those files can never break it.
//
// Keep the shell thin: compose here, don't grow app logic into it.
import { useCallback } from "react";

import { RuntimeErrorBoundary } from "./error-boundary.js";
import { onUpdateAvailable, type UpdateAvailable } from "./release.js";
import { SessionProvider } from "./session.js";
import { RuntimeToastHost } from "./toast-host.js";

import type {
  RuntimeToastHostProps,
  RuntimeToastPayload,
  RuntimeToastSink,
} from "./toast-host.js";
import type { SessionAuth } from "./session.js";
import type { ErrorInfo, ReactElement, ReactNode } from "react";

export interface RuntimeShellProps {
  children: ReactNode;
  /**
   * Current auth state — pass your own `useAuth()` value. The runtime derives
   * the session from it rather than importing your auth module.
   */
  auth: SessionAuth;
  /**
   * Toast wiring: how to subscribe to your event bus and how to render your
   * toast component. Omit it and no toast host is mounted.
   */
  toast?: RuntimeToastHostProps;
  /** Forwarded to the top-level error boundary (wire to telemetry). */
  onError?: (error: Error, info: ErrorInfo) => void;
  /**
   * The toast shown when the backend runs a release this tab did not load,
   * or `false` for none. Default: updateAvailableToast. Needs `toast`.
   */
  updateToast?: false | ((update: UpdateAvailable) => RuntimeToastPayload);
}

function reloadPage(): void {
  (globalThis as { location?: { reload?: () => void } }).location?.reload?.();
}

/**
 * The default update-available toast: what happened and what to do, in the
 * message itself (a toast component that renders no action still says it),
 * and a Reload action. It never reloads on its own: whatever the user typed
 * stays until they choose to.
 */
export function updateAvailableToast(
  update: UpdateAvailable,
): RuntimeToastPayload {
  return {
    message:
      update.reason === "client_outdated"
        ? "This page is out of date and the server no longer accepts it. Reload the page to update."
        : "A new version of this app is available. Reload the page to update.",
    variant: update.reason === "client_outdated" ? "warning" : "info",
    action: { label: "Reload", onClick: reloadPage },
  };
}

export function RuntimeShell({
  children,
  auth,
  toast,
  onError,
  updateToast = updateAvailableToast,
}: RuntimeShellProps): ReactElement {
  const appSubscribe = toast?.subscribe;
  // The app's own event source, plus the runtime's update announcements.
  const subscribe = useCallback(
    (sink: RuntimeToastSink) => {
      const offApp = appSubscribe ? appSubscribe(sink) : () => {};
      const offUpdate = updateToast
        ? onUpdateAvailable((update) => sink.onShow(updateToast(update)))
        : () => {};
      return () => {
        offApp();
        offUpdate();
      };
    },
    [appSubscribe, updateToast],
  );
  return (
    <SessionProvider auth={auth}>
      <RuntimeErrorBoundary onError={onError}>{children}</RuntimeErrorBoundary>
      {toast ? (
        <RuntimeToastHost subscribe={subscribe} render={toast.render} />
      ) : null}
    </SessionProvider>
  );
}
