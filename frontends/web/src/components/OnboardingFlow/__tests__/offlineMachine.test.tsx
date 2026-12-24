/**
 * An onboarded person whose machine is offline keeps their chats: the homes
 * ask whether chats have a machine (hasMachineForChats), not the wizard's
 * question (hasUsableDaemonForOnboarding). Each machine status on each chat
 * route, on desktop (ModernApp's redirect, useChatRouteRedirect, with the real
 * policy) and on the phone (the gate and home rule MobileShell runs).
 */
import { renderHook } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";

import { DaemonStatus, type DaemonInfo } from "@/gen/reliant/v1/daemon_registry_pb";

const state = vi.hoisted(() => ({
  navigate: vi.fn(),
  pathname: "/",
  daemons: [] as Array<Pick<DaemonInfo, "status" | "hostname" | "platform">>,
}));

vi.mock("@tanstack/react-router", () => ({
  useNavigate: () => state.navigate,
  useRouterState: ({ select }: { select: (s: unknown) => unknown }) => select({ location: { pathname: state.pathname, href: state.pathname } }),
  useSearch: () => ({}),
}));
vi.mock("@/hooks/useOnboardingQueries", () => ({
  useCurrentUser: () => ({ data: { onboardingCompleted: true }, isLoading: false }),
  useDaemonList: () => ({ data: state.daemons, isLoading: false }),
}));
vi.mock("@/hooks/project-queries", () => ({ useProjects: () => ({ projects: [{ no_checkout: false }], isLoading: false, error: null }) }));
vi.mock("@/hooks/chat-queries", () => ({ useChat: () => ({ data: { generalChat: false }, isLoading: false }) }));
vi.mock("@/lib/shell", () => ({ isForgeShell: () => false }));
vi.mock("@/lib/logger", () => ({ logger: { info: vi.fn() } }));

import { useChatRouteRedirect } from "../useChatSetup";
import { chatSetup, homeTarget, onboardingGateDecision } from "../onboardingGatePolicy";
import { hasMachineForChats, hasUsableDaemonForOnboarding } from "../usableDaemon";

/** A machine whose daemon has registered itself (it has connected at least once). */
const registered = (status: DaemonStatus) => ({ status, hostname: "sams-laptop", platform: "darwin" });
/** A row the control plane's mirror made before its daemon ever connected. */
const neverConnected = (status: DaemonStatus) => ({ status, hostname: "", platform: "" });

const CAN_CHAT: Array<[string, Array<Pick<DaemonInfo, "status" | "hostname" | "platform">>]> = [
  ["ACTIVE", [registered(DaemonStatus.ACTIVE)]],
  ["IDLE", [registered(DaemonStatus.IDLE)]],
  ["PENDING", [neverConnected(DaemonStatus.PENDING)]],
  ["SUSPENDED", [registered(DaemonStatus.SUSPENDED)]],
  ["DISCONNECTED (offline)", [registered(DaemonStatus.DISCONNECTED)]],
  ["UNSPECIFIED, registered", [registered(DaemonStatus.UNSPECIFIED)]],
  ["offline beside a failed one", [registered(DaemonStatus.FAILED), registered(DaemonStatus.DISCONNECTED)]],
];
const CANNOT_CHAT: Array<[string, Array<Pick<DaemonInfo, "status" | "hostname" | "platform">>]> = [
  ["no machine", []],
  ["FAILED", [registered(DaemonStatus.FAILED)]],
  ["DISCONNECTED, never connected", [neverConnected(DaemonStatus.DISCONNECTED)]],
  ["UNSPECIFIED, never connected", [neverConnected(DaemonStatus.UNSPECIFIED)]],
];

describe("hasMachineForChats", () => {
  it.each(CAN_CHAT)("%s: chats have a machine", (_name, daemons) => {
    expect(hasMachineForChats(daemons)).toBe(true);
    expect(chatSetup({ userLoading: false, user: { onboardingCompleted: true }, daemonsLoading: false, daemons })).toBe("ready");
  });

  it.each(CANNOT_CHAT)("%s: chats have none", (_name, daemons) => {
    expect(hasMachineForChats(daemons)).toBe(false);
    expect(chatSetup({ userLoading: false, user: { onboardingCompleted: true }, daemonsLoading: false, daemons })).toBe("connect-machine");
  });

  it("leaves the wizard's question alone: an offline machine still asks where to run one", () => {
    expect(hasUsableDaemonForOnboarding([registered(DaemonStatus.DISCONNECTED)])).toBe(false);
    expect(hasUsableDaemonForOnboarding([registered(DaemonStatus.IDLE)])).toBe(false);
  });
});

/** Where the desktop's chat route sends this person: null when it stays. */
function desktopTarget(pathname: string): string | null {
  state.pathname = pathname;
  state.navigate.mockClear();
  const { result, unmount } = renderHook(() => useChatRouteRedirect());
  const to = state.navigate.mock.calls.at(-1)?.[0]?.to ?? null;
  expect(result.current.holding).toBe(to !== null);
  unmount();
  return to;
}

const DESKTOP_ROUTES = ["/", "/o/acme", "/new", "/project/p-1", "/c/chat-1"];

describe("desktop chat routes", () => {
  beforeEach(() => {
    state.daemons = [];
  });

  it.each(CAN_CHAT)("%s: every chat route stays, the home and New chat included", (_name, daemons) => {
    state.daemons = daemons;
    for (const route of DESKTOP_ROUTES) expect([route, desktopTarget(route)]).toEqual([route, null]);
  });

  it.each(CANNOT_CHAT)("%s: the home goes to Projects, New chat to Machines, a chat stays", (_name, daemons) => {
    state.daemons = daemons;
    expect(desktopTarget("/")).toBe("/projects");
    expect(desktopTarget("/o/acme")).toBe("/projects");
    expect(desktopTarget("/new")).toBe("/settings/machines");
    expect(desktopTarget("/project/p-1")).toBeNull();
    expect(desktopTarget("/c/chat-1")).toBeNull();
  });
});

describe("phone chat routes", () => {
  const PHONE_ROUTES = ["/m", "/m/chats", "/m/new", "/m/chats/chat-1"];
  const onboarded = { onboardingCompleted: true };

  it.each([...CAN_CHAT, ...CANNOT_CHAT])("%s: an onboarded person stays on every phone chat route, on both brands", (_name, daemons) => {
    const setup = chatSetup({ userLoading: false, user: onboarded, daemonsLoading: false, daemons });
    for (const route of PHONE_ROUTES) {
      expect([route, onboardingGateDecision({ pathname: route, userLoading: false, user: onboarded })]).toEqual([route, "allow"]);
      for (const forgeBrand of [false, true]) expect([route, homeTarget(route, setup, { forgeBrand })]).toEqual([route, null]);
    }
  });
});
