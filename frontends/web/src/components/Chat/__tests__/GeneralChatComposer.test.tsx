import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";

const startChat = vi.fn();
const selectChat = vi.fn();
vi.mock("@/store/chatStore", () => ({ useChatStore: { getState: () => ({ startChat, selectChat }) } }));
vi.mock("@tanstack/react-router", () => ({
  useNavigate: () => vi.fn(),
  Link: ({ to, children }: { to: string; children: React.ReactNode }) => <a href={to}>{children}</a>,
}));
vi.mock("@/store/activeOrgStore", () => {
  const state = { userId: "user", effectiveId: "org" };
  return { useActiveOrgStore: Object.assign((select: (state: unknown) => unknown) => select(state), { getState: () => state }) };
});
vi.mock("@/lib/orgScope", () => ({ getOrgScope: () => ({ orgId: "org" }) }));
vi.mock("@/store/openChat", () => ({ openNewChat: vi.fn() }));
vi.mock("../ChatInput", () => ({ ChatInput: ({ draft, onDraftChange, onSend }: { draft: string; onDraftChange: (text: string) => void; onSend: (ids?: string[], params?: Record<string, unknown>) => void }) => <><textarea aria-label="Message" value={draft} onChange={(event) => onDraftChange(event.target.value)} /><button aria-label="Send message" onClick={() => onSend()}>Send</button><button onClick={() => onSend(["attachment"], { model: { id: "chosen" } })}>Send selected</button></> }));
import { GeneralChatComposer } from "../GeneralChatComposer";

describe("GeneralChatComposer", () => {
  beforeEach(() => { startChat.mockReset(); selectChat.mockReset(); });
  it("starts without project or machine context", async () => {
    startChat.mockResolvedValue({ id: "general" });
    render(<GeneralChatComposer />);
    fireEvent.change(screen.getByLabelText("Message"), { target: { value: "Hello" } });
    fireEvent.click(screen.getByLabelText("Send message"));
    await waitFor(() => expect(startChat).toHaveBeenCalledWith(undefined, "Hello", undefined, undefined, undefined, undefined, undefined, { generalChat: true }));
    expect(selectChat).toHaveBeenCalledWith({ id: "general" }, { deferPersist: true });
  });
  it("passes only explicitly selected model and attachments on a general start", async () => {
    startChat.mockResolvedValue({ id: "general" });
    render(<GeneralChatComposer draftKey="model-start" />);
    fireEvent.change(screen.getByLabelText("Message"), { target: { value: "Hello" } });
    fireEvent.click(screen.getByText("Send selected"));
    await waitFor(() => expect(startChat).toHaveBeenCalledWith(undefined, "Hello", ["attachment"], { model: { id: "chosen" } }, undefined, undefined, undefined, { generalChat: true }));
  });
  it("passes model and attachments to a reply", async () => {
    const reply = vi.fn().mockResolvedValue(undefined);
    render(<GeneralChatComposer draftKey="reply" onReply={reply} />);
    fireEvent.change(screen.getByLabelText("Message"), { target: { value: "Follow up" } });
    fireEvent.click(screen.getByText("Send selected"));
    await waitFor(() => expect(reply).toHaveBeenCalledWith("Follow up", ["attachment"], { model: { id: "chosen" } }));
  });
  it("retains the draft when setup or send fails and after returning", async () => {
    startChat.mockRejectedValue(new Error("No API keys configured"));
    const { unmount } = render(<GeneralChatComposer draftKey="setup-test" />);
    fireEvent.change(screen.getByLabelText("Message"), { target: { value: "Keep this draft" } });
    fireEvent.click(screen.getByLabelText("Send message"));
    expect(await screen.findByRole("alert")).toHaveTextContent("No API keys configured");
    expect(screen.getByRole("link", { name: "AI provider settings" })).toHaveAttribute("href", "/settings/ai");
    expect(screen.getByLabelText("Message")).toHaveValue("Keep this draft");
    unmount();
    render(<GeneralChatComposer draftKey="setup-test" />);
    expect(screen.getByLabelText("Message")).toHaveValue("Keep this draft");
  });
});
