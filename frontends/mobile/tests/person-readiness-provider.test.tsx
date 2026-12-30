import { afterEach, beforeEach, expect, it, jest } from "@jest/globals";
import { act, create } from "react-test-renderer";
import { fetch as expoFetch } from "expo/fetch";
import { onlineManager } from "@tanstack/react-query";
import { AuthContextProvider } from "../src/lib/auth/context";
import { useAuth, type AuthContextValue } from "../src/lib/auth/use-auth";
import { getIdentityEpoch, getSessionToken, setSessionToken } from "../src/lib/auth/session-token";
import { queryClient } from "../src/lib/query-client";
import type { PersonSession } from "../src/lib/auth/person";

jest.mock("../src/lib/connect", () => ({ apiBaseUrl: "https://api.reliantapi.com" }));
jest.mock("../src/lib/use-event", () => ({
  // eslint-disable-next-line @typescript-eslint/no-require-imports -- mock factories cannot reference imports
  EventBusContext: require("react").createContext(null),
}));
jest.mock("../src/lib/auth/session-provider", () => ({ isMockMode: () => false }));
let mockSession: PersonSession;
const mockReadiness = jest.fn<() => Promise<string>>();
const mockRefreshPerson = jest.fn<(...args: unknown[]) => Promise<PersonSession | null | undefined>>();
const mockSignInPerson = jest.fn<() => Promise<PersonSession>>();
const mockLoadPersonSession = jest.fn<() => Promise<PersonSession | null | undefined>>();
const mockSavePersonSession = jest.fn<() => Promise<void>>();
const mockPersonIdentity = jest.fn<() => Promise<{ authenticated: true; subject: string } | null | undefined>>();
jest.mock("../src/lib/auth/readiness", () => ({ checkReadiness: () => mockReadiness() }));
jest.mock("../src/lib/auth/person", () => ({
  PERSON_MODE: true,
  personConfig: () => ({ issuer: "https://issuer.test", key: "key" }),
  personIdentity: (...args: unknown[]) => mockPersonIdentity(...args as []),
  refreshPerson: (...args: unknown[]) => mockRefreshPerson(...args as []),
  revokePerson: jest.fn(),
  signInPerson: (...args: unknown[]) => mockSignInPerson(...args as []),
}));
jest.mock("../src/lib/auth/session-store", () => ({
  loadPersonSession: () => mockLoadPersonSession(),
  clearPersonSession: async () => {}, savePersonSession: () => mockSavePersonSession(),
}));

let auth: AuthContextValue;
let tree: ReturnType<typeof create> | undefined;
function Probe() {
  // The probe captures provider state for assertions, not for rendering.
  // eslint-disable-next-line react-hooks/globals
  auth = useAuth();
  return null;
}
async function mount() {
  await act(async () => { tree = create(<AuthContextProvider><Probe /></AuthContextProvider>); });
}
async function advance(ms: number) {
  await act(async () => { await jest.advanceTimersByTimeAsync(ms); });
}
const cacheKey = ["person-data"];

beforeEach(() => {
  jest.useFakeTimers();
  setSessionToken(null);
  queryClient.clear();
  mockSession = { accessToken: "person-token", refreshToken: "refresh", expiresAt: Date.now() + 3600000 };
  mockReadiness.mockReset();
  mockRefreshPerson.mockReset();
  mockSignInPerson.mockReset();
  mockLoadPersonSession.mockReset().mockResolvedValue(mockSession);
  mockSavePersonSession.mockReset().mockResolvedValue(undefined);
  mockPersonIdentity.mockReset().mockResolvedValue({ authenticated: true, subject: "person" });
  onlineManager.setOnline(true);
  queryClient.setQueryDefaults(cacheKey, { gcTime: Infinity });
});
afterEach(() => {
  if (tree) act(() => tree?.unmount());
  tree = undefined;
  queryClient.clear();
  setSessionToken(null);
  jest.useRealTimers();
});

it("keeps the initial bearer private while unavailable and retries automatically after one second", async () => {
  mockReadiness.mockResolvedValueOnce("unavailable").mockResolvedValueOnce("ready");
  await mount();
  expect(auth.readiness).toBe("unavailable");
  expect(auth.isAuthenticated).toBe(false);
  expect(getSessionToken()).toBeNull();
  await advance(999);
  expect(mockReadiness).toHaveBeenCalledTimes(1);
  expect(getSessionToken()).toBeNull();
  await advance(1);
  expect(mockReadiness).toHaveBeenCalledTimes(2);
  expect(auth.isAuthenticated).toBe(true);
  expect(getSessionToken()).toBe("person-token");
});

it("keeps an admitted person, bearer, cache and epoch during readiness outage and recovers automatically", async () => {
  mockReadiness.mockResolvedValueOnce("ready").mockResolvedValueOnce("unavailable").mockResolvedValueOnce("ready");
  await mount();
  queryClient.setQueryData(cacheKey, "cached");
  const identity = auth.identity;
  const epoch = getIdentityEpoch();
  await act(async () => { await auth.refresh(); });
  expect(auth.isAuthenticated).toBe(true);
  expect(auth.identity).toEqual(identity);
  expect(getSessionToken()).toBe("person-token");
  expect(getIdentityEpoch()).toBe(epoch);
  expect(queryClient.getQueryData(cacheKey)).toBe("cached");
  await advance(1000);
  expect(mockReadiness).toHaveBeenCalledTimes(3);
  expect(auth.readiness).toBe("ready");
  expect(auth.identity).toEqual(identity);
  expect(getIdentityEpoch()).toBe(epoch);
  expect(queryClient.getQueryData(cacheKey)).toBe("cached");
});

it("rotates a same-person bearer without changing the session epoch or cache", async () => {
  mockReadiness.mockResolvedValue("ready");
  await mount();
  queryClient.setQueryData(cacheKey, "cached");
  const epoch = getIdentityEpoch();
  mockRefreshPerson.mockResolvedValueOnce({ ...mockSession, accessToken: "rotated", expiresAt: Date.now() + 7200000 });
  await advance(3600000);
  expect(mockRefreshPerson).toHaveBeenCalledWith(expect.anything(), mockSession, expoFetch);
  expect(auth.isAuthenticated).toBe(true);
  expect(getSessionToken()).toBe("rotated");
  expect(getIdentityEpoch()).toBe(epoch);
  expect(queryClient.getQueryData(cacheKey)).toBe("cached");
});

it("withholds an expired bearer on temporary refresh failure but recovers the admitted session in place", async () => {
  mockReadiness.mockResolvedValue("ready");
  await mount();
  queryClient.setQueryData(cacheKey, "cached");
  const identity = auth.identity;
  const epoch = getIdentityEpoch();
  mockRefreshPerson.mockResolvedValueOnce(undefined).mockResolvedValueOnce({ ...mockSession, accessToken: "recovered", expiresAt: Date.now() + 7200000 });
  await advance(3540000);
  expect(mockRefreshPerson).toHaveBeenCalledWith(expect.anything(), mockSession, expoFetch);
  expect(getSessionToken()).toBe("person-token");
  // Simulate resume after the access token expired but before JS timers run.
  jest.setSystemTime(mockSession.expiresAt);
  expect(getSessionToken()).toBeNull();
  expect(auth.isAuthenticated).toBe(true);
  expect(auth.identity).toEqual(identity);
  expect(getIdentityEpoch()).toBe(epoch);
  expect(queryClient.getQueryData(cacheKey)).toBe("cached");
  await advance(1000);
  expect(mockRefreshPerson).toHaveBeenCalledTimes(2);
  expect(getSessionToken()).toBe("recovered");
  expect(auth.identity).toEqual(identity);
  expect(getIdentityEpoch()).toBe(epoch);
  expect(queryClient.getQueryData(cacheKey)).toBe("cached");
});

it("retries saving a rotated credential without reusing the old refresh token", async () => {
  mockReadiness.mockResolvedValue("ready");
  await mount();
  mockRefreshPerson.mockResolvedValueOnce({
    ...mockSession,
    accessToken: "rotated",
    expiresAt: Date.now() + 7200000,
  });
  mockSavePersonSession.mockRejectedValueOnce(new Error("Keychain unavailable"));
  await advance(3540000);
  expect(auth.isAuthenticated).toBe(true);
  expect(getSessionToken()).toBe("person-token");
  await advance(1000);
  expect(mockRefreshPerson).toHaveBeenCalledTimes(1);
  expect(mockSavePersonSession).toHaveBeenCalledTimes(2);
  expect(getSessionToken()).toBe("rotated");
});

it("restores the saved login when a temporarily inaccessible Keychain recovers", async () => {
  mockLoadPersonSession.mockResolvedValueOnce(undefined);
  mockReadiness.mockResolvedValueOnce("ready");
  await mount();
  expect(auth.readiness).toBe("unavailable");
  expect(mockPersonIdentity).not.toHaveBeenCalled();
  expect(getSessionToken()).toBeNull();
  await advance(1000);
  expect(mockLoadPersonSession).toHaveBeenCalledTimes(2);
  expect(auth.isAuthenticated).toBe(true);
  expect(getSessionToken()).toBe("person-token");
});

it("waits while offline and retries as soon as connectivity returns", async () => {
  mockReadiness.mockResolvedValueOnce("unavailable").mockResolvedValueOnce("ready");
  await mount();
  await act(async () => onlineManager.setOnline(false));
  await advance(1000);
  expect(mockReadiness).toHaveBeenCalledTimes(1);
  await act(async () => onlineManager.setOnline(true));
  expect(mockReadiness).toHaveBeenCalledTimes(2);
  expect(auth.isAuthenticated).toBe(true);
});

it("does not preserve the workspace if verification returns a different subject", async () => {
  mockReadiness.mockResolvedValue("ready");
  await mount();
  queryClient.setQueryData(cacheKey, "cached");
  mockPersonIdentity.mockResolvedValueOnce({ authenticated: true, subject: "other" });
  await act(async () => { await auth.refresh(); });
  expect(auth.isAuthenticated).toBe(false);
  expect(getSessionToken()).toBeNull();
  expect(queryClient.getQueryData(cacheKey)).toBeUndefined();
});

it.each(["incomplete", "invalid"])("fails closed on explicit %s readiness", async (result) => {
  mockReadiness.mockResolvedValueOnce("ready").mockResolvedValueOnce(result);
  await mount();
  queryClient.setQueryData(cacheKey, "cached");
  await act(async () => { await auth.refresh(); });
  expect(auth.isAuthenticated).toBe(false);
  expect(getSessionToken()).toBeNull();
  expect(queryClient.getQueryData(cacheKey)).toBeUndefined();
});

it("clears access and cache on signout and ignores stale readiness results", async () => {
  mockReadiness.mockResolvedValueOnce("ready");
  await mount();
  queryClient.setQueryData(cacheKey, "cached");
  let resolve!: (value: string) => void;
  mockReadiness.mockImplementationOnce(() => new Promise((r) => { resolve = r; }));
  let pending!: Promise<void>;
  await act(async () => { pending = auth.refresh(); await Promise.resolve(); });
  await act(async () => { await auth.logout(); });
  expect(auth.isAuthenticated).toBe(false);
  expect(getSessionToken()).toBeNull();
  expect(queryClient.getQueryData(cacheKey)).toBeUndefined();
  await act(async () => { resolve("ready"); await pending; });
  expect(auth.isAuthenticated).toBe(false);
  expect(getSessionToken()).toBeNull();
});

it("fails closed while switching people until the new person is ready", async () => {
  mockReadiness.mockResolvedValueOnce("ready");
  await mount();
  queryClient.setQueryData(cacheKey, "cached");
  const next = { ...mockSession, accessToken: "other-token" };
  mockSignInPerson.mockResolvedValueOnce(next);
  mockPersonIdentity.mockResolvedValueOnce({ authenticated: true, subject: "other" });
  let resolve!: (value: string) => void;
  mockReadiness.mockImplementationOnce(() => new Promise((r) => { resolve = r; }));
  let pending!: Promise<void>;
  await act(async () => { pending = auth.signIn(); await Promise.resolve(); });
  expect(auth.isAuthenticated).toBe(false);
  expect(getSessionToken()).toBeNull();
  expect(queryClient.getQueryData(cacheKey)).toBeUndefined();
  await act(async () => { resolve("ready"); await pending; });
  expect(auth.identity.subject).toBe("other");
  expect(getSessionToken()).toBe("other-token");
});
