/**
 * New project: where the folder goes on each kind of machine, that it never
 * takes over a folder that is there, and what happens with no machine, an
 * offline one or several. The real dialog and hook over a fake machine disk.
 */
import type { ReactNode } from "react";
import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { Code, ConnectError } from "@connectrpc/connect";
import { beforeEach, describe, expect, it, vi } from "vitest";

import { DaemonStatus, type DaemonInfo } from "@/gen/reliant/v1/daemon_registry_pb";

const state = vi.hoisted(() => ({
  daemons: [] as unknown[],
  home: "/Users/sam",
  homeError: null as unknown,
  /** Folder → the names in it. A folder absent here does not exist. */
  disk: {} as Record<string, string[]>,
  projects: [] as Array<{ id: string; name: string; path: string }>,
  create: vi.fn(),
  navigate: vi.fn(),
  listed: [] as Array<{ path: string; daemonId: string }>,
}));

vi.mock("@tanstack/react-router", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@tanstack/react-router")>()),
  useNavigate: () => state.navigate,
  Link: ({ children, onClick, search, to, ...rest }: { children: ReactNode; onClick?: () => void; search?: { general?: number }; to: string }) => (
    <a href={`${to}?general=${search?.general}`} onClick={(e) => { e.preventDefault(); onClick?.(); }} {...rest}>{children}</a>
  ),
}));
vi.mock("@/hooks/useDaemonStatus", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/hooks/useDaemonStatus")>()),
  useDaemonStatus: () => ({ daemons: state.daemons, activeDaemon: state.daemons[0], loading: false }),
}));
vi.mock("@/hooks/file-system-service-hooks_gen", () => {
  const list = async ({ path, daemonId }: { path: string; daemonId: string }) => {
    state.listed.push({ path, daemonId });
    if (path === "") {
      if (state.homeError) throw state.homeError;
      return { path: state.home, entries: [], daemonId };
    }
    const names = state.disk[path];
    if (!names) throw new ConnectError("path not found on this machine", Code.NotFound);
    return { path, entries: names.map((name) => ({ name })), daemonId };
  };
  const options = (req: { path: string; daemonId: string }, extra: object = {}) => ({
    queryKey: ["listDirectory", req.daemonId, req.path],
    queryFn: () => list(req),
    ...extra,
  });
  return {
    fileSystemServiceQueries: { listDirectory: options },
    useListDirectory: (req: { path: string; daemonId: string }, extra: { enabled?: boolean }) =>
      useQuery(options(req, { ...extra, retry: false, refetchInterval: false })),
  };
});
vi.mock("@/hooks/project-queries", () => ({
  useProjects: () => ({ projects: state.projects }),
  fetchProjects: vi.fn(async () => state.projects),
  createProjectWithResult: state.create,
}));
vi.mock("@/hooks/project-service-hooks_gen", () => ({
  useListProjectDaemons: () => ({ data: { projectDaemons: [] }, refetch: vi.fn(async () => ({ data: { projectDaemons: [] } })) }),
}));
vi.mock("@/hooks/useGitHubCredential", () => ({ useGitHubCredential: () => ({ hasToken: false }) }));
vi.mock("@/hooks/useMachineOrgs", () => ({
  useMachineOrgs: () => ({ multiOrg: false, orgOf: () => undefined, inActiveOrg: <T,>(machines: T[]) => machines }),
}));
vi.mock("@/lib/localMachine", () => ({ useLocalDaemonId: () => null }));
vi.mock("../../OnboardingFlow/useChatSetup", () => ({ useChatSetup: () => "connect-machine" }));
vi.mock("@/services/controlPlane/capabilities", () => ({ capabilities: { cloudDaemons: true } }));
vi.mock("@/store/openChat", () => ({ openNewChat: vi.fn() }));
vi.mock("@/store/projectStore", () => ({ useProjectStore: { getState: () => ({ setProjectFilter: vi.fn() }) } }));
vi.mock("@/lib/toast-manager", () => ({ toast: { success: vi.fn(), error: vi.fn(), loading: vi.fn(), dismiss: vi.fn(), info: vi.fn() } }));
vi.mock("../RepoSelector", () => ({ RepoSelector: () => null }));
vi.mock("../DirectoryPicker", () => ({
  DirectoryPicker: ({ isOpen, onSelect }: { isOpen: boolean; onSelect: (path: string) => void }) =>
    isOpen ? <button type="button" onClick={() => onSelect("/Users/sam/work")}>pick work</button> : null,
}));

import { useQuery } from "@tanstack/react-query";
import { useAddProjectDialogStore } from "@/store/addProjectDialogStore";
import { useCurrentMachineStore } from "@/store/currentMachineStore";
import { AddProjectDialog } from "../AddProjectDialog";

function machine(daemonId: string, extra: Partial<DaemonInfo> = {}) {
  return { daemonId, name: `${daemonId}-box`, daemonType: "self_hosted", status: DaemonStatus.ACTIVE, ...extra };
}

function open(method: "create" | null = "create") {
  act(() => useAddProjectDialogStore.getState().openAddProject(method ?? undefined));
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(<AddProjectDialog />, { wrapper: ({ children }) => <QueryClientProvider client={client}>{children}</QueryClientProvider> });
}

const location = () => screen.getByTestId("new-project-location");
const createButton = () => screen.getByTestId("new-project-create");
const typeName = (value: string) => fireEvent.change(screen.getByTestId("new-project-name"), { target: { value } });
const submit = () => act(async () => { fireEvent.submit(screen.getByTestId("new-project-form")); });
const sent = () => state.create.mock.calls[0]![0] as { name: string; path: string; daemon_id: string };

beforeEach(() => {
  state.daemons = [machine("laptop")];
  state.home = "/Users/sam";
  state.homeError = null;
  state.disk = {};
  state.projects = [];
  state.listed = [];
  state.navigate.mockReset();
  state.create.mockReset();
  state.create.mockImplementation(async (input: { daemon_id: string }) => ({
    project: { id: "p" }, attached: false, projectDaemon: { daemon_id: input.daemon_id },
  }));
  useCurrentMachineStore.setState({ daemonId: null });
  act(() => {
    useAddProjectDialogStore.getState().closeAddProject();
    useAddProjectDialogStore.getState().setDraftName("");
  });
});

describe("Add project", () => {
  it("offers New project first, with Start without a repo as a link underneath", () => {
    open(null);
    const tiles = screen.getByTestId("add-project-options").querySelectorAll("button");
    expect([...tiles].map((b) => b.getAttribute("data-testid"))).toEqual([
      "add-project-create", "add-project-open-folder", "add-project-clone", "add-project-no-checkout",
    ]);
    expect(screen.getByTestId("add-project-create")).toHaveAttribute("data-variant", "primary");
    fireEvent.click(screen.getByTestId("add-project-create"));
    expect(screen.getByRole("dialog", { name: "New project" })).toBeInTheDocument();
  });
});

describe("naming", () => {
  it("needs no name: it picks one, shows the folder, and Enter makes it", async () => {
    open();
    await waitFor(() => expect(location()).toHaveTextContent("Will be created in ~/Projects/my-app"));
    expect(screen.getByTestId("new-project-name")).toHaveFocus();
    await submit();
    await waitFor(() => expect(sent()).toMatchObject({ name: "my-app", path: "/Users/sam/Projects/my-app", daemon_id: "laptop" }));
    expect(useAddProjectDialogStore.getState().isOpen).toBe(false);
  });

  it("keeps the name as typed and makes a safe folder name from it", async () => {
    open();
    typeName("  Café Menu / v2! ");
    await waitFor(() => expect(location()).toHaveTextContent("~/Projects/cafe-menu-v2"));
    await submit();
    await waitFor(() => expect(sent()).toMatchObject({ name: "Café Menu / v2!", path: "/Users/sam/Projects/cafe-menu-v2" }));
  });
});

describe("a folder that is already there", () => {
  it("gets a number, whatever its case", async () => {
    state.disk["/Users/sam/Projects"] = ["Shop", "shop-2"];
    open();
    typeName("Shop");
    await waitFor(() => expect(location()).toHaveTextContent("~/Projects/shop-3"));
    await submit();
    await waitFor(() => expect(sent().path).toBe("/Users/sam/Projects/shop-3"));
  });

  it("is found on submit even when it appeared after the preview", async () => {
    state.disk["/Users/sam/Projects"] = [];
    open();
    await waitFor(() => expect(createButton()).toBeEnabled());
    state.disk["/Users/sam/Projects"] = ["my-app"];
    await submit();
    await waitFor(() => expect(sent().path).toBe("/Users/sam/Projects/my-app-2"));
  });

  it("tries the next name when the server says a project holds the path", async () => {
    state.create.mockRejectedValueOnce(new ConnectError("a project already exists at this path", Code.AlreadyExists));
    open();
    await waitFor(() => expect(createButton()).toBeEnabled());
    await submit();
    await waitFor(() => expect(state.create).toHaveBeenCalledTimes(2));
    expect(state.create.mock.calls[1]![0]).toMatchObject({ path: "/Users/sam/Projects/my-app-2" });
  });

  it("is refused when the person types its path", async () => {
    state.disk["/Users/sam"] = ["notes"];
    open();
    await waitFor(() => expect(createButton()).toBeEnabled());
    fireEvent.click(screen.getByTestId("new-project-change"));
    fireEvent.change(screen.getByTestId("new-project-path"), { target: { value: "~/notes/" } });
    await waitFor(() => expect(screen.getByRole("alert")).toHaveTextContent("That folder already exists"));
    expect(createButton()).toBeDisabled();
    await submit();
    expect(state.create).not.toHaveBeenCalled();
  });
});

describe("where it goes", () => {
  it("uses the projects folder on a cloud machine, without asking for its home", async () => {
    state.daemons = [machine("box", { daemonType: "managed" })];
    open();
    await waitFor(() => expect(createButton()).toBeEnabled());
    await submit();
    await waitFor(() => expect(sent().path).toBe("/home/workspace/projects/my-app"));
    expect(state.listed.map((l) => l.path)).not.toContain("");
  });

  it("warns about a colon in the folder's path, and still creates the project there", async () => {
    open();
    await waitFor(() => expect(createButton()).toBeEnabled());
    expect(screen.queryByTestId("new-project-colon")).toBeNull();
    fireEvent.click(screen.getByTestId("new-project-change"));
    fireEvent.change(screen.getByTestId("new-project-path"), { target: { value: "/Users/sam/a:b" } });
    expect(screen.getByTestId("new-project-colon")).toHaveTextContent("This path contains a colon");
    await waitFor(() => expect(createButton()).toBeEnabled());
    await submit();
    await waitFor(() => expect(sent().path).toBe("/Users/sam/a:b"));
  });

  it("writes a Windows path on a Windows machine, and refuses a path of the other kind", async () => {
    state.home = "C:\\Users\\sam";
    open();
    await waitFor(() => expect(createButton()).toBeEnabled());
    await submit();
    expect(screen.queryByTestId("new-project-colon")).toBeNull();
    await waitFor(() => expect(sent().path).toBe("C:\\Users\\sam\\Projects\\my-app"));
  });

  it("refuses a POSIX path typed for a Windows machine", async () => {
    state.home = "C:\\Users\\sam";
    open();
    await waitFor(() => expect(createButton()).toBeEnabled());
    fireEvent.click(screen.getByTestId("new-project-change"));
    fireEvent.change(screen.getByTestId("new-project-path"), { target: { value: "/home/sam/x" } });
    expect(screen.getByRole("alert")).toHaveTextContent("Enter a full folder path");
    expect(createButton()).toBeDisabled();
  });

  it("asks for a folder when the home folder can't be read, and never sends a cloud path", async () => {
    state.homeError = new ConnectError("permission denied", Code.Internal);
    open();
    await waitFor(() => expect(screen.getByRole("alert")).toHaveTextContent("couldn't read the home folder"));
    expect(createButton()).toBeDisabled();
    await submit();
    expect(state.create).not.toHaveBeenCalled();

    state.disk["/Users/sam/work"] = [];
    fireEvent.click(screen.getByRole("button", { name: "Browse…" }));
    fireEvent.click(screen.getByRole("button", { name: "pick work" }));
    await waitFor(() => expect(createButton()).toBeEnabled());
    await submit();
    await waitFor(() => expect(sent().path).toBe("/Users/sam/work/my-app"));
  });
});

describe("several machines", () => {
  beforeEach(() => {
    state.daemons = [machine("laptop", { isDefault: true }), machine("box", { daemonType: "managed" })];
  });

  it("starts on the machine the person is on, and lets them change it", async () => {
    useCurrentMachineStore.setState({ daemonId: "box" });
    open();
    expect(screen.getByTestId("machine-select")).toHaveValue("box");
    await waitFor(() => expect(location()).toHaveTextContent("~/projects/my-app"));
    fireEvent.change(screen.getByTestId("machine-select"), { target: { value: "laptop" } });
    await waitFor(() => expect(location()).toHaveTextContent("~/Projects/my-app"));
    await submit();
    await waitFor(() => expect(sent().daemon_id).toBe("laptop"));
  });

  it("says a machine is offline before anything is submitted", () => {
    state.daemons = [machine("laptop", { status: DaemonStatus.DISCONNECTED }), machine("box")];
    useCurrentMachineStore.setState({ daemonId: "laptop" });
    open();
    expect(screen.getByRole("alert")).toHaveTextContent("laptop-box is offline");
    expect(screen.getByRole("alert")).toHaveTextContent("choose another machine");
    expect(createButton()).toBeDisabled();
  });

  it("creates nothing on another machine when the chosen one leaves the list", async () => {
    useCurrentMachineStore.setState({ daemonId: "laptop" });
    const view = open();
    await waitFor(() => expect(location()).toHaveTextContent("~/Projects/my-app"));
    fireEvent.click(screen.getByTestId("new-project-change"));
    fireEvent.change(screen.getByTestId("new-project-path"), { target: { value: "/Users/sam/work/site" } });
    await waitFor(() => expect(createButton()).toBeEnabled());

    state.daemons = [machine("box", { daemonType: "managed" })];
    view.rerender(<AddProjectDialog />);
    expect(screen.getByRole("alert")).toHaveTextContent("laptop-box is no longer in your machines");
    expect(createButton()).toBeDisabled();
    await submit();
    expect(state.create).not.toHaveBeenCalled();

    // Choosing the other machine starts over on its own disk.
    fireEvent.change(screen.getByTestId("machine-select"), { target: { value: "box" } });
    await waitFor(() => expect(location()).toHaveTextContent("~/projects/my-app"));
    await submit();
    await waitFor(() => expect(sent().daemon_id).toBe("box"));
    expect(sent().path).not.toContain("/Users/sam");
  });
});

describe("no machine", () => {
  beforeEach(() => {
    state.daemons = [];
  });

  it("leads with connecting one, keeps the name, and creates nothing", () => {
    const view = open();
    typeName("Recipes");
    const connect = screen.getByTestId("new-project-connect-machine");
    expect(connect).toHaveAttribute("href", "/settings/machines");
    fireEvent.click(connect);
    expect(useAddProjectDialogStore.getState()).toMatchObject({ isOpen: false, draftName: "Recipes" });
    expect(state.create).not.toHaveBeenCalled();
    view.unmount();

    state.daemons = [machine("laptop")];
    open();
    expect(screen.getByTestId("new-project-name")).toHaveValue("Recipes");
  });

  it("offers a chat without a project as the way to start now", () => {
    open();
    const chat = screen.getByTestId("new-project-chat");
    expect(chat).toHaveAttribute("href", expect.stringContaining("general=1"));
    fireEvent.click(chat);
    expect(useAddProjectDialogStore.getState().isOpen).toBe(false);
  });

  it("makes a chat-only project only when asked, saying it stays chat-only", async () => {
    open();
    typeName("Ideas");
    expect(screen.getByText(/It stays chat-only; to build with files/)).toBeInTheDocument();
    fireEvent.click(screen.getByTestId("add-project-no-checkout"));
    expect(screen.getByTestId("add-project-no-checkout-name")).toHaveValue("Ideas");
    await act(async () => { fireEvent.click(screen.getByTestId("add-project-no-checkout-create")); });
    expect(sent()).toMatchObject({ name: "Ideas", path: "", no_checkout: true });
  });
});
