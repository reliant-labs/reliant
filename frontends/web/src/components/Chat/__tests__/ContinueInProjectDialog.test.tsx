import { beforeEach, describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { DaemonStatus } from "@/gen/reliant/v1/daemon_registry_pb";
import { ProjectInstallState } from "@/gen/reliant/v1/project_pb";
import { ContinueInProjectDialog } from "../ContinueInProjectDialog";

const state = vi.hoisted(() => ({ mutate: vi.fn() }));
vi.mock("../../forge-ui/modal", () => ({ default: ({ children, footer, description }: { children: React.ReactNode; footer: React.ReactNode; description: string }) => <div>{description}{children}{footer}</div> }));
vi.mock("@/hooks/project-queries", () => ({ useProjects: () => ({ projects: [{ id: "p", name: "Project" }, { id: "n", name: "No checkout", no_checkout: true }, { id: "hidden", name: "Shared", viewer_access: true }], isLoading: false }) }));
vi.mock("@/hooks/chat-service-hooks_gen", () => ({ useContinueChatInProject: () => ({ mutateAsync: state.mutate, isPending: false }) }));
vi.mock("@/hooks/project-service-hooks_gen", () => ({ useListProjectDaemons: () => ({ data: { projectDaemons: [{ projectId: "p", daemonId: "d", daemonName: "Laptop", installState: ProjectInstallState.INSTALLED }, { projectId: "p", daemonId: "failed", daemonName: "Broken", installState: ProjectInstallState.FAILED }] } }) }));
vi.mock("@/hooks/useDaemonStatus", () => ({ useDaemonStatus: () => ({ daemons: [{ daemonId: "d", hostname: "laptop", status: DaemonStatus.DISCONNECTED }] }) }));
vi.mock("@/store/openChat", () => ({ openChat: vi.fn() }));

beforeEach(() => { state.mutate.mockReset(); state.mutate.mockRejectedValue(new Error("retry")); });
const show = (currentProjectId?: string) => render(<ContinueInProjectDialog chatId="chat" open onClose={vi.fn()} currentProjectId={currentProjectId} />);

describe("ContinueInProjectDialog", () => {
  it("preselects only selectable projects and explains the copy", () => {
    show("hidden");
    expect(screen.queryByText("Shared")).not.toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Create project chat" })).toBeDisabled();
    expect(screen.getByText(/nothing runs until you send a message/)).toBeInTheDocument();
  });
  it("sends the chosen installed sandbox and changes retry IDs with placement", async () => {
    show("p");
    const select = screen.getByLabelText("Sandbox");
    expect(screen.getByRole("option", { name: /Laptop · offline/ })).toBeInTheDocument();
    expect(screen.queryByRole("option", { name: /Broken/ })).not.toBeInTheDocument();
    fireEvent.change(select, { target: { value: "d" } });
    fireEvent.click(screen.getByRole("button", { name: "Create project chat" }));
    await waitFor(() => expect(state.mutate).toHaveBeenCalledTimes(1));
    const first = state.mutate.mock.calls[0][0];
    expect(first).toMatchObject({ projectId: "p", daemonId: "d" });
    fireEvent.click(screen.getByRole("button", { name: "Create project chat" }));
    await waitFor(() => expect(state.mutate).toHaveBeenCalledTimes(2));
    expect(state.mutate.mock.calls[1][0].continuationId).toBe(first.continuationId);
    fireEvent.change(select, { target: { value: "__no_machine__" } });
    fireEvent.click(screen.getByRole("button", { name: "Create project chat" }));
    await waitFor(() => expect(state.mutate).toHaveBeenCalledTimes(3));
    expect(state.mutate.mock.calls[2][0]).toMatchObject({ noMachine: true });
    expect(state.mutate.mock.calls[2][0].continuationId).not.toBe(first.continuationId);
    expect(state.mutate.mock.calls[2][0]).not.toHaveProperty("daemonId");
  });
  it("makes checkout-free projects explicitly sandbox-free", async () => {
    show("n");
    expect(screen.getByText(/this project has no checkout/)).toBeInTheDocument();
    expect(screen.queryByLabelText("Sandbox")).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Create project chat" }));
    await waitFor(() => expect(state.mutate).toHaveBeenCalled());
    expect(state.mutate.mock.calls[0][0]).not.toHaveProperty("daemonId");
  });
});
