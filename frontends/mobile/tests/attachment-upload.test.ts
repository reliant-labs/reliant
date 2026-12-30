import { expect, it, jest } from "@jest/globals";
import { MAX_ATTACHMENT_BYTES, uploadPickedAttachment } from "../src/lib/attachments";

let mockSize = 3;
let mockBytes = new Uint8Array([1, 2, 3]);
const mockUpload = jest.fn<(request: unknown, options: unknown) => Promise<unknown>>();
jest.mock("expo-file-system", () => ({
  File: class {
    get size() {
      return mockSize;
    }
    async bytes() {
      return mockBytes;
    }
  },
}));
jest.mock("../src/lib/connect", () => ({
  transportForIdentity: () => ({}),
  connectClient: () => ({
    uploadAttachment: (request: unknown, options: unknown) => mockUpload(request, options),
  }),
}));
jest.mock("../src/gen/reliant/v1/attachment_pb", () => ({ AttachmentService: {} }));

it("uploads bytes through the authenticated client with org and inferred MIME fallback", async () => {
  mockSize = 3;
  mockBytes = new Uint8Array([1, 2, 3]);
  mockUpload.mockResolvedValueOnce({ attachment: { id: "id" } });
  await expect(uploadPickedAttachment({ uri: "file:///a", name: "a.txt" }, "org")).resolves.toBe(
    "id",
  );
  expect(mockUpload).toHaveBeenCalledWith(
    { filename: "a.txt", content: mockBytes, mimeType: "", orgId: "org" },
    { timeoutMs: 60000 },
  );
});

it("rejects oversized or empty files before upload, including mismatched metadata", async () => {
  mockUpload.mockClear();
  mockSize = MAX_ATTACHMENT_BYTES + 1;
  await expect(
    uploadPickedAttachment({ uri: "file:///a", name: "a.txt", size: 1 }),
  ).rejects.toThrow("50 MB");
  mockSize = 3;
  mockBytes = new Uint8Array();
  await expect(uploadPickedAttachment({ uri: "file:///a", name: "a.txt" })).rejects.toThrow(
    "empty",
  );
  expect(mockUpload).not.toHaveBeenCalled();
});
