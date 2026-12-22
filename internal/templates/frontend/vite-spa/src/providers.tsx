import { RuntimeShell } from "@reliantlabs/forge-web-runtime";
import { QueryClientProvider } from "@tanstack/react-query";
import { RouterProvider } from "@tanstack/react-router";
import { useCallback, useMemo } from "react";

import ToastNotification from "@/components/ui/toast_notification";
import { AuthContextProvider } from "@/lib/auth/context";
import { useAuth } from "@/lib/auth/use-auth";
import { EventBusProvider } from "@/lib/event-context";
import { queryClient } from "@/lib/query-client";
import { useEventBus } from "@/lib/use-event";

import { router } from "./routes";

import type { ToastEvent } from "@/lib/events";
import type { RuntimeToastHostProps, RuntimeToastSink } from "@reliantlabs/forge-web-runtime";
import type { ReactNode } from "react";

// The app's provider stack, mounted by main.tsx. It is a module of its own
// because main.tsx is the entry point: a component defined there has no
// export, so React Fast Refresh cannot hot-swap it and an edit reloads the
// whole page (eslint-plugin-react-refresh's only-export-components).
//
// There is no auth-token bridge here, and that is the design rather than an
// omission. Sign-in is native: the browser POSTs credentials to this app's
// own API, the server runs the OIDC flow, and the session comes back as an
// HttpOnly cookie. Nothing in this bundle can read that cookie — which is
// the point, since a token no script can reach is a token an XSS cannot
// steal — and nothing has to, because the browser attaches it to requests
// automatically. A component that fetched a token to hand to the transport
// would have nothing to fetch.
export function Providers() {
  const isDev = import.meta.env.DEV;
  return (
    <QueryClientProvider client={queryClient}>
      <EventBusProvider devMode={isDev}>
        <AuthContextProvider>
          <RuntimeLayer>
            <RouterProvider router={router} />
          </RuntimeLayer>
        </AuthContextProvider>
      </EventBusProvider>
    </QueryClientProvider>
  );
}

/**
 * Mounts the forge frontend runtime shell (`RuntimeShell`): the session
 * context, a top-level error boundary with a designed fallback, and the toast
 * host that renders the `toast:show` events the mutation-error chokepoint
 * emits — and the runtime's "update available" toast, with its Reload button,
 * when the backend runs a release this tab did not load.
 *
 * It feeds the runtime the three app-owned things it deliberately does not
 * import: the auth state, the event subscription, and the toast markup. The
 * runtime is a dependency, this file is yours, so restyling the toast or
 * swapping the auth provider is a local edit that can never be stomped.
 */
function RuntimeLayer({ children }: { children: ReactNode }) {
  const auth = useAuth();
  const { identity } = auth;

  // The runtime wants a user object and a token getter. Identity comes from
  // the server; the token is deliberately unreachable (HttpOnly) and nothing
  // needs it — the session cookie is attached to requests automatically.
  const runtimeAuth = useMemo(
    () => ({
      ...auth,
      user: identity.authenticated
        ? { id: identity.subject ?? "", email: identity.email, name: identity.name }
        : null,
      getToken: async () => null,
    }),
    [auth, identity],
  );
  const bus = useEventBus();

  const subscribe = useCallback(
    (sink: RuntimeToastSink) => {
      const offShow = bus.on("toast:show", (payload: ToastEvent) => sink.onShow(payload));
      const offDismiss = bus.on("toast:dismiss", (payload: { id?: string }) =>
        sink.onDismiss(payload?.id),
      );
      return () => {
        offShow();
        offDismiss();
      };
    },
    [bus],
  );

  const render = useCallback<RuntimeToastHostProps["render"]>(
    ({ toasts, onDismiss }) => <ToastNotification toasts={toasts} onDismiss={onDismiss} />,
    [],
  );

  const toast = useMemo<RuntimeToastHostProps>(() => ({ subscribe, render }), [subscribe, render]);

  return (
    <RuntimeShell auth={runtimeAuth} toast={toast}>
      {children}
    </RuntimeShell>
  );
}
