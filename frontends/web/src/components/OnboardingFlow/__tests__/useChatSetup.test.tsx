import { renderHook } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";

const state = vi.hoisted(() => ({
  navigate: vi.fn(),
  userLoading: true,
  daemonsLoading: true,
  projectsLoading: true,
  projectsError: null as Error | null,
  projects: [] as { no_checkout: boolean }[],
}));

vi.mock("@tanstack/react-router", () => ({
  useNavigate: () => state.navigate,
  useRouterState: ({ select }: { select: (s: unknown) => unknown }) => select({ location: { pathname: "/new", href: "/new" } }),
  useSearch: () => ({}),
}));
vi.mock("@/hooks/useOnboardingQueries", () => ({
  useCurrentUser: () => ({ data: state.userLoading ? undefined : { onboardingCompleted: true }, isLoading: state.userLoading }),
  useDaemonList: () => ({ data: state.daemonsLoading ? undefined : [], isLoading: state.daemonsLoading }),
}));
vi.mock("@/hooks/project-queries", () => ({
  useProjects: () => ({ projects: state.projects, isLoading: state.projectsLoading, error: state.projectsError }),
}));
vi.mock("@/hooks/chat-queries", () => ({ useChat: () => ({ data: undefined, isLoading: false }) }));
vi.mock("@/lib/shell", () => ({ isForgeShell: () => false }));
vi.mock("@/lib/logger", () => ({ logger: { info: vi.fn() } }));

import { useChatRouteRedirect } from "../useChatSetup";

describe("useChatRouteRedirect project eligibility", () => {
  beforeEach(() => {
    state.navigate.mockClear();
    state.userLoading = true;
    state.daemonsLoading = true;
    state.projectsLoading = true;
    state.projectsError = null;
    state.projects = [];
  });

  it("waits when user and daemon queries settle before a no-checkout project", () => {
    const { result, rerender } = renderHook(() => useChatRouteRedirect());
    state.userLoading = false;
    state.daemonsLoading = false;
    rerender();
    expect(result.current.holding).toBe(true);
    expect(state.navigate).not.toHaveBeenCalled();
    state.projects = [{ no_checkout: true }];
    state.projectsLoading = false;
    rerender();
    expect(result.current.holding).toBe(false);
    expect(state.navigate).not.toHaveBeenCalled();
  });

  it("does not infer machine setup from a failed project load", () => {
    state.userLoading = false;
    state.daemonsLoading = false;
    const { result, rerender } = renderHook(() => useChatRouteRedirect());
    state.projectsLoading = false;
    state.projectsError = new Error("projects unavailable");
    rerender();
    expect(result.current.holding).toBe(false);
    expect(state.navigate).not.toHaveBeenCalled();
  });

  it("redirects only after a successful list with no eligible project", () => {
    state.userLoading = false;
    state.daemonsLoading = false;
    const { rerender } = renderHook(() => useChatRouteRedirect());
    expect(state.navigate).not.toHaveBeenCalled();
    state.projectsLoading = false;
    rerender();
    expect(state.navigate).toHaveBeenCalledOnce();
  });
});
