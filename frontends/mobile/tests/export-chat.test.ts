import { beforeEach, expect, it, jest } from "@jest/globals";
import { Share } from "react-native";

import {
  ContentBlockType,
  MessageRole,
  ToolBodyMode,
  type Chat,
} from "../src/gen/reliant/v1/chat_pb";
import { chats } from "../src/lib/chats";
import { shareChatExport, writeChatExport } from "../src/lib/export-chat";

const mockFiles = new Map<string, string>();
jest.mock("../src/lib/chats", () => ({
  chats: { listMessages: jest.fn(), getContentBlockBodies: jest.fn(), getToolResult: jest.fn() },
}));
jest.mock("expo-file-system", () => {
  class MockFile {
    uri: string;
    constructor(folder: { uri: string }, name: string) {
      this.uri = `${folder.uri}/${name}`;
    }
    get exists() {
      return mockFiles.has(this.uri);
    }
    create() {
      mockFiles.set(this.uri, "");
    }
    async write(text: string) {
      mockFiles.set(this.uri, text);
    }
    delete() {
      mockFiles.delete(this.uri);
    }
  }
  class MockDirectory {
    uri: string;
    constructor(parent: string, name: string) {
      this.uri = `${parent}/${name}`;
    }
    get exists() {
      return [...mockFiles.keys()].some((uri) => uri.startsWith(this.uri));
    }
    create() {}
    delete() {
      mockFiles.clear();
    }
  }
  return { File: MockFile, Directory: MockDirectory, Paths: { cache: "file:///cache" } };
});

const listMessages = jest.mocked(chats.listMessages);
const getBodies = jest.mocked(chats.getContentBlockBodies);
const getToolResult = jest.mocked(chats.getToolResult);
const chat = {
  id: "chat-1",
  title: "Fix ../totals: now?",
  worktree: { branch: "feat/totals", name: "totals" },
} as unknown as Chat;
const signal = () => new AbortController().signal;
const messages = [
  {
    role: MessageRole.USER,
    createdAt: "2026-01-01T00:00:00Z",
    contentBlocks: [{ id: "t1", type: ContentBlockType.TEXT, content: "Fix the totals" }],
  },
  {
    role: MessageRole.ASSISTANT,
    createdAt: "2026-01-01T00:00:01Z",
    contentBlocks: [
      { id: "think", type: ContentBlockType.THINKING, content: "", bodyElided: true },
      {
        id: "call",
        type: ContentBlockType.TOOL_CALL,
        toolName: "write",
        input: '{"content":"SKELETON"}',
        bodyElided: true,
      },
    ],
  },
  {
    role: MessageRole.TOOL,
    createdAt: "2026-01-01T00:00:02Z",
    contentBlocks: [
      {
        id: "result",
        type: ContentBlockType.TOOL_RESULT,
        toolName: "write",
        content: "STUB",
        bodyElided: true,
        truncated: true,
        toolCallId: "c1",
      },
      {
        id: "preview",
        type: ContentBlockType.TOOL_RESULT,
        toolName: "shell",
        content: "PREVIEW",
        truncated: true,
        toolCallId: "c2",
      },
    ],
  },
];

beforeEach(() => {
  jest.clearAllMocks();
  mockFiles.clear();
  listMessages.mockResolvedValue({ messages, hasMore: false } as never);
  getBodies.mockResolvedValue({
    bodies: [
      { blockId: "call", input: '{"content":"WHOLE INPUT"}' },
      { blockId: "result", content: "WHOLE RESULT" },
    ],
    notFound: [],
    deferred: [],
  } as never);
  getToolResult.mockResolvedValue({ content: "WHOLE OUTPUT" } as never);
});

it("writes the whole conversation, with every tool body in full, under a safe name", async () => {
  const file = await writeChatExport(chat, signal());
  // No page size or cursor: the server answers with every message.
  expect(listMessages.mock.calls[0][0]).toEqual({
    chatId: "chat-1",
    toolBodies: ToolBodyMode.STUB,
  });
  expect(getBodies.mock.calls[0][0]).toMatchObject({ blockIds: ["call", "result"], full: true });
  expect(getToolResult.mock.calls.map(([request]) => request.toolCallId)).toEqual(["c2"]);
  expect(file.uri).toMatch(
    /^file:\/\/\/cache\/chat-exports\/Fix____totals__now__\d{4}-\d\d-\d\d\.md$/,
  );
  const text = mockFiles.get(file.uri)!;
  for (const part of [
    "# Fix ../totals: now?",
    "Workspace: feat/totals",
    "## User - ",
    "Fix the totals",
    "**Tool Call:** write",
    "WHOLE INPUT",
    "WHOLE RESULT",
    "WHOLE OUTPUT",
  ])
    expect(text).toContain(part);
  expect(text).not.toMatch(/SKELETON|STUB|PREVIEW/);
});

it.each([
  [
    "part of the conversation",
    () => listMessages.mockResolvedValue({ messages, hasMore: true } as never),
  ],
  [
    "a body the server cannot find",
    () =>
      getBodies.mockResolvedValue({
        bodies: [{ blockId: "call", input: "{}" }],
        notFound: ["result"],
        deferred: [],
      } as never),
  ],
  ["a failed result", () => getToolResult.mockRejectedValue(new Error("offline"))],
])("writes nothing over %s", async (_name, fail) => {
  fail();
  await expect(writeChatExport(chat, signal())).rejects.toThrow();
  expect(mockFiles.size).toBe(0);
});

it("writes nothing once cancelled", async () => {
  const stop = new AbortController();
  getToolResult.mockImplementation((async () => {
    stop.abort();
    return { content: "late" };
  }) as never);
  await expect(writeChatExport(chat, stop.signal)).rejects.toThrow("cancelled");
  expect(mockFiles.size).toBe(0);
});

it("shares the file, then deletes it whether or not it was shared", async () => {
  const share = jest.spyOn(Share, "share");
  share.mockImplementationOnce(async (content) => {
    expect(mockFiles.has((content as { url: string }).url)).toBe(true);
    return { action: "dismissedAction", activityType: undefined };
  });
  await shareChatExport(await writeChatExport(chat, signal()));
  expect(mockFiles.size).toBe(0);
  share.mockRejectedValueOnce(new Error("no sheet"));
  const file = await writeChatExport(chat, signal());
  await expect(shareChatExport(file)).rejects.toThrow("no sheet");
  expect(mockFiles.size).toBe(0);
});

it("keeps a very long title within a file name", async () => {
  const file = await writeChatExport({ ...chat, title: "a".repeat(400) }, signal());
  expect(file.uri.split("/").at(-1)!.length).toBeLessThan(200);
});
