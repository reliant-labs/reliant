import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { GeneralConversationInput } from "../GeneralConversationInput";
import { useAttachmentStore } from "../../../store/attachmentStore";

const state = vi.hoisted(() => ({ coarse: false, uploadAttachment: vi.fn(), deleteAttachment: vi.fn(), typing: false, typeOnCall: vi.fn() }));
vi.mock("../useCoarsePointer", () => ({ useCoarsePointer: () => state.coarse }));
vi.mock("../../../store/globalDataStore", () => ({ useModels: () => ({ models: [], tiers: {}, loading: false, error: null }) }));
vi.mock("../../../hooks/attachment-queries", () => ({ uploadAttachment: state.uploadAttachment, deleteAttachment: state.deleteAttachment }));
vi.mock("../../Voice/VoiceMicButton", () => ({ VoiceMicButton: () => null }));
vi.mock("../../Voice/DictateButton", () => ({ DictateButton: () => <button data-testid="dictate">Mic</button> }));
vi.mock("../../Voice/ComposerCallBar", () => ({ ComposerCallBar: ({ chatId }: { chatId?: string }) => <div data-testid="call-bar" data-chat={chatId} />, useComposerOnCall: () => state.typing }));
vi.mock("../../Voice/voiceCallStore", () => ({ useVoiceCallStore: Object.assign((select: (s: unknown) => unknown) => select({}), { subscribe: () => () => undefined }), callActive: () => state.typing, takesTyping: () => state.typing, typeOnCall: state.typeOnCall }));
vi.mock("../ChatTextArea", () => ({ ChatTextArea: () => <textarea aria-label="Message" /> }));
vi.mock("../ChatActionButtons", () => ({ ComposerActionSlot: ({ onSend }: { onSend: () => void }) => <button onClick={onSend}>Send</button> }));
vi.mock("../ComposerModelName", () => ({ ComposerModelName: () => <>Auto</> }));
vi.mock("../settings/ModelSettingsPage", () => ({ ModelSettingsPage: ({ onChange }: { onChange: (v: unknown) => void }) => <button onClick={() => onChange({ id: "chosen" })}>Choose model</button> }));
vi.mock("../ComposerSheet", () => ({ ComposerSheet: ({ children }: { children: React.ReactNode }) => <div>{children}</div> }));
vi.mock("../AccountUsageChip", () => ({ useAccountUsageChip: () => null }));

beforeEach(() => {
  state.coarse = false;
  state.typing = false;
  state.uploadAttachment.mockReset();
  state.deleteAttachment.mockReset().mockResolvedValue(undefined);
  state.typeOnCall.mockReset();
  useAttachmentStore.getState().reset();
});

const attachment = { id: "attachment", filename: "notes.txt", size: 5, mime_type: "text/plain", url: "", attachment_type: "file_reference" as const };

describe("general conversation composer", () => {
  it("uploads dropped files in the conversation org, then sends without deleting their bytes", async () => {
    const file = new File(["notes"], "notes.txt");
    state.uploadAttachment.mockResolvedValue(attachment);
    const onSend = vi.fn().mockResolvedValue(true);
    render(<GeneralConversationInput draft="" onDraftChange={vi.fn()} onSend={onSend} sessionId="session" orgId="org" />);
    const box = screen.getByRole("textbox", { name: "Message" }).closest(".chat-input-container")!;
    fireEvent.dragEnter(box, { dataTransfer: { items: [{ kind: "file", type: "" }] } });
    fireEvent.drop(box, { dataTransfer: { files: [file] } });
    expect(await screen.findByRole("button", { name: "Preview notes.txt" })).toBeTruthy();
    expect(state.uploadAttachment).toHaveBeenCalledWith(file, "org");
    fireEvent.click(screen.getByRole("button", { name: "Send" }));
    await waitFor(() => expect(screen.queryByRole("button", { name: "Remove notes.txt" })).toBeNull());
    expect(onSend).toHaveBeenCalledWith(["attachment"], undefined);
    expect(state.deleteAttachment).not.toHaveBeenCalled();
  });

  it("does not queue unsupported files on a nonexistent machine", async () => {
    const invalid = new File(["archive"], "archive.zip", { type: "application/zip" });
    const valid = new File(["notes"], "notes.txt");
    state.uploadAttachment.mockResolvedValue(attachment);
    render(<GeneralConversationInput draft="" onDraftChange={vi.fn()} onSend={vi.fn()} sessionId="session" orgId="org" />);
    fireEvent.drop(screen.getByRole("textbox", { name: "Message" }), { dataTransfer: { files: [invalid, valid] } });
    expect(await screen.findByRole("button", { name: "Remove notes.txt" })).toBeTruthy();
    expect(state.uploadAttachment).toHaveBeenCalledTimes(1);
    expect(state.uploadAttachment).toHaveBeenCalledWith(valid, "org");
  });

  it("keeps an attachment on a failed send and accepts pasted files", async () => {
    const file = new File(["notes"], "notes.txt", { type: "text/plain" });
    state.uploadAttachment.mockResolvedValue(attachment);
    const onSend = vi.fn().mockResolvedValue(false);
    render(<GeneralConversationInput draft="" onDraftChange={vi.fn()} onSend={onSend} sessionId="session" orgId="org" />);
    fireEvent.paste(screen.getByRole("textbox", { name: "Message" }), { clipboardData: { files: [file] } });
    expect(await screen.findByRole("button", { name: "Remove notes.txt" })).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: "Send" }));
    await waitFor(() => expect(onSend).toHaveBeenCalledWith(["attachment"], undefined));
    expect(screen.getByRole("button", { name: "Remove notes.txt" })).toBeTruthy();
    expect(state.deleteAttachment).not.toHaveBeenCalled();
  });

  it("offers no call: a conversation begun by typing never becomes a call", () => {
    render(<GeneralConversationInput draft="" onDraftChange={vi.fn()} onSend={vi.fn()} sessionId="session" orgId="org" chatId="chat-1" />);
    expect(screen.getByTestId("dictate")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /voice call/i })).toBeNull();
  });

  it("routes plain typing to a call already in the conversation", async () => {
    state.typing = true;
    state.typeOnCall.mockReturnValue(true);
    const onDraftChange = vi.fn();
    const onSend = vi.fn();
    render(<GeneralConversationInput draft="Hello" onDraftChange={onDraftChange} onSend={onSend} sessionId="session" orgId="org" chatId="chat-1" busy />);
    expect(screen.getByTestId("call-bar")).toHaveAttribute("data-chat", "chat-1");
    fireEvent.click(screen.getByRole("button", { name: "Send" }));
    expect(state.typeOnCall).toHaveBeenCalledWith("chat-1", "Hello");
    expect(onDraftChange).toHaveBeenCalledWith("");
    expect(onSend).not.toHaveBeenCalled();
  });

  it("sends attachments to the conversation agent even while on a voice call", async () => {
    state.typing = true;
    state.typeOnCall.mockReturnValue(true);
    useAttachmentStore.setState({ attachments: new Map([["session", [attachment]]]) });
    const onSend = vi.fn().mockResolvedValue(true);
    render(<GeneralConversationInput draft="Read this" onDraftChange={vi.fn()} onSend={onSend} sessionId="session" orgId="org" chatId="chat-1" />);
    fireEvent.click(screen.getByRole("button", { name: "Send" }));
    await waitFor(() => expect(onSend).toHaveBeenCalledWith(["attachment"], undefined));
    expect(state.typeOnCall).not.toHaveBeenCalled();
    expect(state.deleteAttachment).not.toHaveBeenCalled();
  });

  it("selects a model inline and sends only model params", async () => {
    state.coarse = false;
    const onSend = vi.fn().mockResolvedValue(true);
    render(<GeneralConversationInput draft="Hello" onDraftChange={() => {}} onSend={onSend} sessionId="session" orgId="org" />);
    const pill = screen.getByRole("button", { name: "Model settings" });
    expect(pill).toHaveClass("rounded-full");
    expect(pill.closest(".composer-grid")).toContainElement(screen.getByRole("textbox", { name: "Message" }));
    fireEvent.click(pill);
    fireEvent.click(screen.getByRole("button", { name: "Choose model" }));
    fireEvent.click(screen.getByRole("button", { name: "Send" }));
    await waitFor(() => expect(onSend).toHaveBeenCalledWith(undefined, { model: { id: "chosen" } }));
  });

  it("offers model and attachment tiles in the options sheet on coarse pointers", () => {
    state.coarse = true;
    render(<GeneralConversationInput draft="" onDraftChange={() => {}} onSend={vi.fn()} sessionId="session" orgId="org" />);
    expect(screen.queryByRole("button", { name: "Model settings" })).toBeNull();
    fireEvent.click(screen.getByRole("button", { name: "Chat options" }));
    expect(screen.getByRole("button", { name: "Photos" })).toBeTruthy();
    expect(screen.getByRole("button", { name: "Camera" })).toBeTruthy();
    expect(screen.getByRole("button", { name: "Files" })).toBeTruthy();
    expect(screen.queryByText("Workflow")).toBeNull();
    expect(screen.queryByText("Prompts")).toBeNull();
    fireEvent.click(screen.getByTestId("options-model-row"));
    expect(screen.getByRole("button", { name: "Choose model" })).toBeTruthy();
  });
});
