import { afterEach, expect, it, jest } from "@jest/globals";
import { useEffect } from "react";
import { act, create } from "react-test-renderer";
import { AuthContextProvider } from "../src/lib/auth/context";
import { useAuth, type AuthContextValue } from "../src/lib/auth/use-auth";
import { getSessionToken, setSessionToken } from "../src/lib/auth/session-token";
import { queryClient } from "../src/lib/query-client";

const deadline = new Date(Date.now() + 3_600_000).toISOString();
const mockStored = { session: `rlat_${"a".repeat(32)}`, expiresAt: deadline, orgId: "first" };
const mockNext = { session: `rlat_${"b".repeat(32)}`, expiresAt: deadline, orgId: "second" };
const mockLookup = jest.fn<(session: { orgId: string }) => Promise<unknown>>();
const mockRevoke = jest.fn<(token: string) => Promise<void>>().mockResolvedValue(undefined);
const mockClear = jest.fn<() => Promise<void>>().mockResolvedValue(undefined);
const mockSave = jest.fn<() => Promise<void>>().mockResolvedValue(undefined);

jest.mock("../src/lib/auth/cloud", () => ({
  CLOUD_API: "https://api.reliantapi.com",
  CLOUD_ISSUER: "https://admin.reliantapi.com",
  CLOUD_PREVIEW: true,
  fetchCloudIdentity: (session: { orgId: string }) => mockLookup(session),
  signInWithCloud: async () => mockNext,
  revokeCloudSession: (token: string) => mockRevoke(token),
}));
jest.mock("../src/lib/connect", () => ({ apiBaseUrl: "https://api.reliantapi.com" }));
jest.mock("../src/lib/auth/browser", () => ({ openAuthSession: jest.fn() }));
jest.mock("../src/lib/auth/pkce", () => ({ newPkce: jest.fn(), newState: jest.fn() }));
jest.mock("../src/lib/auth/session-provider", () => ({ isMockMode: () => false }));
jest.mock("../src/lib/auth/session-store", () => ({
  loadCloudSession: async () => mockStored,
  clearCloudSession: () => mockClear(),
  saveCloudSession: () => mockSave(),
}));

let auth!: AuthContextValue;
let tree: ReturnType<typeof create> | undefined;
function Probe() {
  const current = useAuth();
  useEffect(() => {
    auth = current;
  }, [current]);
  return null;
}

async function mount() {
  await act(async () => {
    tree = create(
      <AuthContextProvider>
        <Probe />
      </AuthContextProvider>,
    );
  });
}

const who = (orgId: string) => ({
  authenticated: true,
  readOnly: true,
  subject: "same-person",
  orgId,
});

afterEach(() => {
  act(() => tree?.unmount());
  queryClient.clear();
  setSessionToken(null);
  jest.clearAllMocks();
  mockLookup.mockReset();
});

it("does not expose a stored token until authoritative identity succeeds", async () => {
  mockLookup.mockResolvedValueOnce(undefined);
  await mount();
  expect(auth.isLoading).toBe(false);
  expect(auth.isAuthenticated).toBe(false);
  expect(getSessionToken()).toBeNull();
  expect(mockClear).not.toHaveBeenCalled();
  mockLookup.mockResolvedValueOnce(who("first"));
  await act(() => auth.refresh());
  expect(auth.identity).toEqual(who("first"));
  expect(getSessionToken()).toBe(mockStored.session);
  mockLookup.mockResolvedValueOnce(null);
  await act(() => auth.refresh());
  expect(auth.isAuthenticated).toBe(false);
  expect(getSessionToken()).toBeNull();
  expect(mockClear).toHaveBeenCalledTimes(1);
});

it("clears same-account cached data when the selected org changes, then locally signs out", async () => {
  mockLookup.mockImplementation(async ({ orgId }) => who(orgId));
  await mount();
  queryClient.setQueryData(["private"], "first org");
  await act(() => auth.signIn());
  expect(auth.identity).toEqual(who("second"));
  expect(getSessionToken()).toBe(mockNext.session);
  expect(queryClient.getQueryData(["private"])).toBeUndefined();
  expect(mockRevoke).toHaveBeenCalledWith(mockStored.session);
  await act(() => auth.logout());
  expect(auth.isAuthenticated).toBe(false);
  expect(getSessionToken()).toBeNull();
  expect(mockRevoke).toHaveBeenCalledWith(mockNext.session);
});
