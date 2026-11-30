// Copyright (c) 2026 Reliant Labs

/**
 * The suggested workflow: "Create this workflow" opens a regular chat with a
 * prompt waiting, unsent, that has the agent build the workflow with
 * create_workflow as the person's own draft, never enabled; it says
 * "Drafting your workflow…". GTM creates nothing itself. The guide opens in
 * a new tab.
 */

import { cleanup, fireEvent, screen, waitFor } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";

import { DaemonStatus } from "@/gen/reliant/v1/daemon_registry_pb";
import { ProjectInstallState } from "@/gen/reliant/v1/project_pb";
import { useComposerHandoffStore } from "@/store/composerHandoffStore";
import { openNewChat } from "@/store/openChat";

import { AUTOMATE_GUIDE_URL, SuggestedWorkflow, WORKFLOW_DRAFTING } from "../SuggestedWorkflow";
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
  it("opens a chat with the create_workflow draft prompt waiting, unsent, and says it is drafting", async () => {
    renderGtm(<SuggestedWorkflow text={TEXT} />, onMachine, { path: "/gtm/strategy" });
    fireEvent.click(await screen.findByRole("button", { name: "Create this workflow" }));
    await waitFor(() => expect(started.calls).toHaveLength(1));
    const args = started.calls[0] as { prompt: string; send: boolean };
    expect(args.send).toBe(false);
    expect(args.prompt).toContain("Load the workflow-builder skill");
    expect(args.prompt).toContain("create_workflow");
    expect(args.prompt).toContain("never enable it");
    expect(args.prompt).toContain(TEXT);
    await waitFor(() => expect(toasts.info).toHaveBeenCalledWith(WORKFLOW_DRAFTING));
  });

  it("with no machine, hands the same prompt to a new chat: a user workflow needs none", async () => {
    renderGtm(<SuggestedWorkflow text={TEXT} />, noMachine, { path: "/gtm/strategy" });
    fireEvent.click(await screen.findByRole("button", { name: "Create this workflow" }));
    await waitFor(() => expect(openNewChat).toHaveBeenCalledWith({ projectId: "p1" }));
    expect(useComposerHandoffStore.getState().pending?.text).toContain("create_workflow");
    expect(toasts.info).toHaveBeenCalledWith(WORKFLOW_DRAFTING);
    expect(started.calls).toHaveLength(0);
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
