import { lazy, Suspense } from "react";
import { QueryClientProvider } from "@tanstack/react-query";
import { RouterProvider, type AnyRouter } from "@tanstack/react-router";
import { queryClient } from "../lib/query-client";
import { applyDemoLayerToRouter } from "../lib/demoLayer";
import { importWithRetry, isChunkFailure, staleChunkModule } from "../lib/lazyRoute";
import { prefetchMonacoAfterFirstPage } from "../lib/monacoPrefetch";
import ErrorBoundary from "./ErrorBoundary";
import { AuthInitializer } from "./AuthInitializer";
import { LoadingSpinner } from "./Layout/LoadingSpinner";
import { useThemeInitialization } from "../hooks/useThemeInitialization";
import { useSettingsHydration } from "../hooks/useSettingsHydration";
import { AuthStoreSession } from "../lib/auth/authStoreSession";
import { EventBusProvider } from "../lib/event-context";

// The route tree: the app's one tree (routes.tsx) on every host — the forge
// host is a brand of it, decided inside routes.tsx, and the public demo is
// this build in fixture mode under the demo layer (lib/demoLayer.ts). Its own
// chunk, imported when this module evaluates — during boot, beside the config
// wait — so it is not a waterfall behind the first render. When it cannot load,
// a screen that reloads the page once takes the app's place (lib/lazyRoute.tsx).
const routerModule: Promise<{ router: AnyRouter } | { failed: Error }> = importWithRetry(() => import("../routes")).catch(
  (error: unknown) => {
    if (!isChunkFailure(error)) throw error;
    return { failed: error };
  },
);

const ShellRouter = lazy(async () => {
  const loaded = await routerModule;
  if ("failed" in loaded) return { default: staleChunkModule(loaded.failed, "default").default };
  const { router } = loaded;
  // The public demo's layer (lib/demoLayer.ts) replaces the account routes'
  // pages; it is installed by now (main.tsx renders after the boot).
  applyDemoLayerToRouter(router);
  // The editor's chunk, once this page is up (never beside its own chunks).
  prefetchMonacoAfterFirstPage(router);
  return {
    default: function ShellRouterProvider() {
      return <RouterProvider router={router} />;
    },
  };
});

export function App() {
  // Initialize theme from database
  useThemeInitialization();
  
  // Hydrate Zustand stores from database
  useSettingsHydration();

  return (
    <EventBusProvider>
      <QueryClientProvider client={queryClient}>
        <ErrorBoundary>
          <AuthStoreSession>
            <AuthInitializer>
              <Suspense fallback={<LoadingSpinner />}>
                <ShellRouter />
              </Suspense>
            </AuthInitializer>
          </AuthStoreSession>
        </ErrorBoundary>
      </QueryClientProvider>
    </EventBusProvider>
  );
}
