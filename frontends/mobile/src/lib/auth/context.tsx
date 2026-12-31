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
import { onlineManager } from "@tanstack/react-query";
import Constants from "expo-constants";
import * as WebBrowser from "expo-web-browser";
import { AppState, Platform } from "react-native";
import { fetch as expoFetch } from "expo/fetch";

import { queryClient } from "../query-client";
import { emitAuthRecovered } from "../events";
import { apiBaseUrl } from "../connect";
import { EventBusContext } from "../use-event";
import { appleCredential } from "./apple";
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
import {
  getIdentityEpoch,
  getSessionToken,
  rotateSessionToken,
  setSessionToken,
} from "./session-token";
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
const PERSON_REFRESH_LEAD_MS = 60_000;

export function AuthContextProvider({ children }: { children: ReactNode }) {
  const [identity, setIdentity] = useState<Identity>(SIGNED_OUT);
  const [isLoading, setIsLoading] = useState(true);
  const [readiness, setReadiness] = useState<Readiness | null>(null);
  const [mock] = useState(() => (isMockMode() ? createSessionAuthProvider() : null));
  const identityKey = useRef<string | undefined>(undefined);
  const cloudSession = useRef<CloudSession | null>(null);
  const personSession = useRef<PersonSession | null>(null);
  const restorePersonPending = useRef(true);
  const personRefresh = useRef<{ attempt: number; promise: Promise<void> } | null>(null);
  // Only a server-verified subject can retain an admitted workspace in memory.
  const admittedPerson = useRef<string | undefined>(undefined);
  const pendingPersonSave = useRef<PersonSession | null>(null);
  const personFailures = useRef(0);
  const personBackoffUntil = useRef(0);
  const [personRetryAt, setPersonRetryAt] = useState<number>();
  const [cloudExpiry, setCloudExpiry] = useState<string>();
  const resetPersonRetry = useCallback(() => {
    personFailures.current = 0;
    personBackoffUntil.current = 0;
    setPersonRetryAt(undefined);
  }, []);
  const retryPerson = useCallback(() => {
    const delay = Math.min(30_000, 1000 * 2 ** Math.min(personFailures.current++, 5));
    personBackoffUntil.current = Date.now() + delay;
    setPersonRetryAt(personBackoffUntil.current);
    if (!admittedPerson.current) setReadiness("unavailable");
  }, []);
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
    restorePersonPending.current = false;
    pendingPersonSave.current = null;
    admittedPerson.current = undefined;
    resetPersonRetry();
    setReadiness(null);
    setIsLoading(false);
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
  }, [isolate, resetPersonRetry, writeCloudStorage]);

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
      const attempt = cloudAttempt.current;
      if (personRefresh.current?.attempt !== attempt) {
        const promise = (async () => {
          if (Platform.OS === "web" || apiBaseUrl.replace(/\/+$/, "") !== CLOUD_API) return;
          let config;
          try {
            config = personConfig();
          } catch {
            return; // A bad build configuration cannot restore a person session.
          }
          if (restorePersonPending.current) {
            const stored = await loadPersonSession(apiBaseUrl, config.issuer);
            if (attempt !== cloudAttempt.current || !restorePersonPending.current) return;
            if (stored === undefined) {
              retryPerson();
              return;
            }
            restorePersonPending.current = false;
            personSession.current = stored;
            if (!stored) {
              resetPersonRetry();
              setReadiness(null);
            }
          }
          const current = personSession.current;
          if (!current) return;
          let session = current;
          const pending = pendingPersonSave.current;
          if (pending || session.expiresAt <= Date.now() + PERSON_REFRESH_LEAD_MS) {
            const next = pending ?? (await refreshPerson(config, session, expoFetch));
            if (attempt !== cloudAttempt.current || personSession.current !== current) return;
            if (next === null) {
              await drop();
              return;
            }
            if (!next) {
              retryPerson();
              return;
            }
            // A device lock may block Keychain writes. Keep the rotated token
            // pending, but don't publish it or reuse the old refresh token.
            pendingPersonSave.current = next;
            try {
              await writeCloudStorage(async () => {
                if (attempt !== cloudAttempt.current || personSession.current !== current) return;
                await savePersonSession(apiBaseUrl, config.issuer, next);
              });
            } catch {
              if (attempt === cloudAttempt.current && personSession.current === current)
                retryPerson();
              return;
            }
            if (attempt !== cloudAttempt.current || personSession.current !== current) return;
            pendingPersonSave.current = null;
            session = next;
            personSession.current = next;
          }
          const who = await personIdentity(config, session, expoFetch);
          const isCurrent = () =>
            attempt === cloudAttempt.current && personSession.current === session;
          if (!isCurrent()) return;
          if (session.expiresAt <= Date.now()) {
            retryPerson();
            return;
          }
          if (
            who === null ||
            (who && admittedPerson.current && who.subject !== admittedPerson.current)
          ) {
            await drop();
            return;
          }
          if (!who) {
            retryPerson();
            return;
          }
          const result = await checkReadiness(session.accessToken, expoFetch);
          if (!isCurrent()) return;
          if (result === "invalid") {
            if (session.expiresAt <= Date.now()) retryPerson();
            else await drop();
            return;
          }
          if (session.expiresAt <= Date.now() || result === "unavailable") {
            retryPerson();
            return;
          }
          const recovered = personFailures.current > 0 || !getSessionToken();
          personFailures.current = 0;
          personBackoffUntil.current = 0;
          setPersonRetryAt(Math.max(Date.now() + 1000, session.expiresAt - PERSON_REFRESH_LEAD_MS));
          setReadiness(result);
          if (result === "ready") {
            if (admittedPerson.current === who.subject) {
              rotateSessionToken(session.accessToken, session.expiresAt);
              // Recover active reads kicked off before credentials were usable;
              // never replay writes or discard cached conversation data.
              if (recovered) {
                void queryClient.invalidateQueries();
                emitAuthRecovered();
              }
            } else {
              setSessionToken(session.accessToken, session.expiresAt);
            }
            admittedPerson.current = who.subject;
            isolate(who);
          } else {
            admittedPerson.current = undefined;
            setSessionToken(null);
            isolate(SIGNED_OUT);
          }
        })().finally(() => {
          if (personRefresh.current?.promise === promise) personRefresh.current = null;
        });
        personRefresh.current = { attempt, promise };
      }
      try {
        await personRefresh.current.promise;
      } finally {
        if (attempt === cloudAttempt.current) setIsLoading(false);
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
  }, [mock, isolate, drop, installSession, resetPersonRetry, retryPerson, writeCloudStorage]);

  // Restore: for cloud, verify before exposing any bearer to API calls.
  useEffect(() => {
    let active = true;
    void (async () => {
      if (
        !mock &&
        !PERSON_MODE &&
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

  // The first-party workspace survives temporary failures; retry with backoff
  // while active, and immediately on foreground or connectivity recovery.
  useEffect(() => {
    if (mock || !PERSON_MODE) return;
    let timer: ReturnType<typeof setTimeout> | undefined;
    const disarm = () => clearTimeout(timer);
    const arm = () => {
      disarm();
      if (
        personRetryAt === undefined ||
        AppState.currentState === "background" ||
        AppState.currentState === "inactive" ||
        !onlineManager.isOnline()
      )
        return;
      timer = setTimeout(() => void refresh(), Math.max(0, personRetryAt - Date.now()));
    };
    const foreground = AppState.addEventListener("change", (state) => {
      if (state === "active") {
        if (onlineManager.isOnline()) void refresh();
      } else disarm();
    });
    const connectivity = onlineManager.subscribe((online) => {
      if (!online) disarm();
      else if (AppState.currentState !== "background" && AppState.currentState !== "inactive")
        void refresh();
    });
    arm();
    return () => {
      disarm();
      foreground.remove();
      connectivity();
    };
  }, [mock, personRetryAt, refresh]);

  // Keep the read-only preview's existing expiry and foreground behavior.
  useEffect(() => {
    if (PERSON_MODE || !cloudExpiry) return;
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

  const signIn = useCallback(
    async (method?: PersonSignInMethod) => {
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
        if (signingIn.current)
          throw new HandoffError("cancelled", "Sign-in is already in progress.");
        const config = personConfig();
        signingIn.current = true;
        const attempt = ++cloudAttempt.current;
        try {
          const session = await signInPerson(
            config,
            {
              fetch: expoFetch,
              openAuthSession,
              newPkce,
              appleCredential: Platform.OS === "ios" ? appleCredential : undefined,
            },
            method,
          );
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
            restorePersonPending.current = false;
            pendingPersonSave.current = null;
            admittedPerson.current = undefined;
            resetPersonRetry();
            setReadiness(null);
            setSessionToken(null);
            isolate(SIGNED_OUT);
            // Do not join a read that started while the browser was open.
            personRefresh.current = null;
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
        if (signingIn.current)
          throw new HandoffError("cancelled", "Sign-in is already in progress.");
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
            if (!who)
              throw new HandoffError("invalid", "Sign-in could not be completed. Try again.");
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
    },
    [mock, refresh, installSession, isolate, resetPersonRetry, writeCloudStorage],
  );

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
      // A stream may retry an unauthenticated request while the network or
      // Keychain recovers. Those errors must not defeat the refresh backoff.
      if (
        PERSON_MODE &&
        (Date.now() < personBackoffUntil.current ||
          !onlineManager.isOnline() ||
          AppState.currentState === "background" ||
          AppState.currentState === "inactive")
      )
        return;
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
