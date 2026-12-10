// Copyright (c) 2026 Reliant Labs

/**
 * "Build an app" (Projects' meta line, the Apps page, the project picker) always
 * lands somewhere: with no project yet it used to navigate to the chat home,
 * which with no project is the shell's first-run "No projects yet" state — a
 * page like the one clicked from, so the link read as doing nothing.
 */

import { act, renderHook } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";

const state = vi.hoisted(() => ({
  navigate: vi.fn(),
  setup: "ready" as string,
  activeDaemon: undefined as { daemonType: string } | undefined,
  currentProject: null as { id: string } | null,
  cached: [] as { id: string }[],
  ensureDefaultProject: vi.fn(),
  clearCurrentChat: vi.fn(),
  openAddProject: vi.fn(),
  toastError: vi.fn(),
}));

vi.mock("@tanstack/react-router", () => ({ useNavigate: () => state.navigate }));
vi.mock("../../OnboardingFlow/useChatSetup", () => ({ useChatSetup: () => state.setup }));
vi.mock("../../OnboardingFlow/useOnboardingComplete", () => ({ ensureDefaultProject: state.ensureDefaultProject }));
vi.mock("@/hooks/useDaemonStatus", () => ({ useDaemonStatus: () => ({ activeDaemon: state.activeDaemon }) }));
vi.mock("@/hooks/project-queries", () => ({ getCachedProjects: () => state.cached }));
vi.mock("@/store/projectStore", () => ({ useProjectStore: { getState: () => ({ currentProject: state.currentProject }) } }));
vi.mock("@/store/chatStore", () => ({ useChatStore: { getState: () => ({ clearCurrentChat: state.clearCurrentChat }) } }));
vi.mock("@/store/worktreeStore", () => ({ useWorktreeStore: { getState: () => ({ currentWorktreeId: null }) } }));
vi.mock("@/store/addProjectDialogStore", () => ({ openAddProject: state.openAddProject }));
vi.mock("@/lib/toast-manager", () => ({ toast: { error: state.toastError } }));
vi.mock("@/lib/logger", () => ({ logger: { warn: vi.fn() } }));

import { onboardingPath, projectChatsPath, settingsPath } from "@/lib/paths";

import { START_APP } from "../appStart";
import { useStartBuildingApp } from "../startBuilding";

async function click() {
  const { result } = renderHook(() => useStartBuildingApp());
  await act(async () => {
    result.current();
  });
}

beforeEach(() => {
  vi.clearAllMocks();
  state.setup = "ready";
  state.activeDaemon = undefined;
  state.currentProject = null;
  state.cached = [];
});

describe("useStartBuildingApp", () => {
  it("opens the app-building composer in the current project", async () => {
    state.currentProject = { id: "p-1" };
    await click();
    expect(state.clearCurrentChat).toHaveBeenCalled();
    expect(state.navigate).toHaveBeenCalledWith({ to: projectChatsPath("p-1"), search: { start: START_APP } });
    expect(state.ensureDefaultProject).not.toHaveBeenCalled();
  });

  it("falls back to the first project when none is current", async () => {
    state.cached = [{ id: "p-2" }];
    await click();
    expect(state.navigate).toHaveBeenCalledWith({ to: projectChatsPath("p-2"), search: { start: START_APP } });
  });

  it("with no project yet, creates the default project and opens the composer there (not the chat home)", async () => {
    state.activeDaemon = { daemonType: "managed" };
    state.ensureDefaultProject.mockResolvedValue("p-new");
    await click();
    expect(state.ensureDefaultProject).toHaveBeenCalledWith({ cloud: true });
    expect(state.navigate).toHaveBeenCalledTimes(1);
    expect(state.navigate).toHaveBeenCalledWith({ to: projectChatsPath("p-new"), search: { start: START_APP } });
  });

  it("puts a local machine's default project on that machine", async () => {
    state.activeDaemon = { daemonType: "local" };
    state.ensureDefaultProject.mockResolvedValue("p-new");
    await click();
    expect(state.ensureDefaultProject).toHaveBeenCalledWith({ cloud: false });
  });

  it("opens Add project, saying why, when the default project cannot be created", async () => {
    state.ensureDefaultProject.mockRejectedValue(new Error("boom"));
    await click();
    expect(state.navigate).not.toHaveBeenCalled();
    expect(state.toastError).toHaveBeenCalledTimes(1);
    expect(state.openAddProject).toHaveBeenCalledTimes(1);
  });

  it.each(["checking", "unknown"])("with no project and the machine list not settled (%s), opens Add project rather than make one", async (setup) => {
    state.setup = setup;
    await click();
    expect(state.ensureDefaultProject).not.toHaveBeenCalled();
    expect(state.navigate).not.toHaveBeenCalled();
    expect(state.openAddProject).toHaveBeenCalledTimes(1);
  });

  it.each([
    ["onboard", onboardingPath()],
    ["connect-machine", settingsPath("machines")],
  ])("sends a person whose chats need setting up (%s) to the step that sets them up", async (setup, href) => {
    state.setup = setup;
    await click();
    expect(state.navigate).toHaveBeenCalledWith({ href });
    expect(state.ensureDefaultProject).not.toHaveBeenCalled();
  });
});
