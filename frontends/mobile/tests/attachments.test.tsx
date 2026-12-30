import { expect, it, jest } from "@jest/globals";
import { act, create } from "react-test-renderer";
import { useAttachments, type AttachmentControlsState } from "../src/lib/use-attachments";

const mockPick = jest.fn<() => Promise<unknown>>();
const mockUpload = jest.fn<() => Promise<string>>();
const mockDelete = jest.fn<(id: string) => Promise<void>>();
jest.mock("expo-document-picker", () => ({ getDocumentAsync: () => mockPick() }));
jest.mock("expo-image-picker", () => ({ launchImageLibraryAsync: () => mockPick() }));
jest.mock("../src/lib/attachments", () => ({
  uploadPickedAttachment: (...args: unknown[]) => mockUpload(...(args as [])),
  deleteUploadedAttachment: (id: string) => mockDelete(id),
}));

it("tracks a pending upload and deletes a removed in-flight attachment", async () => {
  let state!: AttachmentControlsState;
  let resolve!: (id: string) => void;
  mockPick.mockResolvedValueOnce({
    canceled: false,
    assets: [{ uri: "file:///a", name: "a.txt" }],
  });
  mockUpload.mockImplementationOnce(
    () =>
      new Promise((r) => {
        resolve = r;
      }),
  );
  mockDelete.mockResolvedValue(undefined);
  function Probe() {
    state = useAttachments("org");
    return null;
  }
  let tree!: ReturnType<typeof create>;
  await act(async () => {
    tree = create(<Probe />);
  });
  await act(async () => {
    await state.pickFiles();
  });
  expect(state.isPending).toBe(true);
  expect(state.attachmentIds).toEqual([]);
  await act(async () => {
    state.remove(state.attachments[0].key);
  });
  await act(async () => {
    resolve("uploaded-id");
    await Promise.resolve();
  });
  expect(state.attachments).toEqual([]);
  expect(mockDelete).toHaveBeenCalledWith("uploaded-id");
  act(() => tree.unmount());
});

it("exposes upload errors and keeps sent attachments on clear", async () => {
  let state!: AttachmentControlsState;
  mockPick.mockResolvedValue({ canceled: false, assets: [{ uri: "file:///a", name: "a.txt" }] });
  mockUpload.mockRejectedValueOnce(new Error("too large")).mockResolvedValueOnce("ready-id");
  function Probe() {
    state = useAttachments();
    return null;
  }
  let tree!: ReturnType<typeof create>;
  await act(async () => {
    tree = create(<Probe />);
  });
  await act(async () => {
    await state.pickFiles();
  });
  expect(state.hasErrors).toBe(true);
  expect(state.attachments[0].error).toBe("too large");
  await act(async () => {
    state.remove(state.attachments[0].key);
    await state.pickFiles();
  });
  expect(state.attachmentIds).toEqual(["ready-id"]);
  mockDelete.mockClear();
  act(() => state.clear());
  expect(state.attachments).toEqual([]);
  expect(mockDelete).not.toHaveBeenCalled();
  act(() => tree.unmount());
});

it("does not delete an attachment submitted to a send whose outcome is unknown", async () => {
  let state!: AttachmentControlsState;
  mockPick.mockResolvedValue({ canceled: false, assets: [{ uri: "file:///a", name: "a.txt" }] });
  mockUpload.mockResolvedValueOnce("submitted-id").mockResolvedValueOnce("draft-id");
  mockDelete.mockClear();
  function Probe() {
    state = useAttachments("org");
    return null;
  }
  let tree!: ReturnType<typeof create>;
  await act(async () => {
    tree = create(<Probe />);
  });
  await act(async () => {
    await state.pickFiles();
  });
  act(() => state.retain(state.attachmentIds));
  await act(async () => {
    await state.pickFiles();
  });
  act(() => state.discard());
  expect(mockDelete.mock.calls).toEqual([["draft-id"]]);
  act(() => tree.unmount());
});
