import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { WorkflowState } from "@/gen/reliant/v1/chat_pb";
import { ContinueWithoutMachineButton } from "../NoMachine";

const branch = vi.fn();
const toast = vi.hoisted(() => ({ success: vi.fn(), error: vi.fn() }));

vi.mock("sonner", () => ({ toast }));
vi.mock("@/store/chatStore", () => ({
  useChatStore: Object.assign(vi.fn(), { getState: () => ({ branchChatWithoutMachine: branch }) }),
}));
vi.mock("../ConnectMachineDialog", () => ({ ConnectMachineDialog: () => null }));

beforeEach(() => {
  branch.mockReset();
  toast.success.mockReset();
  toast.error.mockReset();
});

function click() {
  render(<ContinueWithoutMachineButton chatId="chat-1" messageId="m-1" />);
  fireEvent.click(screen.getByTestId("continue-without-machine"));
}

describe("ContinueWithoutMachineButton", () => {
  it("says the new chat took up the unanswered message when the server started it", async () => {
    branch.mockResolvedValue({ chat: { id: "b", workflowState: WorkflowState.ACTIVE } });
    click();
    await waitFor(() => expect(toast.success).toHaveBeenCalled());
    expect(toast.success.mock.calls[0]![1].description).toContain("has taken up your last message");
    expect(branch).toHaveBeenCalledWith("chat-1", "m-1");
  });

  it("asks for a message when the new chat is idle", async () => {
    branch.mockResolvedValue({ chat: { id: "b", workflowState: WorkflowState.PENDING } });
    click();
    await waitFor(() => expect(toast.success).toHaveBeenCalled());
    expect(toast.success.mock.calls[0]![1].description).toContain("Send a message to carry on");
  });

  it("says why the new chat could not start, and how to try again", async () => {
    branch.mockResolvedValue({
      chat: { id: "b", workflowState: WorkflowState.PENDING },
      startError: "failed to start workflow",
    });
    click();
    await waitFor(() => expect(toast.error).toHaveBeenCalled());
    expect(toast.error.mock.calls[0]![0]).toBe("The new chat could not start");
    expect(toast.error.mock.calls[0]![1].description).toBe(
      "failed to start workflow. Your message is still here: choose Continue without machine to try again.",
    );
    expect(toast.success).not.toHaveBeenCalled();
  });

  it("asks once however often it is clicked while branching", () => {
    branch.mockReturnValue(new Promise(() => {}));
    click();
    fireEvent.click(screen.getByTestId("continue-without-machine"));
    expect(branch).toHaveBeenCalledOnce();
  });
});
