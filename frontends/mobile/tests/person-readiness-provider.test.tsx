import { expect, it, jest } from "@jest/globals";
import { act, create } from "react-test-renderer";
import { AuthContextProvider } from "../src/lib/auth/context";
import { useAuth, type AuthContextValue } from "../src/lib/auth/use-auth";
import { getSessionToken, setSessionToken } from "../src/lib/auth/session-token";

jest.mock("../src/lib/connect", () => ({ apiBaseUrl: "https://api.reliantapi.com" }));
jest.mock("../src/lib/use-event", () => ({
  // eslint-disable-next-line @typescript-eslint/no-require-imports -- mock factories cannot reference imports
  EventBusContext: require("react").createContext(null),
}));
jest.mock("../src/lib/auth/session-provider", () => ({ isMockMode: () => false }));
const mockSession = { accessToken: "person-token", refreshToken: "refresh", expiresAt: Date.now() + 3600000 };
const mockReadiness = jest.fn<() => Promise<string>>();
jest.mock("../src/lib/auth/readiness", () => ({ checkReadiness: () => mockReadiness() }));
jest.mock("../src/lib/auth/person", () => ({
  PERSON_MODE: true,
  personConfig: () => ({ issuer: "https://issuer.test", key: "key" }),
  personIdentity: async () => ({ authenticated: true, subject: "person" }),
  refreshPerson: jest.fn(), revokePerson: jest.fn(), signInPerson: jest.fn(),
}));
jest.mock("../src/lib/auth/session-store", () => ({
  loadPersonSession: async () => mockSession,
  clearPersonSession: async () => {}, savePersonSession: async () => {},
}));

it("keeps the bearer private until readiness succeeds and rejects stale results after logout", async () => {
  let auth!: AuthContextValue;
  function Probe() { auth = useAuth(); return null; }
  setSessionToken(null);
  mockReadiness.mockResolvedValueOnce("incomplete");
  let tree!: ReturnType<typeof create>;
  await act(async () => { tree = create(<AuthContextProvider><Probe /></AuthContextProvider>); });
  expect(auth.readiness).toBe("incomplete");
  expect(auth.isAuthenticated).toBe(false);
  expect(getSessionToken()).toBeNull();
  mockReadiness.mockResolvedValueOnce("unavailable");
  await act(async () => { await auth.refresh(); });
  expect(auth.readiness).toBe("unavailable");
  expect(getSessionToken()).toBeNull();
  mockReadiness.mockResolvedValueOnce("ready");
  await act(async () => { await auth.refresh(); });
  expect(auth.isAuthenticated).toBe(true);
  expect(getSessionToken()).toBe("person-token");
  let resolve!: (value: string) => void;
  mockReadiness.mockImplementationOnce(() => new Promise((r) => { resolve = r; }));
  let pending!: Promise<void>;
  await act(async () => { pending = auth.refresh(); await Promise.resolve(); });
  await act(async () => { await auth.logout(); });
  expect(getSessionToken()).toBeNull();
  await act(async () => { resolve("ready"); await pending; });
  expect(auth.isAuthenticated).toBe(false);
  expect(getSessionToken()).toBeNull();
  act(() => tree.unmount());
});
