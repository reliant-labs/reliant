import { useEffect, useRef } from "react";
import { useAuthStore } from "@/store/authStore";
import { isForgeAuth } from "@/lib/auth/forge-api";
import { getAuthIdentity, useAuth } from "@/lib/auth/use-auth";
import { useGlobalDataStore } from "@/store/globalDataStore";
import { useApiKeySetupStore } from "@/store/apiKeySetupStore";
import { loadPrivacySettings } from "@/hooks/privacy-queries";
import { fetchProjects } from "@/hooks/project-queries";
import { logger } from "@/lib/logger";
import { supabase } from "@/lib/supabase";
import { getAuthTokenProvider } from "@/api/authProvider";
import { initTelemetry } from "@/lib/telemetry";
import { settingsSync } from "@/services/settingsSync";
import { isForgeShell } from "@/lib/shell";
import { fetchMyOrgs } from "@/services/controlPlane/orgs";

// NOTE: OAuth callback handling is done in authStore.initialize() to avoid duplicate listeners

/**
 * Poll `supabase.auth.getSession()` until it yields an access token.
 *
 * This exists because "the auth store has a user" and "an outbound RPC will
 * carry a bearer token" are two different facts, separated by a session write.
 * On Electron that write is an IPC round-trip (lib/supabase.ts -> auth:save),
 * so the gap is real and observable; `api/authProvider.ts` reads the session
 * per-request and returns null throughout it.
 *
 * Polling rather than subscribing to onAuthStateChange: the session is already
 * committed in the common case, so the first check usually returns immediately,
 * and a listener would need its own teardown for a wait this short.
 *
 * Returns null if no token appears within the budget. Callers treat that as
 * "try again later", never as a fatal error.
 *
 * forge sign-in (lib/auth/forge-api.ts) has nothing to wait for: the session
 * is the broker's HttpOnly cookie, which every request already carries, so
 * the credential is ready the moment the identity is.
 */
async function waitForCredential(timeoutMs = 10_000): Promise<boolean> {
  if (isForgeAuth()) return true;
  // API-key sign-in has no Supabase session. Use the same credential source
  // as outbound RPCs instead of waiting for a session that will never exist.
  const provider = getAuthTokenProvider();
  if (provider.isApiKey?.()) return !!(await provider.getToken());
  return (await waitForAccessToken(timeoutMs)) !== null;
}

async function waitForAccessToken(timeoutMs: number): Promise<string | null> {
  const startedAt = performance.now();
  let attempt = 0;

  for (;;) {
    const {
      data: { session: currentSession },
    } = await supabase.auth.getSession();

    const token = currentSession?.access_token ?? null;
    if (token) {
      if (attempt > 0) {
        logger.info("[AuthInitializer] Access token available after", {
          waitedMs: Math.round(performance.now() - startedAt),
          attempts: attempt,
        });
      }
      return token;
    }

    if (performance.now() - startedAt >= timeoutMs) return null;

    attempt += 1;
    await new Promise((resolve) => setTimeout(resolve, 50));
  }
}

interface AuthInitializerProps {
  children: React.ReactNode;
}

export function AuthInitializer({ children }: AuthInitializerProps) {
  const initialize = useAuthStore((state) => state.initialize);

  const { identity: user, loading, initialized } = useAuth();
  // Only a re-run trigger: a startup deferred for want of a token retries when
  // the session (the credential) lands, which the identity does not change for.
  const session = useAuthStore((state) => state.session);
  const prefetch = useGlobalDataStore((state) => state.prefetch);
  const checkApiKeys = useApiKeySetupStore((state) => state.checkApiKeys);
  const resetApiKeyCheck = useApiKeySetupStore((state) => state.reset);
  // The user id each one-shot startup ran for (null: not run). Keyed on the
  // id, not a boolean, so a direct A→B identity change (another host signing
  // in through the shared session cookie) resets and re-runs both for B
  // instead of leaving B on A's startup.
  const hasPrefetched = useRef<string | null>(null);
  const hasInitializedAuthenticatedStartup = useRef<string | null>(null);
  const userId = user?.id ?? null;
  // Whether a startup begun for `forUserId` still belongs to the page: once
  // another identity is installed its remaining steps would load and install
  // the previous user's state over the next one's, so they stop instead.
  const stillSignedInAs = (forUserId: string) =>
    getAuthIdentity()?.id === forUserId;

  useEffect(() => {
    void initialize();
  }, [initialize]);

  // The membership list, as soon as there is a session to ask with: every
  // org-scoped page waits for it, and the first reader mounts with the route
  // tree. That reader shares this request (one cache entry), errors included.
  const isPerson = user !== null && !user.isApiKey;
  useEffect(() => {
    if (!initialized || loading || !userId || !isPerson) return;
    void waitForCredential()
      .then((ready) => (ready && getAuthIdentity()?.id === userId ? fetchMyOrgs() : null))
      .catch(() => {});
  }, [initialized, loading, userId, isPerson]);

  // Reset state when the user logs out or another user replaces them
  useEffect(() => {
    if (hasPrefetched.current !== null && hasPrefetched.current !== userId) {
      logger.info("[AuthInitializer] User changed, resetting prefetch and API check state");
      hasPrefetched.current = null;
      resetApiKeyCheck();

      // The onboarding checklist is per-user, but it mirrors itself to
      // localStorage (`reliant.checklist.*`) so a reload can decide offline
      // whether the guide was already dismissed. That mirror is device-wide
      // and outlives the session, so without this reset the NEXT account to
      // sign in on this device inherits the previous user's progress.
      //
      // `welcomeShown` is the damaging one: apiKeySetupStore treats it as
      // "this user has been introduced to the product" and defers the
      // api-key-setup modal until it is true. Inherited, it reads as true
      // for a brand-new user, so the modal fires immediately — including
      // over `/onboarding`, whose z-40 overlay it outranks at z-50.
      void import("../store/onboardingChecklistStore").then(
        ({ useOnboardingChecklistStore }) => {
          useOnboardingChecklistStore.getState().reset();
        },
      ).catch((error) => {
        logger.warn("[AuthInitializer] Checklist reset failed:", error);
      });
    }

    if (
      hasInitializedAuthenticatedStartup.current !== null &&
      hasInitializedAuthenticatedStartup.current !== userId
    ) {
      logger.info("[AuthInitializer] User changed, clearing authenticated startup state");
      hasInitializedAuthenticatedStartup.current = null;
    }
  }, [userId, resetApiKeyCheck]);

  useEffect(() => {
    if (!initialized || loading || !user || hasInitializedAuthenticatedStartup.current === user.id) {
      return;
    }

    const startupUserId = user.id;
    hasInitializedAuthenticatedStartup.current = startupUserId;

    const initializeAuthenticatedStartup = async () => {
      // Wait for a token to actually exist before issuing authenticated RPCs.
      //
      // `user` being set is not the same as the session being committed. Under
      // Electron the session is persisted through an IPC round-trip
      // (lib/supabase.ts -> auth:save), so there is a window where the store
      // has a user but supabase.auth.getSession() still returns null. Every RPC
      // fired in that window goes out with NO Authorization header at all and
      // comes back "missing authorization token" — which then trips each
      // caller's retry ladder (settingsSync alone backs off 1s/2s/3s/3s/3s),
      // turning a sub-second gap into tens of seconds of visible stall.
      if (!(await waitForCredential())) {
        // Don't burn the one-shot guard on a failed attempt: a later session
        // commit should still be able to run startup.
        if (hasInitializedAuthenticatedStartup.current === startupUserId) {
          hasInitializedAuthenticatedStartup.current = null;
        }
        logger.warn(
          "[AuthInitializer] No access token available; deferring authenticated startup",
        );
        return;
      }

      logger.info("[AuthInitializer] Auth ready, initializing authenticated startup RPCs", {
        userId: user.id,
        email: user.email,
        hasSession: !!session,
      });

      // A prefetch, not awaited: the project list waits for the tab's org
      // (lib/orgScope), and nothing below depends on it. On both hosts: the
      // forge host mounts the one route tree, projects included (U6).
      void fetchProjects().catch((err: unknown) => {
        logger.warn("[AuthInitializer] fetchProjects failed (will retry in ModernApp):", err);
      });
      try {
        await Promise.all([loadPrivacySettings(), settingsSync.initialize()]);
        if (!stillSignedInAs(startupUserId)) return;

        logger.info("[AuthInitializer] Applying appearance settings to DOM...");
        settingsSync.applyAppearanceSettingsToDOM();
      } catch (error) {
        logger.warn("[AuthInitializer] Authenticated startup initialization failed:", error);
      }

      // After loadPrivacySettings(): telemetry only starts with crash-reporting
      // consent, so the loaded setting must be in the cache first.
      void initTelemetry();
    };

    void initializeAuthenticatedStartup();
  }, [initialized, loading, user, session]);

  // Prefetch global data ONCE after auth is ready
  // Using ref to prevent any possibility of double-prefetch
  // Not on the forge brand (lib/shell.ts), even though both hosts mount the
  // one shell (U6): this chain ends in checkApiKeys, which opens the API-key
  // setup modal for anyone with no provider key once the checklist's welcome
  // has been shown — and a forge signup with no machine has none, came to
  // deploy, and must not be met with a modal about LLM keys. The tour state is
  // the forge brand's own too (localStorage, bootForgeTour), not the settings
  // rows loaded here. Make the brands behave alike only once that modal waits
  // for a chat (the daemonless home's "Set up chats", U6 PR3).
  useEffect(() => {
    if (isForgeShell()) return;
    if (initialized && !loading && user && hasPrefetched.current !== user.id) {
      const prefetchUserId = user.id;
      hasPrefetched.current = prefetchUserId;
      logger.info("[AuthInitializer] Auth ready, triggering global data prefetch...", {
        userId: user.id,
        email: user.email,
        hasSession: !!session,
      });

      // Wait for the token itself rather than sleeping a fixed 500ms on
      // Electron and hoping the IPC session write has landed. That guess was
      // both too long (the session is usually ready immediately) and too short
      // (it wasn't, whenever the main process was busy), and losing the race
      // meant the entire prefetch fan-out went out unauthenticated.
      void (async () => {
        const ready = await waitForCredential();
        if (!stillSignedInAs(prefetchUserId)) return;
        logger.info("[AuthInitializer] Session check before prefetch:", {
          hasCredential: ready,
          hasAuthStoreSession: !!session,
          isElectron: !!window.electronAPI,
        });

        if (!ready) {
          logger.warn("[AuthInitializer] No access token available; skipping prefetch");
          if (hasPrefetched.current === prefetchUserId) hasPrefetched.current = null;
          return;
        }

        const start = performance.now();

        try {
          await prefetch();
          logger.info(
            "[AuthInitializer] Global data prefetch completed in",
            (performance.now() - start).toFixed(2),
            "ms"
          );
        } catch (error) {
          logger.warn("[AuthInitializer] Global data prefetch failed:", error);
          if (hasPrefetched.current === prefetchUserId) hasPrefetched.current = null;
        }

        if (!stillSignedInAs(prefetchUserId)) return;

        const waitForChecklist = async () => {
          const [{ useOnboardingChecklistStore }, { useTourStore }] = await Promise.all([
            import("../store/onboardingChecklistStore"),
            import("../store/tourStore"),
          ]);
          if (!stillSignedInAs(prefetchUserId)) return;
          // Await loadState() directly instead of firing it as `void` and then
          // polling `isInitialized` in a 100ms-tick loop. The previous pattern
          // wasted up to 5s of timers waiting for a promise we already had,
          // and added scheduler noise to the post-login critical path.
          await Promise.all([
            useOnboardingChecklistStore.getState().loadState().catch((error) => {
              logger.warn("[AuthInitializer] Checklist loadState failed:", error);
            }),
            useTourStore.getState().loadState().catch((error) => {
              logger.warn("[AuthInitializer] Tour loadState failed:", error);
            }),
          ]);
          if (!stillSignedInAs(prefetchUserId)) return;
          checkApiKeys().catch((error) => {
            logger.warn("[AuthInitializer] API key check failed:", error);
          });
        };
        void waitForChecklist();
      })();
    }
  }, [initialized, loading, user, session, prefetch, checkApiKeys]);

  return <>{children}</>;
}