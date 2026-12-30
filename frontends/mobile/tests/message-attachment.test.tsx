import { expect, it, jest } from "@jest/globals";
import { act, create } from "react-test-renderer";
import { Image, Pressable, Text } from "react-native";
import { MessageAttachment } from "../src/components/message-attachment";
import { ChatSheet } from "../src/components/chat-sheet";
import { setSessionToken } from "../src/lib/auth/session-token";

jest.mock("../src/components/chat-sheet", () => ({
  ChatSheet: ({ children }: { children: React.ReactNode }) => children,
}));
const mockGet = jest.fn<(...args: any[]) => Promise<any>>();
jest.mock("../src/lib/connect", () => ({
  connectClient: () => ({ getAttachment: mockGet }),
  transportForIdentity: () => ({}),
}));

it("loads only when opened, retries errors, and discards image on close", async () => {
  mockGet.mockReset();
  mockGet.mockRejectedValueOnce(new Error("offline"));
  mockGet.mockResolvedValueOnce({
    attachment: { id: "image-id", mimeType: "image/png", url: "https://example.invalid" },
    content: new Uint8Array([1, 2, 3]),
  });
  let tree!: ReturnType<typeof create>;
  await act(async () => {
    tree = create(
      <MessageAttachment
        attachment={{ id: "image-id", filename: "photo.png", mimeType: "image/png" }}
      />,
    );
  });
  expect(mockGet).not.toHaveBeenCalled();
  await act(async () => {
    tree.root.findByProps({ accessibilityLabel: "View image photo.png" }).props.onPress();
  });
  expect(mockGet).toHaveBeenCalledWith(
    { id: "image-id" },
    expect.objectContaining({ signal: expect.anything() }),
  );
  expect(
    tree.root.findAllByType(Text).some((text) => text.props.children === "Could not load image."),
  ).toBe(true);
  await act(async () => {
    tree.root.findByProps({ accessibilityLabel: "Retry loading image" }).props.onPress();
  });
  expect(tree.root.findByType(Image).props.source.uri).toBe("data:image/png;base64,AQID");
  await act(async () => {
    tree.root.findByType(ChatSheet).props.onClose();
  });
  expect(tree.root.findAllByType(Image)).toHaveLength(0);
  act(() => tree.unmount());
});

it("does not display a stale response after account changes", async () => {
  mockGet.mockReset();
  let resolve!: (value: any) => void;
  mockGet.mockImplementation(
    () =>
      new Promise((r) => {
        resolve = r;
      }),
  );
  let tree!: ReturnType<typeof create>;
  await act(async () => {
    tree = create(
      <MessageAttachment attachment={{ id: "id", filename: "x", mimeType: "image/png" }} />,
    );
  });
  await act(async () => {
    tree.root.findByProps({ accessibilityLabel: "View image x" }).props.onPress();
  });
  await act(async () => {
    setSessionToken("different-account");
    resolve({ attachment: { mimeType: "image/png" }, content: new Uint8Array([1]) });
  });
  expect(tree.root.findAllByType(Image)).toHaveLength(0);
  expect(tree.root.findAllByType(ChatSheet)).toHaveLength(0);
  act(() => {
    tree.unmount();
    setSessionToken(null);
  });
});

it("leaves non-image attachments as non-interactive chips", async () => {
  mockGet.mockReset();
  let tree!: ReturnType<typeof create>;
  await act(async () => {
    tree = create(
      <MessageAttachment
        attachment={{ id: "id", filename: "doc.pdf", mimeType: "application/pdf" }}
      />,
    );
  });
  expect(tree.root.findAllByType(Pressable)).toHaveLength(0);
  expect(mockGet).not.toHaveBeenCalled();
  act(() => tree.unmount());
});
