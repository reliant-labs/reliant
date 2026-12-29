// yours: scaffolded once, never touched again — forge will not overwrite this file

// Native auth uses the system browser and a device-only credential store.
// Local Forge handoff and the opt-in cloud OAuth preview never share tokens.
// The active credential defines the boundary for in-memory server data.
import {
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useRef,
  useState,
  type ReactNode,
} from "react";
import Constants from "expo-constants";
import * as WebBrowser from "expo-web-browser";
import { AppState, Platform } from "react-native";
import { fetch as expoFetch } from "expo/fetch";

import { queryClient } from "../query-client";
import { apiBaseUrl } from "../connect";
import { EventBusContext } from "../use-event";
import { openAuthSession } from "./browser";
import {
  CLOUD_API,
  CLOUD_ISSUER,
  CLOUD_PREVIEW,
  fetchCloudIdentity,
  revokeCloudSession,
  signInWithCloud,
  type CloudSession,
} from "./cloud";
import { HandoffError, fetchSessionIdentity, signInWithHandoff, signOutOfBroker } from "./handoff";
import {
  PERSON_MODE,
  personConfig,
  personIdentity,
  refreshPerson,
  revokePerson,
  signInPerson,
  type PersonSession,
  type PersonSignInMethod,
} from "./person";
import { newPkce, newState } from "./pkce";
import { checkReadiness, type Readiness } from "./readiness";
import { chooseRedirect } from "./redirect";
import { getIdentityEpoch, getSessionToken, setSessionToken } from "./session-token";
import {
  clearCloudSession,
  clearSession,
  loadCloudSession,
  loadSession,
  saveCloudSession,
  saveSession,
  loadPersonSession,
  savePersonSession,
  clearPersonSession,
} from "./session-store";
import { createSessionAuthProvider, isMockMode } from "./session-provider";
import { AuthContext, type AuthContextValue, type Identity } from "./use-auth";

// Dismisses the in-app browser sheet when the OS hands the redirect back
// (a no-op on native; it matters on web).
WebBrowser.maybeCompleteAuthSession();

// Statically addressed so Expo inlines them (a dynamic process.env[...] is not).
// forge:lint-disable-next-line forgeconv-frontend-process-env: Forge and Expo supply the native callback at bundle time; it must match the installed app's identity.
const EXPLICIT_REDIRECT = process.env.EXPO_PUBLIC_FORGE_HANDOFF_REDIRECT;
// forge:lint-disable-next-line forgeconv-frontend-process-env: A native universal link is fixed by the installed app's signed entitlement.
const UNIVERSAL_LINK = process.env.EXPO_PUBLIC_FORGE_UNIVERSAL_LINK;

const SIGNED_OUT: Identity = { authenticated: false };

export function AuthContextProvider({ children }: { children: ReactNode }) {
  const [identity, setIdentity] = useState<Identity>(SIGNED_OUT);
  const [isLoading, setIsLoading] = useState(true);
  const [readiness, setReadiness] = useState<Readiness | null>(null);
  const [mock] = useState(() => (isMockMode() ? createSessionAuthProvider() : null));
  const identityKey = useRef<string | undefined>(undefined);
  const cloudSession = useRef<CloudSession | null>(null);
  const personSession = useRef<PersonSession | null>(null);
  const personRefresh = useRef<Promise<void> | null>(null);
  const [cloudExpiry, setCloudExpiry] = useState<string>();
  const signingIn = useRef(false);
  const cloudAttempt = useRef(0);
  const cancelCloudAttempt = useCallback(() => {
    cloudAttempt.current++;
  }, []);
  const storageWrite = useRef<Promise<void>>(Promise.resolve());
  const writeCloudStorage = useCallback((write: () => Promise<void>) => {
    const pending = storageWrite.current.then(write);
    storageWrite.current = pending.catch(() => {});
    return pending;
  }, []);

  // The session moved to another account or organization: nothing cached for
  // the previous session may show. Also called when a session is dropped.
  const isolate = useCallback((next: Identity) => {
    const key = next.authenticated ? JSON.stringify([next.subject, next.orgId]) : undefined;
    if (identityKey.current !== key) queryClient.clear();
    identityKey.current = key;
    setIdentity(next);
  }, []);

  // Reset presentation and cache at the credential boundary, not after the
  // identity request: an unavailable server must not retain another account.
  const installSession = useCallback((token: string) => {
    if (token !== getSessionToken()) {
      queryClient.clear();
      identityKey.current = undefined;
      setIdentity(SIGNED_OUT);
    }
    setSessionToken(token);
  }, []);

  const drop = useCallback(async () => {
    setSessionToken(null);
    cloudSession.current = null;
    personSession.current = null;
    setReadiness(null);
    setCloudExpiry(undefined);
    isolate(SIGNED_OUT);
    if (PERSON_MODE) {
      try {
        const config = personConfig();
        await writeCloudStorage(async () => {
          if (!personSession.current) await clearPersonSession(apiBaseUrl, config.issuer);
        });
      } catch {
        /* Invalid configuration cannot have installed a session. */
      }
    } else if (CLOUD_PREVIEW) {
      await writeCloudStorage(async () => {
        if (!cloudSession.current) await clearCloudSession(apiBaseUrl, CLOUD_ISSUER);
      });
    } else await clearSession(apiBaseUrl);
  }, [isolate, writeCloudStorage]);

  const refresh = useCallback(async () => {
    if (mock) {
      const user = mock.getUser();
      isolate(
        user
          ? { authenticated: true, email: user.email, name: user.name, subject: user.id }
          : SIGNED_OUT,
      );
      setIsLoading(false);
      return;
    }
    if (PERSON_MODE) {
      if (!personRefresh.current)
        personRefresh.current = (async () => {
          const current = personSession.current;
          if (!current) return;
          const attempt = cloudAttempt.current;
          const config = personConfig();
          let session = current;
          if (session.expiresAt <= Date.now() + 60_000) {
            if (session.expiresAt <= Date.now()) {
              setSessionToken(null);
              isolate(SIGNED_OUT);
            }
            const next = await refreshPerson(config, session, expoFetch);
            if (attempt !== cloudAttempt.current || personSession.current !== current) return;
            if (next === null) {
              await drop();
              return;
            }
            if (!next) {
              if (session.expiresAt <= Date.now()) {
                setSessionToken(null);
                isolate(SIGNED_OUT);
              }
              setCloudExpiry(
                new Date(Math.max(Date.now() + 30_000, session.expiresAt)).toISOString(),
              );
              return;
            }
            // Refresh rotates the token: persist before exposing the replacement.
            try {
              await writeCloudStorage(async () => {
                if (attempt !== cloudAttempt.current) return;
                await savePersonSession(apiBaseUrl, config.issuer, next);
              });
            } catch {
              if (attempt === cloudAttempt.current) await drop();
              return;
            }
            if (attempt !== cloudAttempt.current || personSession.current !== current) return;
            session = next;
            personSession.current = next;
          }
          const who = await personIdentity(config, session, expoFetch);
          if (attempt !== cloudAttempt.current || personSession.current !== session) return;
          if (who === null) {
            await drop();
            return;
          }
          if (!who) {
            setSessionToken(null);
            isolate(SIGNED_OUT);
            setReadiness("unavailable");
          } else {
            const result = await checkReadiness(session.accessToken, expoFetch);
            if (attempt !== cloudAttempt.current || personSession.current !== session) return;
            if (result === "invalid") {
              await drop();
              return;
            }
            setReadiness(result);
            if (result === "ready") {
              installSession(session.accessToken);
              isolate(who);
            } else {
              setSessionToken(null);
              isolate(SIGNED_OUT);
            }
          }
          setCloudExpiry(new Date(session.expiresAt).toISOString());
        })().finally(() => {
          personRefresh.current = null;
        });
      try {
        await personRefresh.current;
      } finally {
        setIsLoading(false);
      }
      return;
    }
    if (CLOUD_PREVIEW) {
      const current = cloudSession.current;
      if (current) {
        const who = await fetchCloudIdentity(current, expoFetch);
        if (current !== cloudSession.current) {
          setIsLoading(false);
          return;
        }
        if (who === null) await drop();
        else if (who) {
          installSession(current.session);
          isolate(who);
        }
      }
      setIsLoading(false);
      return;
    }
    const token = getSessionToken();
    if (!token) {
      isolate(SIGNED_OUT);
      setIsLoading(false);
      return;
    }
    const epoch = getIdentityEpoch();
    const who = await fetchSessionIdentity(apiBaseUrl, token, fetch);
    // The account changed while the server was being asked: the answer is stale.
    if (epoch !== getIdentityEpoch()) return;
    if (who === null) {
      await drop();
    } else if (who) {
      isolate(who);
    }
    // undefined: the server could not be reached. The session may be fine, so
    // it is kept and the screen shows what it last knew.
    setIsLoading(false);
  }, [mock, isolate, drop, installSession, writeCloudStorage]);

  // Restore: for cloud, verify before exposing any bearer to API calls.
  useEffect(() => {
    let active = true;
    void (async () => {
      if (
        !mock &&
        PERSON_MODE &&
        Platform.OS !== "web" &&
        apiBaseUrl.replace(/\/+$/, "") === CLOUD_API
      ) {
        const attempt = cloudAttempt.current;
        try {
          const config = personConfig();
          const stored = await loadPersonSession(apiBaseUrl, config.issuer);
          if (!active || attempt !== cloudAttempt.current) return;
          personSession.current = stored;
        } catch {
          /* Misconfiguration stays signed out. */
        }
      } else if (
        !mock &&
        CLOUD_PREVIEW &&
        Platform.OS !== "web" &&
        apiBaseUrl.replace(/\/+$/, "") === CLOUD_API
      ) {
        const attempt = cloudAttempt.current;
        const stored = await loadCloudSession(apiBaseUrl, CLOUD_ISSUER);
        if (!active) return;
        if (attempt !== cloudAttempt.current) {
          setIsLoading(false);
          return;
        }
        cloudSession.current = stored;
        setCloudExpiry(stored?.expiresAt);
      } else if (!mock && !CLOUD_PREVIEW && !PERSON_MODE) {
        const stored = await loadSession(apiBaseUrl);
        if (!active) return;
        if (stored) installSession(stored.session);
      }
      await refresh();
    })();
    return () => {
      active = false;
      cancelCloudAttempt();
    };
  }, [mock, refresh, installSession, cancelCloudAttempt]);

  // The server remains authoritative; the local expiry also ends access
  // while offline or when returning from a suspended app.
  useEffect(() => {
    if (!cloudExpiry) return;
    const timer = setTimeout(
      () => void refresh(),
      Math.max(0, Date.parse(cloudExpiry) - Date.now()),
    );
    const foreground = AppState.addEventListener("change", (state) => {
      if (state === "active") void refresh();
    });
    return () => {
      clearTimeout(timer);
      foreground.remove();
    };
  }, [cloudExpiry, refresh]);

  const signIn = useCallback(async (method?: PersonSignInMethod) => {
    if (mock) {
      await refresh();
      return;
    }
    if (PERSON_MODE) {
      if (apiBaseUrl.replace(/\/+$/, "") !== CLOUD_API || Platform.OS === "web")
        throw new HandoffError(
          "invalid",
          "Person sign-in requires a native build configured for the production API.",
        );
      if (signingIn.current) throw new HandoffError("cancelled", "Sign-in is already in progress.");
      const config = personConfig();
      signingIn.current = true;
      const attempt = ++cloudAttempt.current;
      try {
        const session = await signInPerson(config, { fetch: expoFetch, openAuthSession, newPkce }, method);
        try {
          if (attempt !== cloudAttempt.current)
            throw new HandoffError("cancelled", "Sign-in was cancelled.");
          await writeCloudStorage(async () => {
            if (attempt !== cloudAttempt.current)
              throw new HandoffError("cancelled", "Sign-in was cancelled.");
            await savePersonSession(apiBaseUrl, config.issuer, session);
          });
          if (attempt !== cloudAttempt.current)
            throw new HandoffError("cancelled", "Sign-in was cancelled.");
          const previous = personSession.current;
          personSession.current = session;
          setCloudExpiry(new Date(session.expiresAt).toISOString());
          setSessionToken(null);
          isolate(SIGNED_OUT);
          if (personRefresh.current) await personRefresh.current;
          if (attempt !== cloudAttempt.current || personSession.current !== session) return;
          await refresh();
          if (previous) void revokePerson(config, previous, expoFetch);
        } catch (err) {
          void revokePerson(config, session, expoFetch);
          throw err;
        }
      } finally {
        signingIn.current = false;
      }
      return;
    }
    if (CLOUD_PREVIEW) {
      if (apiBaseUrl.replace(/\/+$/, "") !== CLOUD_API || Platform.OS === "web") {
        throw new HandoffError(
          "invalid",
          "Reliant Cloud sign-in requires a native build configured for the production API.",
        );
      }
      if (signingIn.current) throw new HandoffError("cancelled", "Sign-in is already in progress.");
      signingIn.current = true;
      try {
        const attempt = ++cloudAttempt.current;
        const checkAttempt = () => {
          if (attempt !== cloudAttempt.current)
            throw new HandoffError("cancelled", "Sign-in was cancelled.");
        };
        const result = await signInWithCloud({
          fetch: expoFetch,
          openAuthSession,
          newPkce,
          newState,
        });
        try {
          checkAttempt();
          const who = await fetchCloudIdentity(result, expoFetch);
          checkAttempt();
          if (who === undefined)
            throw new HandoffError(
              "unavailable",
              "Could not verify your Reliant session. Try again.",
            );
          if (!who) throw new HandoffError("invalid", "Sign-in could not be completed. Try again.");
          await writeCloudStorage(async () => {
            checkAttempt();
            await saveCloudSession(apiBaseUrl, CLOUD_ISSUER, result);
          });
          checkAttempt();
          const previous = cloudSession.current;
          cloudSession.current = result;
          setCloudExpiry(result.expiresAt);
          installSession(result.session);
          isolate(who);
          if (previous && previous.session !== result.session)
            void revokeCloudSession(previous.session, expoFetch);
        } catch (err) {
          void revokeCloudSession(result.session, expoFetch);
          throw err;
        }
      } finally {
        signingIn.current = false;
      }
      return;
    }
    const redirectUri = chooseRedirect({
      scheme: Array.isArray(Constants.expoConfig?.scheme)
        ? Constants.expoConfig?.scheme[0]
        : Constants.expoConfig?.scheme,
      explicit: EXPLICIT_REDIRECT || undefined,
      universalLink: UNIVERSAL_LINK || undefined,
      os: Platform.OS,
      osVersion: Platform.Version,
    });
    const result = await signInWithHandoff({
      apiUrl: apiBaseUrl,
      redirectUri,
      fetch,
      openAuthSession,
      newPkce,
      newState,
    });
    await saveSession(apiBaseUrl, { session: result.session, expiresAt: result.expiresAt });
    // A new session is a new account until the server says otherwise.
    installSession(result.session);
    await refresh();
  }, [mock, refresh, installSession, isolate, writeCloudStorage]);

  const logout = useCallback(async () => {
    if (mock) {
      await mock.logout();
      isolate(SIGNED_OUT);
      return;
    }
    if (PERSON_MODE) {
      cancelCloudAttempt();
      const session = personSession.current;
      const forget = drop();
      if (session) {
        try {
          void revokePerson(personConfig(), session, expoFetch);
        } catch {
          /* Forget locally. */
        }
      }
      await forget;
      return;
    }
    if (CLOUD_PREVIEW) {
      cancelCloudAttempt();
      const session = cloudSession.current;
      const forget = drop();
      if (session) void revokeCloudSession(session.session, expoFetch);
      await forget;
      return;
    }
    const token = getSessionToken();
    // The server ends this session and the browser session that approved it.
    // Whether or not it could be reached, this device forgets the session.
    if (token) await signOutOfBroker(apiBaseUrl, token, fetch);
    await drop();
  }, [mock, drop, isolate, cancelCloudAttempt]);

  // A session can end mid-use: the server revokes it, or it expires.
  const bus = useContext(EventBusContext);
  const expiryCheck = useRef<Promise<void> | null>(null);
  useEffect(() => {
    if (!bus) return;
    return bus.on("auth:expired", () => {
      expiryCheck.current ??= refresh().finally(() => {
        expiryCheck.current = null;
      });
    });
  }, [bus, refresh]);

  const value = useMemo<AuthContextValue>(
    () => ({
      identity,
      isAuthenticated: identity.authenticated,
      isLoading,
      readiness,
      refresh,
      signIn,
      logout,
    }),
    [identity, isLoading, readiness, refresh, signIn, logout],
  );
  return <AuthContext.Provider value={value}>{children}</AuthContext.Provider>;
}
