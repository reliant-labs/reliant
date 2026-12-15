import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import { GeneralConversationInput } from "../GeneralConversationInput";

const state = vi.hoisted(() => ({ coarse: false }));
vi.mock("../useCoarsePointer", () => ({ useCoarsePointer: () => state.coarse }));
vi.mock("../../../store/globalDataStore", () => ({ useModels: () => ({ models: [], tiers: {}, loading: false, error: null }) }));
vi.mock("../../../store/attachmentStore", () => ({ useAttachmentStore: (selector: (s: unknown) => unknown) => selector({ attachFile: vi.fn(), removeAttachment: vi.fn(), attachments: new Map() }) }));
vi.mock("../useComposerUploads", () => ({ useComposerUploads: () => ({ uploads: [], hasPending: () => false, add: vi.fn() }) }));
vi.mock("../ChatTextArea", () => ({ ChatTextArea: () => <textarea aria-label="Message" /> }));
vi.mock("../ChatActionButtons", () => ({ ComposerActionSlot: ({ onSend }: { onSend: () => void }) => <button onClick={onSend}>Send</button> }));
vi.mock("../ComposerModelName", () => ({ ComposerModelName: () => <>Auto</> }));
vi.mock("../settings/ModelSettingsPage", () => ({ ModelSettingsPage: ({ onChange }: { onChange: (v: unknown) => void }) => <button onClick={() => onChange({ id: "chosen" })}>Choose model</button> }));
vi.mock("../ComposerSheet", () => ({ ComposerSheet: ({ children }: { children: React.ReactNode }) => <div>{children}</div> }));
vi.mock("../AccountUsageChip", () => ({ useAccountUsageChip: () => null }));

describe("general conversation composer", () => {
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
