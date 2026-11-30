// Copyright (c) 2026 Reliant Labs

/**
 * A GTM page's "Ask the agent": one click opens a regular chat with the
 * prompt waiting, unsent. On a machine that is a fresh workspace
 * (startAskReliantChat, send: false); with none it is the project's new-chat
 * view, the prompt handed to its composer. With no project, or where no chat
 * can start, the prompt is offered to copy, and selected when the clipboard
 * refuses.
 */

import { Code, ConnectError } from "@connectrpc/connect";
import { cleanup, fireEvent, screen, waitFor } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";

import { toast } from "@/lib/toast-manager";
import { openAddProject } from "@/store/addProjectDialogStore";
import { useComposerHandoffStore } from "@/store/composerHandoffStore";
import { openNewChat } from "@/store/openChat";

import { AskAgentModeProvider } from "../../../Forge/Observability/AskReliant/askAgentMode";
import { AskAgentButton, PROMPT_COPIED, PROMPT_COPY_FAILED } from "../AskAgentButton";
import type { GtmChatRoute } from "../askAgent";
import { renderGtm } from "./gtmHarness";

const state = vi.hoisted(() => ({ started: [] as unknown[], current: null as { id: string; name: string } | null, projects: [] as { id: string; name: string }[] }));
vi.mock("../../../Forge/Observability/AskReliant/startAskReliantChat", () => ({
  startAskReliantChat: async (args: unknown) => {
    state.started.push(args);
    return { worktreeId: "wt-1" };
  },
}));
vi.mock("@/store/projectStore", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/store/projectStore")>();
  return { ...actual, useProjectStore: Object.assign(() => null, { getState: () => ({ currentProject: state.current }) }) };
});
vi.mock("@/hooks/project-queries", async (importOriginal) => ({ ...(await importOriginal<typeof import("@/hooks/project-queries")>()), fetchProjects: async () => state.projects }));
vi.mock("@/store/openChat", () => ({ openNewChat: vi.fn(async () => {}) }));
vi.mock("@/store/addProjectDialogStore", () => ({ openAddProject: vi.fn() }));
vi.mock("@/lib/toast-manager", () => ({ toast: { warning: vi.fn(), error: vi.fn(), success: vi.fn() } }));

afterEach(() => {
  cleanup();
  vi.clearAllMocks();
  state.started = [];
  state.current = null;
  state.projects = [];
  useComposerHandoffStore.setState({ pending: null });
});

const project = { id: "p1", name: "site" };
const machines = { "DaemonRegistryService.ListDaemons": { response: { daemons: [{ daemonId: "d1", hostname: "laptop" }] } } };
const noMachines = { "DaemonRegistryService.ListDaemons": { response: { daemons: [] } } };
const byRoute = (route: GtmChatRoute) => `prompt for ${route}`;

describe("AskAgentButton", () => {
  it("on a machine, opens a fresh workspace with the prompt waiting unsent", async () => {
    state.current = project;
    renderGtm(<AskAgentButton slug="positioning" label="Draft from our code and site" prompt={byRoute} />, machines);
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
    expect(useComposerHandoffStore.getState().pending).toEqual(expect.objectContaining({ projectId: "p1", text: "prompt for new_chat" }));
    expect(state.started).toHaveLength(0);
  });

  it("leaves the pick to the new-chat view when the machines cannot be read", async () => {
    state.current = project;
    renderGtm(<AskAgentButton slug="calendar" prompt="Plan the calendar." />, { "DaemonRegistryService.ListDaemons": { error: new ConnectError("down", Code.Unavailable) } });
    fireEvent.click(await screen.findByRole("button", { name: "Ask the agent" }));
    await waitFor(() => expect(openNewChat).toHaveBeenCalledWith({ projectId: "p1" }));
    expect(useComposerHandoffStore.getState().pending?.text).toBe("Plan the calendar.");
  });

  it("with no project, offers the prompt to copy and Add a project, and selects the prompt when the clipboard refuses", async () => {
    const writeText = vi.fn((_text: string): Promise<void> => Promise.reject(new Error("denied")));
    Object.defineProperty(navigator, "clipboard", { value: { writeText }, configurable: true });
    renderGtm(<AskAgentButton slug="campaigns" prompt={byRoute} />, machines);
    fireEvent.click(await screen.findByRole("button", { name: "Ask the agent" }));
    const box = await screen.findByLabelText("Prompt");
    expect(box).toHaveValue("prompt for copy");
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

  it("where no chat can start, offers the prompt to copy without looking for a project", async () => {
    state.current = project;
    renderGtm(
      <AskAgentModeProvider mode="handoff">
        <AskAgentButton slug="campaigns" prompt="Draft the missing posts." />
      </AskAgentModeProvider>,
      machines,
    );
    fireEvent.click(await screen.findByRole("button", { name: "Ask the agent" }));
    expect(await screen.findByLabelText("Prompt")).toHaveValue("Draft the missing posts.");
    expect(screen.queryByRole("button", { name: "Add a project" })).not.toBeInTheDocument();
    expect(state.started).toHaveLength(0);
  });
});
