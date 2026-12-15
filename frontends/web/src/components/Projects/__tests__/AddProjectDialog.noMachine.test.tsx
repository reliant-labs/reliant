// Copyright (c) 2026 Reliant Labs

/**
 * The Add project dialog with no machine at all: both methods are blocked
 * (useAddProject says why on each tile), so the dialog leads with the one
 * step that unblocks them, Connect a machine, instead of two greyed cards and
 * no way forward. Opened on Clone, it stays on the choices rather than show a
 * repository list with nowhere to clone to. With a machine, nothing changes.
 */

import type { ReactNode } from "react";
import { act, fireEvent, render, screen, within } from "@testing-library/react";
import { Cloud, FolderOpen, GitFork } from "lucide-react";
import { beforeEach, describe, expect, it, vi } from "vitest";

import type { AddProjectAction } from "../picker/addProjectActionModel";

const state = vi.hoisted(() => ({
  machineReachable: false,
  daemonLoading: false,
  setup: "connect-machine" as string,
  navigate: vi.fn(),
  createNoCheckout: vi.fn(),
}));

vi.mock("@tanstack/react-router", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@tanstack/react-router")>()),
  useNavigate: () => state.navigate,
}));
vi.mock("../../OnboardingFlow/useChatSetup", () => ({ useChatSetup: () => state.setup }));
vi.mock("../useAddProject", () => ({
  useAddProject: (opts: { onChooseNew?: () => void }) => {
    const actions: AddProjectAction[] = [
      { kind: "clone", label: "Clone a repository", description: "Create a machine first to clone a repository.", icon: GitFork, onClick: vi.fn(), disabled: !state.machineReachable, lead: true, testId: "add-project-clone" },
      { kind: "open", label: "Open a folder", description: "Connect a machine first.", icon: FolderOpen, onClick: vi.fn(), disabled: !state.machineReachable, lead: false, testId: "add-project-open-folder" },
      { kind: "new", label: "Start without a repo", description: "Lives in Reliant only.", icon: Cloud, onClick: () => opts.onChooseNew?.(), disabled: false, lead: false, testId: "add-project-no-checkout" },
    ];
    return {
      actions,
      machineReachable: state.machineReachable,
      daemonLoading: state.daemonLoading,
      cloudDaemons: [],
      folderDaemonId: undefined,
      effectiveCloneDaemonId: null,
      setChosenCloneDaemonId: vi.fn(),
      cloneRepo: vi.fn(),
      openFolderPath: vi.fn(),
      createNoCheckoutProject: state.createNoCheckout,
      cloneStatus: null,
    };
  },
}));
// The clone step's pieces have their own tests; here, only whether the dialog reaches them.
vi.mock("../RepoSelector", () => ({ RepoSelector: () => <div data-testid="repo-selector" /> }));
vi.mock("../CloneTargetPicker", () => ({ CloneTargetPicker: () => null }));
vi.mock("../DirectoryPicker", () => ({ DirectoryPicker: (): ReactNode => null }));

import { useAddProjectDialogStore } from "@/store/addProjectDialogStore";
import { AddProjectDialog } from "../AddProjectDialog";

function open(method?: "clone" | "folder" | "new") {
  act(() => useAddProjectDialogStore.getState().openAddProject(method));
  return render(<AddProjectDialog />);
}

beforeEach(() => {
  state.machineReachable = false;
  state.daemonLoading = false;
  state.setup = "connect-machine";
  state.navigate.mockReset();
  state.createNoCheckout.mockReset();
  state.createNoCheckout.mockResolvedValue(undefined);
  act(() => useAddProjectDialogStore.getState().closeAddProject());
});

describe("the Add project dialog with no machine", () => {
  it.each([
    ["connect-machine", "/settings/machines"],
    ["onboard", "/onboarding"],
    // Onboarded, but the shared list has not settled: Settings › Machines still connects one.
    ["checking", "/settings/machines"],
  ])("leads with Connect a machine for %s, which closes the dialog and goes to %s", (setup, href) => {
    state.setup = setup;
    open();
    const callout = screen.getByTestId("add-project-needs-machine");
    expect(callout).toHaveTextContent("A repository or folder needs a machine");
    const connect = within(callout).getByRole("link", { name: "Connect a machine" });
    expect(connect).toHaveAttribute("href", href);
    // The tiles still say why each is blocked.
    expect(screen.getByTestId("add-project-clone")).toBeDisabled();
    expect(screen.getByTestId("add-project-open-folder")).toBeDisabled();

    fireEvent.click(connect);
    expect(useAddProjectDialogStore.getState().isOpen).toBe(false);
    expect(state.navigate).toHaveBeenCalledWith({ to: href, search: {} });
  });

  it("offers Start without a repo beside Connect a machine, and creates one from its name", async () => {
    open();
    expect(screen.getByTestId("add-project-needs-machine")).toBeInTheDocument();
    fireEvent.click(screen.getByTestId("add-project-no-checkout"));
    const create = screen.getByTestId("add-project-no-checkout-create");
    expect(create).toBeDisabled();
    fireEvent.change(screen.getByTestId("add-project-no-checkout-name"), { target: { value: "Ideas" } });
    await act(async () => {
      fireEvent.click(create);
    });
    expect(state.createNoCheckout).toHaveBeenCalledWith("Ideas");
  });

  it("opens on the name form when opened on Start without a repo", () => {
    open("new");
    expect(screen.getByTestId("add-project-no-checkout-form")).toBeInTheDocument();
  });

  it("stays on the choices when opened on Clone, instead of a repository list with nowhere to clone to", () => {
    open("clone");
    expect(screen.getByTestId("add-project-needs-machine")).toBeInTheDocument();
    expect(screen.queryByTestId("repo-selector")).toBeNull();
  });
});

describe("the Clone shortcut while the machine list loads", () => {
  it("shows Connect a machine when the list settles empty", () => {
    state.daemonLoading = true;
    state.machineReachable = true;
    const view = open("clone");
    expect(screen.queryByTestId("repo-selector")).toBeNull();
    expect(screen.queryByTestId("add-project-needs-machine")).toBeNull();

    state.daemonLoading = false;
    state.machineReachable = false;
    view.rerender(<AddProjectDialog />);
    expect(screen.queryByTestId("repo-selector")).toBeNull();
    expect(screen.getByTestId("add-project-connect-machine")).toHaveAttribute("href", "/settings/machines");
    expect(screen.getByTestId("add-project-clone")).toBeDisabled();
  });

  it("enters Clone only after the list confirms a machine", () => {
    state.daemonLoading = true;
    state.machineReachable = true;
    const view = open("clone");
    expect(screen.queryByTestId("repo-selector")).toBeNull();

    state.daemonLoading = false;
    view.rerender(<AddProjectDialog />);
    expect(screen.getByTestId("repo-selector")).toBeInTheDocument();

    state.machineReachable = false;
    view.rerender(<AddProjectDialog />);
    expect(screen.queryByTestId("repo-selector")).toBeNull();
    expect(screen.getByTestId("add-project-needs-machine")).toBeInTheDocument();
  });
});

describe("the Add project dialog with a machine", () => {
  beforeEach(() => {
    state.machineReachable = true;
    state.setup = "ready";
  });

  it("offers the two methods as before, with no Connect a machine", () => {
    open();
    expect(screen.queryByTestId("add-project-needs-machine")).toBeNull();
    expect(screen.getByTestId("add-project-clone")).toBeEnabled();
  });

  it("goes straight to the repository list when opened on Clone", () => {
    open("clone");
    expect(screen.getByTestId("repo-selector")).toBeInTheDocument();
  });
});
