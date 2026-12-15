// Copyright (c) 2026 Reliant Labs

/**
 * A GTM page's "Ask the agent": one click opens a regular chat with the
 * prompt waiting, unsent. On a machine that is online and has the project
 * that is a fresh workspace (startAskReliantChat, send: false); otherwise it
 * is the project's new-chat view, the prompt handed to its composer. A
 * workspace that cannot be made falls back to the new chat, and a new chat
 * that cannot open to the prompt to copy. With no project, the person's GTM
 * project (no checkout) is made and the chat opens there with no machine; if
 * it cannot be made, a projects read failed, or no chat can start, the prompt
 * is offered to copy, and selected when the clipboard refuses.
 */

import { Code, ConnectError } from "@connectrpc/connect";
import { cleanup, fireEvent, screen, waitFor } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";

import { DaemonStatus } from "@/gen/reliant/v1/daemon_registry_pb";
import { ProjectInstallState } from "@/gen/reliant/v1/project_pb";
import { logger } from "@/lib/logger";
import { toast } from "@/lib/toast-manager";
import { openAddProject } from "@/store/addProjectDialogStore";
import { useComposerHandoffStore } from "@/store/composerHandoffStore";
import { openNewChat } from "@/store/openChat";

import { AskAgentModeProvider } from "../../../Forge/Observability/AskReliant/askAgentMode";
import { AskAgentButton, PROMPT_COPIED, PROMPT_COPY_FAILED } from "../AskAgentButton";
import type { GtmChatRoute } from "../askAgent";
import { GTM_PROJECT_CREATED } from "../gtmProject";
import { renderGtm } from "./gtmHarness";

const state = vi.hoisted(() => ({
  started: [] as unknown[],
  startFails: false,
  current: null as { id: string; name: string } | null,
  projects: [] as { id: string; name: string; no_checkout?: boolean }[] | Error,
  created: [] as unknown[],
  createFails: false,
}));
vi.mock("../../../Forge/Observability/AskReliant/startAskReliantChat", () => ({
  startAskReliantChat: async (args: { onWorktreeCreated?: (id: string) => void }) => {
    state.started.push(args);
    // The workspace exists before the step that fails.
    args.onWorktreeCreated?.("wt-1");
    if (state.startFails) throw new Error("the machine refused the workspace");
    return { worktreeId: "wt-1" };
  },
}));
vi.mock("@/lib/logger", () => ({ logger: { warn: vi.fn(), info: vi.fn(), error: vi.fn(), debug: vi.fn() } }));
vi.mock("@/store/projectStore", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/store/projectStore")>();
  return { ...actual, useProjectStore: Object.assign(() => null, { getState: () => ({ currentProject: state.current }) }) };
});
vi.mock("@/hooks/project-queries", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/hooks/project-queries")>()),
  fetchProjects: async () => {
    if (state.projects instanceof Error) throw state.projects;
    return state.projects;
  },
  createProjectWithResult: async (input: unknown) => {
    state.created.push(input);
    if (state.createFails) throw new Error("create refused");
    return { project: { id: "gtm-1", name: "GTM", no_checkout: true }, attached: false };
  },
}));
vi.mock("@/store/openChat", () => ({ openNewChat: vi.fn(async () => {}) }));
vi.mock("@/store/addProjectDialogStore", () => ({ openAddProject: vi.fn() }));
vi.mock("@/lib/toast-manager", () => ({ toast: { warning: vi.fn(), error: vi.fn(), success: vi.fn() } }));

afterEach(() => {
  cleanup();
  vi.clearAllMocks();
  state.started = [];
  state.startFails = false;
  state.current = null;
  state.projects = [];
  state.created = [];
  state.createFails = false;
  useComposerHandoffStore.setState({ pending: null });
});

const project = { id: "p1", name: "site" };
const installedOnD1 = { "ProjectService.ListProjectDaemons": { response: { projectDaemons: [{ projectId: "p1", daemonId: "d1", installState: ProjectInstallState.INSTALLED }] } } };
const onlineMachine = { "DaemonRegistryService.ListDaemons": { response: { daemons: [{ daemonId: "d1", hostname: "laptop", status: DaemonStatus.ACTIVE }] } }, ...installedOnD1 };
const asleepMachine = { "DaemonRegistryService.ListDaemons": { response: { daemons: [{ daemonId: "d1", hostname: "laptop", status: DaemonStatus.SUSPENDED }] } }, ...installedOnD1 };
const noMachines = { "DaemonRegistryService.ListDaemons": { response: { daemons: [] } }, "ProjectService.ListProjectDaemons": { response: { projectDaemons: [] } } };
const byRoute = (route: GtmChatRoute) => `prompt for ${route}`;

describe("AskAgentButton", () => {
  it("on a machine online with the project, opens a fresh workspace with the prompt waiting unsent", async () => {
    state.current = project;
    renderGtm(<AskAgentButton slug="positioning" label="Draft from our code and site" prompt={byRoute} />, onlineMachine);
    fireEvent.click(await screen.findByRole("button", { name: "Draft from our code and site" }));
    await waitFor(() => expect(state.started).toHaveLength(1));
    expect(state.started[0]).toEqual(expect.objectContaining({ project, prompt: "prompt for workspace", send: false, workspaceName: expect.stringMatching(/^ask-gtm-positioning-/) }));
    expect(openNewChat).not.toHaveBeenCalled();
  });

  it("with no machine, hands the prompt to the project's new chat, which starts it with no machine", async () => {
    state.projects = [project];
    renderGtm(<AskAgentButton slug="positioning" prompt={byRoute} />, noMachines);
    fireEvent.click(await screen.findByRole("button", { name: "Ask the agent" }));
    await waitFor(() => expect(openNewChat).toHaveBeenCalledWith({ projectId: "p1" }));
    expect(useComposerHandoffStore.getState().pending).toEqual(expect.objectContaining({ projectId: "p1", text: "prompt for no_machine" }));
    expect(state.started).toHaveLength(0);
  });

  it("with a machine asleep, leaves it to the new-chat view to wake, with the prompt for either", async () => {
    state.current = project;
    renderGtm(<AskAgentButton slug="positioning" prompt={byRoute} />, asleepMachine);
    fireEvent.click(await screen.findByRole("button", { name: "Ask the agent" }));
    await waitFor(() => expect(openNewChat).toHaveBeenCalledWith({ projectId: "p1" }));
    expect(useComposerHandoffStore.getState().pending?.text).toBe("prompt for new_chat");
    expect(state.started).toHaveLength(0);
  });

  it("leaves the pick to the new-chat view when the machines cannot be read", async () => {
    state.current = project;
    renderGtm(<AskAgentButton slug="calendar" prompt="Plan the calendar." />, { "DaemonRegistryService.ListDaemons": { error: new ConnectError("down", Code.Unavailable) }, ...installedOnD1 });
    fireEvent.click(await screen.findByRole("button", { name: "Ask the agent" }));
    await waitFor(() => expect(openNewChat).toHaveBeenCalledWith({ projectId: "p1" }));
    expect(useComposerHandoffStore.getState().pending?.text).toBe("Plan the calendar.");
  });

  it("falls back to the new chat when the workspace cannot be made", async () => {
    state.current = project;
    state.startFails = true;
    renderGtm(<AskAgentButton slug="positioning" prompt={byRoute} />, onlineMachine);
    fireEvent.click(await screen.findByRole("button", { name: "Ask the agent" }));
    await waitFor(() => expect(openNewChat).toHaveBeenCalledWith({ projectId: "p1" }));
    expect(state.started).toHaveLength(1);
    expect(useComposerHandoffStore.getState().pending?.text).toBe("prompt for new_chat");
    expect(toast.error).not.toHaveBeenCalled();
    // The workspace made before the failure is named in the log, so it can be found.
    expect(logger.warn).toHaveBeenCalledWith(expect.stringContaining("could not start an ask on a workspace"), expect.objectContaining({ projectId: "p1", worktreeId: "wt-1" }));
  });

  it("falls back to the prompt to copy when the new chat cannot open either, and withdraws the handoff", async () => {
    state.current = project;
    state.startFails = true;
    vi.mocked(openNewChat).mockRejectedValueOnce(new Error("project unavailable"));
    renderGtm(<AskAgentButton slug="positioning" prompt={byRoute} />, onlineMachine);
    fireEvent.click(await screen.findByRole("button", { name: "Ask the agent" }));
    expect(await screen.findByRole("alert")).toHaveTextContent("Couldn't open the chat.");
    expect(screen.getByLabelText("Prompt")).toHaveValue("prompt for copy");
    expect(screen.queryByRole("button", { name: "Add a project" })).not.toBeInTheDocument();
    expect(useComposerHandoffStore.getState().pending).toBeNull();
    expect(toast.error).not.toHaveBeenCalled();
  });

  it("withdraws only its own offer when the new chat cannot open: an offer made since is left in place", async () => {
    state.current = project;
    vi.mocked(openNewChat).mockImplementationOnce(async () => {
      // Another screen offers its own prompt while this open is in flight.
      useComposerHandoffStore.getState().offer({ projectId: "p1", worktreeId: "w2", text: "someone else's" });
      throw new Error("project unavailable");
    });
    renderGtm(<AskAgentButton slug="positioning" prompt={byRoute} />, noMachines);
    fireEvent.click(await screen.findByRole("button", { name: "Ask the agent" }));
    expect(await screen.findByRole("alert")).toHaveTextContent("Couldn't open the chat.");
    expect(useComposerHandoffStore.getState().pending?.text).toBe("someone else's");
  });

  it("with no project, makes the person's GTM project (no checkout) and opens the chat there with no machine", async () => {
    renderGtm(<AskAgentButton slug="campaigns" prompt={byRoute} />, onlineMachine);
    fireEvent.click(await screen.findByRole("button", { name: "Ask the agent" }));
    await waitFor(() => expect(openNewChat).toHaveBeenCalledWith({ projectId: "gtm-1" }));
    expect(state.created).toEqual([expect.objectContaining({ name: "GTM", path: "", no_checkout: true })]);
    expect(useComposerHandoffStore.getState().pending).toEqual(expect.objectContaining({ projectId: "gtm-1", text: "prompt for no_machine" }));
    expect(toast.success).toHaveBeenCalledWith(GTM_PROJECT_CREATED);
    expect(state.started).toHaveLength(0);
  });

  it("starts in the person's GTM project rather than their most recent one, with no machine, and makes no second one", async () => {
    state.projects = [project, { id: "gtm-0", name: "GTM", no_checkout: true }];
    renderGtm(<AskAgentButton slug="campaigns" prompt={byRoute} />, onlineMachine);
    fireEvent.click(await screen.findByRole("button", { name: "Ask the agent" }));
    await waitFor(() => expect(openNewChat).toHaveBeenCalledWith({ projectId: "gtm-0" }));
    expect(useComposerHandoffStore.getState().pending?.text).toBe("prompt for no_machine");
    expect(state.created).toHaveLength(0);
    expect(state.started).toHaveLength(0);
  });

  it("with no project and none can be made, offers the prompt to copy and Add a project, and selects the prompt when the clipboard refuses", async () => {
    state.createFails = true;
    const writeText = vi.fn((_text: string): Promise<void> => Promise.reject(new Error("denied")));
    Object.defineProperty(navigator, "clipboard", { value: { writeText }, configurable: true });
    renderGtm(<AskAgentButton slug="campaigns" prompt={byRoute} />, onlineMachine);
    fireEvent.click(await screen.findByRole("button", { name: "Ask the agent" }));
    const box = await screen.findByLabelText("Prompt");
    expect(box).toHaveValue("prompt for copy");
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Copy prompt" }));
    await waitFor(() => expect(toast.warning).toHaveBeenCalledWith(PROMPT_COPY_FAILED));
    expect(writeText).toHaveBeenCalledWith("prompt for copy");
    expect(box).toHaveFocus();
    writeText.mockImplementation(() => Promise.resolve());
    fireEvent.click(screen.getByRole("button", { name: "Copy prompt" }));
    await waitFor(() => expect(toast.success).toHaveBeenCalledWith(PROMPT_COPIED));
    fireEvent.click(screen.getByRole("button", { name: "Add a project" }));
    expect(openAddProject).toHaveBeenCalled();
    expect(state.started).toHaveLength(0);
    expect(openNewChat).not.toHaveBeenCalled();
  });

  it("does not read a failed projects read as no projects: it says so, without Add a project", async () => {
    state.projects = new Error("projects unavailable");
    renderGtm(<AskAgentButton slug="campaigns" prompt="Draft the missing posts." />, onlineMachine);
    fireEvent.click(await screen.findByRole("button", { name: "Ask the agent" }));
    expect(await screen.findByRole("alert")).toHaveTextContent("Couldn't read your projects, so no chat was started.");
    expect(screen.getByLabelText("Prompt")).toHaveValue("Draft the missing posts.");
    expect(screen.queryByRole("button", { name: "Add a project" })).not.toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Copy prompt" })).toBeInTheDocument();
  });

  it("where no chat can start, offers the prompt to copy without looking for a project", async () => {
    state.current = project;
    renderGtm(
      <AskAgentModeProvider mode="handoff">
        <AskAgentButton slug="campaigns" prompt="Draft the missing posts." />
      </AskAgentModeProvider>,
      onlineMachine,
    );
    fireEvent.click(await screen.findByRole("button", { name: "Ask the agent" }));
    expect(await screen.findByLabelText("Prompt")).toHaveValue("Draft the missing posts.");
    expect(screen.queryByRole("button", { name: "Add a project" })).not.toBeInTheDocument();
    expect(state.started).toHaveLength(0);
  });
});
