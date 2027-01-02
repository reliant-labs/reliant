/**
 * A project can lie in a different folder on each machine. "Open folder" and
 * "Terminal" open this computer's, not the one of the machine that created the
 * project, and are not offered when this computer does not hold it.
 */
import { QueryClientProvider } from "@tanstack/react-query";
import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

vi.mock("@/hooks/worktree-queries", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/hooks/worktree-queries")>()),
  ...(await import("@/test/worktreeQueriesMock")).worktreeQueriesMock(() => ({ worktrees: [] })),
}));

import { ProjectInstallState } from "@/gen/reliant/v1/project_pb";
import { setTransport } from "@/lib/connect";
import { queryClient } from "@/lib/query-client";
import { mockTransport } from "@/lib/test-utils";
import { useProjectStore, type Project } from "@/store/projectStore";

import { CurrentProjectDetails } from "../CurrentProjectDetails";

const project = { id: "p1", name: "shop", path: "/Users/owner/shop", is_git_repo: false } as Project;

const openProjectDirectory = vi.fn(async (_path: string) => ({ success: true }));
const openTerminal = vi.fn(async (_path: string) => ({ success: true }));

type Checkout = { projectId: string; daemonId: string; path: string; installState?: ProjectInstallState };
let checkouts: Checkout[];

const here = (path: string, installState = ProjectInstallState.INSTALLED): Checkout => ({
  projectId: "p1",
  daemonId: "this-computer",
  path,
  installState,
});
const elsewhere: Checkout = { projectId: "p1", daemonId: "the-mac", path: "/Users/owner/shop", installState: ProjectInstallState.INSTALLED };

/** The desktop app; `localDaemonId` undefined is one too old to say. */
function desktopApp(localDaemonId?: string) {
  (window as { electronAPI?: unknown }).electronAPI = {
    openProjectDirectory,
    openTerminal,
    ...(localDaemonId && { getLocalDaemonId: async () => localDaemonId }),
  };
}

function show() {
  render(
    <QueryClientProvider client={queryClient}>
      <CurrentProjectDetails project={project} />
    </QueryClientProvider>,
  );
}

beforeEach(() => {
  checkouts = [elsewhere];
  useProjectStore.setState({ currentProject: project, refreshCurrentProject: async () => {} });
  setTransport(
    mockTransport({
      "ProjectService.ListProjectDaemons": () => ({ projectDaemons: checkouts }),
      "ChatService.ListChats": () => ({ chats: [], mainWorktrees: [] }),
    }),
  );
});

afterEach(() => {
  cleanup();
  queryClient.clear();
  setTransport(null);
  useProjectStore.setState({ currentProject: null });
  delete (window as { electronAPI?: unknown }).electronAPI;
  vi.clearAllMocks();
});

describe("the project's folder on this computer", () => {
  it("is the one shown and opened when it differs from where the project was created", async () => {
    desktopApp("this-computer");
    checkouts = [elsewhere, here("/home/me/code/shop")];
    show();

    expect(await screen.findByTitle("/home/me/code/shop")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Open folder" }));
    await waitFor(() => expect(openProjectDirectory).toHaveBeenCalledWith("/home/me/code/shop"));
    fireEvent.click(screen.getByRole("button", { name: "Terminal" }));
    await waitFor(() => expect(openTerminal).toHaveBeenCalledWith("/home/me/code/shop"));
  });

  it("is asked again at the click, so a folder that moved is the one opened", async () => {
    desktopApp("this-computer");
    checkouts = [here("/home/me/code/shop")];
    show();
    await screen.findByTitle("/home/me/code/shop");

    checkouts = [here("/home/me/moved/shop")];
    fireEvent.click(screen.getByRole("button", { name: "Open folder" }));
    await waitFor(() => expect(openProjectDirectory).toHaveBeenCalledWith("/home/me/moved/shop"));
  });

  it.each([
    ["it is on another machine only", []],
    ["its clone here has not landed", [here("/home/me/shop", ProjectInstallState.INSTALLING)]],
  ])("has no buttons when %s", async (_why, rows) => {
    desktopApp("this-computer");
    checkouts = [elsewhere, ...rows];
    show();

    expect(await screen.findByText(/not on this computer/)).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Open folder" })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Terminal" })).not.toBeInTheDocument();
  });

  it("is the project's own path in a desktop app too old to say which computer it is", async () => {
    desktopApp();
    show();

    expect(screen.getByTitle("/Users/owner/shop")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Open folder" }));
    await waitFor(() => expect(openProjectDirectory).toHaveBeenCalledWith("/Users/owner/shop"));
    fireEvent.click(screen.getByRole("button", { name: "Terminal" }));
    await waitFor(() => expect(openTerminal).toHaveBeenCalledWith("/Users/owner/shop"));
  });
});
