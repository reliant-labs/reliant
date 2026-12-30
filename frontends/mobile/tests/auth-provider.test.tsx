// Scaffolded by forge. Yours to own — forge will not overwrite this file.

import { expect, it, jest } from "@jest/globals";
import { act, create } from "react-test-renderer";
import { AuthContextProvider } from "../src/lib/auth/context";
import { useAuth, type AuthContextValue } from "../src/lib/auth/use-auth";
import { getSessionToken, setSessionToken } from "../src/lib/auth/session-token";
import { queryClient } from "../src/lib/query-client";

jest.mock("../src/lib/connect", () => ({ apiBaseUrl: "https://api.test" }));
jest.mock("../src/lib/use-event", () => ({
  // eslint-disable-next-line @typescript-eslint/no-require-imports -- jest.mock factories cannot reference imports
  EventBusContext: require("react").createContext(null),
}));
jest.mock("../src/lib/auth/browser", () => ({ openAuthSession: jest.fn() }));
jest.mock("../src/lib/auth/pkce", () => ({ newPkce: jest.fn(), newState: jest.fn() }));
jest.mock("../src/lib/auth/redirect", () => ({ chooseRedirect: () => "com.test:/callback" }));
jest.mock("../src/lib/auth/session-provider", () => ({ isMockMode: () => false }));
jest.mock("../src/lib/auth/session-store", () => ({
  loadSession: async () => ({ session: "fs_account_a", expiresAt: "" }),
  saveSession: async () => {},
  clearSession: async () => {},
}));
const mockLookup = jest.fn<() => Promise<unknown>>();
jest.mock("../src/lib/auth/handoff", () => ({
  fetchSessionIdentity: () => mockLookup(),
  signInWithHandoff: async () => ({ session: "fs_account_b", expiresAt: "" }),
  signOutOfBroker: async () => {},
}));

it("clears the previous account before a new session's unavailable identity lookup", async () => {
  let auth!: AuthContextValue;
  function Probe() {
    auth = useAuth();
    return null;
  }
  setSessionToken(null);
  queryClient.clear();
  mockLookup.mockResolvedValueOnce({ authenticated: true, subject: "account-a" });
  let tree!: ReturnType<typeof create>;
  await act(async () => {
    tree = create(
      <AuthContextProvider>
        <Probe />
      </AuthContextProvider>,
    );
  });
  expect(auth.identity.subject).toBe("account-a");
  queryClient.setQueryData(["private"], "account-a data");
  let unavailable!: (value: undefined) => void;
  mockLookup.mockImplementationOnce(
    () =>
      new Promise((resolve) => {
        // Observe the cache at the moment lookup begins, not only after it fails.
        expect(getSessionToken()).toBe("fs_account_b");
        expect(queryClient.getQueryData(["private"])).toBeUndefined();
        unavailable = resolve;
      }),
  );
  let signingIn!: Promise<void>;
  try {
    await act(async () => {
      signingIn = auth.signIn();
      await Promise.resolve();
      await Promise.resolve();
    });
    expect(auth.identity).toEqual({ authenticated: false });
    expect(auth.isAuthenticated).toBe(false);
    await act(async () => {
      unavailable(undefined);
      await signingIn;
    });
    expect(auth.identity).toEqual({ authenticated: false });
    expect(queryClient.getQueryData(["private"])).toBeUndefined();
  } finally {
    act(() => tree.unmount());
    queryClient.clear();
    setSessionToken(null);
  }
});
