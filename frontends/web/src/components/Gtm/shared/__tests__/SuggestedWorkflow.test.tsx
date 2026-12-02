// Copyright (c) 2026 Reliant Labs

/**
 * The suggested workflow: "Create this workflow" opens a regular chat with a
 * prompt waiting, unsent, that has the agent build the workflow with
 * create_workflow as the person's own draft, never enabled. A user workflow
 * needs no checkout, so no workspace is made: the prompt goes to the
 * project's new chat. GTM creates nothing itself. The guide opens in
 * a new tab.
 */

import { cleanup, fireEvent, screen, waitFor } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";

import { DaemonStatus } from "@/gen/reliant/v1/daemon_registry_pb";
import { ProjectInstallState } from "@/gen/reliant/v1/project_pb";
import { useComposerHandoffStore } from "@/store/composerHandoffStore";
import { openNewChat } from "@/store/openChat";

import { AUTOMATE_GUIDE_URL, SuggestedWorkflow, WORKFLOW_CHAT_OPENED } from "../SuggestedWorkflow";
import { renderGtm } from "./gtmHarness";

const toasts = vi.hoisted(() => ({ success: vi.fn(), warning: vi.fn(), error: vi.fn(), info: vi.fn() }));
vi.mock("@/lib/toast-manager", () => ({ toast: toasts }));
const started = vi.hoisted(() => ({ calls: [] as unknown[] }));
vi.mock("../../../Forge/Observability/AskReliant/startAskReliantChat", () => ({
  startAskReliantChat: async (args: unknown) => {
    started.calls.push(args);
    return { worktreeId: "wt-1" };
  },
}));
vi.mock("@/store/projectStore", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/store/projectStore")>();
  return { ...actual, useProjectStore: Object.assign(() => null, { getState: () => ({ currentProject: { id: "p1", name: "site" } }) }) };
});
vi.mock("@/store/openChat", () => ({ openNewChat: vi.fn(async () => {}) }));

afterEach(() => {
  cleanup();
  vi.clearAllMocks();
  started.calls = [];
  useComposerHandoffStore.setState({ pending: null });
});

const TEXT = "Every Monday, draft a recap of last week's posts.";
const onMachine = {
  "DaemonRegistryService.ListDaemons": { response: { daemons: [{ daemonId: "d1", status: DaemonStatus.ACTIVE }] } },
  "ProjectService.ListProjectDaemons": { response: { projectDaemons: [{ projectId: "p1", daemonId: "d1", installState: ProjectInstallState.INSTALLED }] } },
};
const noMachine = { "DaemonRegistryService.ListDaemons": { response: { daemons: [] } }, "ProjectService.ListProjectDaemons": { response: { projectDaemons: [] } } };

describe("SuggestedWorkflow", () => {
  it("makes no workspace, even on a machine: the create_workflow draft prompt goes to the project's new chat, unsent", async () => {
    renderGtm(<SuggestedWorkflow text={TEXT} />, onMachine, { path: "/gtm/strategy" });
    fireEvent.click(await screen.findByRole("button", { name: "Create this workflow" }));
    await waitFor(() => expect(openNewChat).toHaveBeenCalledWith({ projectId: "p1" }));
    expect(started.calls).toHaveLength(0);
    const text = useComposerHandoffStore.getState().pending?.text ?? "";
    expect(text).toContain("Load the workflow-builder skill");
    expect(text).toContain("create_workflow");
    expect(text).toContain("never enable it");
    expect(text).toContain(TEXT);
    // True when it is said: the chat is open, the prompt waiting, nothing drafted yet.
    expect(toasts.info).toHaveBeenCalledWith(WORKFLOW_CHAT_OPENED);
    expect(WORKFLOW_CHAT_OPENED).toBe("Chat opened: send the prompt to draft your workflow");
  });

  it("does the same with no machine", async () => {
    renderGtm(<SuggestedWorkflow text={TEXT} />, noMachine, { path: "/gtm/strategy" });
    fireEvent.click(await screen.findByRole("button", { name: "Create this workflow" }));
    await waitFor(() => expect(openNewChat).toHaveBeenCalledWith({ projectId: "p1" }));
    expect(useComposerHandoffStore.getState().pending?.text).toContain("create_workflow");
    expect(started.calls).toHaveLength(0);
  });

  it("says nothing was opened when the new chat cannot open, and offers the prompt to copy", async () => {
    vi.mocked(openNewChat).mockRejectedValueOnce(new Error("project unavailable"));
    renderGtm(<SuggestedWorkflow text={TEXT} />, onMachine, { path: "/gtm/strategy" });
    fireEvent.click(await screen.findByRole("button", { name: "Create this workflow" }));
    expect(await screen.findByRole("alert")).toHaveTextContent("Couldn't open the chat.");
    expect(toasts.info).not.toHaveBeenCalled();
  });

  it("links the guide in a new tab, without an opener", async () => {
    renderGtm(<SuggestedWorkflow text="Draft a weekly recap." />, {}, { path: "/gtm/strategy" });
    const link = await screen.findByRole("link", { name: /How to automate this/ });
    expect(link).toHaveAttribute("href", AUTOMATE_GUIDE_URL);
    expect(link).toHaveAttribute("target", "_blank");
    expect(link).toHaveAttribute("rel", "noopener noreferrer");
  });

  it("shows nothing without a description", async () => {
    renderGtm(<SuggestedWorkflow text="  " />, {}, { path: "/gtm/strategy" });
    await new Promise((r) => setTimeout(r, 20));
    expect(screen.queryByTestId("gtm-suggested-workflow")).not.toBeInTheDocument();
  });
});
