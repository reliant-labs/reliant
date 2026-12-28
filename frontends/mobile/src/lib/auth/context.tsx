// yours: scaffolded once, never touched again — forge will not overwrite this file

//
// The app's session. A native app cannot use the browsers' HttpOnly cookie, so
// it signs in through the login broker's handoff (./handoff) and holds the
// resulting opaque `fs_…` bearer session in secure storage (./session-store).
// The transport attaches it to every request (src/lib/connect.ts); the server
// keeps it renewed, so there is nothing to refresh here.
//
//   - signed out → signIn() opens the system browser on the broker's sign-in
//     and consent pages; logout() ends the session on the server AND the
//     browser session that approved it, then wipes this device's copy.
//   - the session is per API origin and per account: another account, or a
//     session the server ended, clears every cached query so nothing of the
//     last account is shown to the next.
//   - a request the server refuses as Unauthenticated emits `auth:expired`
//     (src/lib/connect.ts); the identity is re-asked, and a session the
//     server no longer knows is dropped.
//
// With EXPO_PUBLIC_MOCK_API=true the mock session of ./session-provider answers
// instead and no server is asked.
import { useCallback, useContext, useEffect, useMemo, useRef, useState, type ReactNode } from "react";
import Constants from "expo-constants";
import * as WebBrowser from "expo-web-browser";
import { Platform } from "react-native";

import { queryClient } from "../query-client";
import { apiBaseUrl } from "../connect";
import { EventBusContext } from "../use-event";
import { openAuthSession } from "./browser";
import { fetchSessionIdentity, signInWithHandoff, signOutOfBroker } from "./handoff";
import { newPkce, newState } from "./pkce";
import { chooseRedirect } from "./redirect";
import { getIdentityEpoch, getSessionToken, setSessionToken } from "./session-token";
import { clearSession, loadSession, saveSession } from "./session-store";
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
  const [mock] = useState(() => (isMockMode() ? createSessionAuthProvider() : null));
  const subject = useRef<string | undefined>(undefined);

  // The session moved to another account (or none): nothing cached for the
  // last one may show. Also called when a session is dropped.
  const isolate = useCallback((next: Identity) => {
    if (subject.current !== next.subject) {
      queryClient.clear();
    }
    subject.current = next.subject;
    setIdentity(next);
  }, []);

  // Reset presentation and cache at the credential boundary, not after the
  // identity request: an unavailable server must not retain another account.
  const installSession = useCallback((token: string) => {
    if (token !== getSessionToken()) {
      queryClient.clear();
      subject.current = undefined;
      setIdentity(SIGNED_OUT);
    }
    setSessionToken(token);
  }, []);

  const drop = useCallback(async () => {
    setSessionToken(null);
    await clearSession(apiBaseUrl);
    isolate(SIGNED_OUT);
  }, [isolate]);

  const refresh = useCallback(async () => {
    if (mock) {
      const user = mock.getUser();
      isolate(user ? { authenticated: true, email: user.email, name: user.name, subject: user.id } : SIGNED_OUT);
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
  }, [mock, isolate, drop]);

  // Restore: the stored session, then ask who it is.
  useEffect(() => {
    void (async () => {
      if (!mock) {
        const stored = await loadSession(apiBaseUrl);
        if (stored) installSession(stored.session);
      }
      await refresh();
    })();
  }, [mock, refresh, installSession]);

  const signIn = useCallback(async () => {
    if (mock) {
      await refresh();
      return;
    }
    const redirectUri = chooseRedirect({
      scheme: Array.isArray(Constants.expoConfig?.scheme) ? Constants.expoConfig?.scheme[0] : Constants.expoConfig?.scheme,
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
  }, [mock, refresh, installSession]);

  const logout = useCallback(async () => {
    if (mock) {
      await mock.logout();
      isolate(SIGNED_OUT);
      return;
    }
    const token = getSessionToken();
    // The server ends this session and the browser session that approved it.
    // Whether or not it could be reached, this device forgets the session.
    if (token) await signOutOfBroker(apiBaseUrl, token, fetch);
    await drop();
  }, [mock, drop, isolate]);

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
    () => ({ identity, isAuthenticated: identity.authenticated, isLoading, refresh, signIn, logout }),
    [identity, isLoading, refresh, signIn, logout],
  );
  return <AuthContext.Provider value={value}>{children}</AuthContext.Provider>;
}
