// Copyright (c) 2026 Reliant Labs

import { create } from "@bufbuild/protobuf";
import { describe, expect, it, vi } from "vitest";
import {
  ChatActivity,
  ChatSchema,
  ContentBlockSchema,
  ContentBlockType,
  GetChatResponseSchema,
  ListChatsResponseSchema,
  ListMessagesResponseSchema,
  MessageRole,
  MessageSchema,
  PauseChatResponseSchema,
  SendMessageResponseSchema,
  StartChatResponseSchema,
} from "../../../gen/reliant/v1/chat_pb";
import { ListProjectsResponseSchema, ProjectSchema } from "../../../gen/reliant/v1/project_pb";
import { ListPendingQuestionsResponseSchema, QuestionInfoSchema } from "../../../gen/reliant/v1/question_pb";
import { TOOL_NAMES, VOICE_TOOL_DEFINITIONS, createVoiceTools, type VoiceToolClients } from "../voiceTools";

const chatA = create(ChatSchema, {
  id: "chat-a",
  title: "Fix the login bug",
  projectId: "p1",
  activity: ChatActivity.RUNNING,
  lastMessageAt: "2026-12-16T05:00:00Z",
});
const chatB = create(ChatSchema, {
  id: "chat-b",
  title: "Write release notes",
  projectId: "p2",
  activity: ChatActivity.AWAITING_INPUT,
  lastMessageAt: "2026-12-16T04:00:00Z",
});

function fakeClients() {
  const clients = {
    chat: {
      listChats: vi.fn(async () => create(ListChatsResponseSchema, { chats: [chatB, chatA] })),
      getChat: vi.fn(async (req: { chatId: string }) =>
        create(GetChatResponseSchema, { chat: req.chatId === "chat-b" ? chatB : chatA }),
      ),
      listMessages: vi.fn(async () =>
        create(ListMessagesResponseSchema, {
          messages: [
            create(MessageSchema, {
              role: MessageRole.USER,
              contentBlocks: [create(ContentBlockSchema, { type: ContentBlockType.TEXT, content: "Please fix it" })],
            }),
            create(MessageSchema, {
              role: MessageRole.ASSISTANT,
              contentBlocks: [
                create(ContentBlockSchema, { type: ContentBlockType.TOOL_CALL, toolName: "shell" }),
                create(ContentBlockSchema, { type: ContentBlockType.TEXT, content: "Fixed: the cookie was not refreshed." }),
              ],
            }),
          ],
        }),
      ),
      sendMessage: vi.fn(async () => create(SendMessageResponseSchema, {})),
      startChat: vi.fn(async () =>
        create(StartChatResponseSchema, { chat: create(ChatSchema, { id: "chat-new", title: "Add dark mode", projectId: "p1" }) }),
      ),
      pauseChat: vi.fn(async () => create(PauseChatResponseSchema, {})),
    },
    projects: {
      listProjects: vi.fn(async () =>
        create(ListProjectsResponseSchema, {
          projects: [
            create(ProjectSchema, { id: "p1", name: "reliant", lastActive: "2026-12-16T05:00:00Z" }),
            create(ProjectSchema, { id: "p2", name: "landing", lastActive: "2026-12-15T05:00:00Z" }),
          ],
        }),
      ),
    },
    questions: {
      listPendingQuestions: vi.fn(async () =>
        create(ListPendingQuestionsResponseSchema, {
          questions: [
            create(QuestionInfoSchema, {
              questionId: "q1",
              chatId: "chat-b",
              metadata: JSON.stringify({ type: "ask_user", questions: [{ question: "Which version?" }] }),
            }),
          ],
        }),
      ),
    },
  };
  return clients as typeof clients & VoiceToolClients;
}

describe("voice front-agent tools", () => {
  it("declares exactly the six light tools, side-effecting ones deferred to end of turn", () => {
    expect(VOICE_TOOL_DEFINITIONS.map((d) => d.name)).toEqual([...TOOL_NAMES]);
    const deferred = VOICE_TOOL_DEFINITIONS.filter((d) => d.defer_until_eot).map((d) => d.name);
    expect(deferred.sort()).toEqual(["send_message_to_chat", "start_work_chat", "stop_chat"]);
  });

  it("list_recent_chats → ChatService.ListChats (+ ListProjects for names), newest first", async () => {
    const c = fakeClients();
    const out = JSON.parse(await createVoiceTools(c).run("list_recent_chats", '{"limit":5}'));
    expect(c.chat.listChats).toHaveBeenCalledTimes(1);
    expect(c.projects.listProjects).toHaveBeenCalled();
    expect(out.chats.map((x: { id: string }) => x.id)).toEqual(["chat-a", "chat-b"]);
    expect(out.chats[0]).toMatchObject({ title: "Fix the login bug", project: "reliant", state: "working" });
  });

  it("get_chat_status → GetChat + ListMessages, and ListPendingQuestions when it awaits input", async () => {
    const c = fakeClients();
    const out = JSON.parse(await createVoiceTools(c).run("get_chat_status", '{"chat":"release notes"}'));
    expect(c.chat.getChat).toHaveBeenCalledWith({ chatId: "chat-b" });
    expect(c.chat.listMessages).toHaveBeenCalledWith(expect.objectContaining({ chatId: "chat-b" }));
    expect(c.questions.listPendingQuestions).toHaveBeenCalledWith({ chatId: "chat-b" });
    expect(out.state).toBe("waiting for the user's answer");
    expect(out.waiting_on).toEqual(["Which version?"]);
    expect(out.latest.at(-1)).toEqual({ from: "assistant", text: "Fixed: the cookie was not refreshed." });
  });

  it("list_pending_questions → QuestionService.ListPendingQuestions", async () => {
    const c = fakeClients();
    const out = JSON.parse(await createVoiceTools(c).run("list_pending_questions", "{}"));
    expect(c.questions.listPendingQuestions).toHaveBeenCalledWith({});
    expect(out.questions).toEqual([expect.objectContaining({ chat: "Write release notes", question: "Which version?" })]);
  });

  it("send_message_to_chat → ChatService.SendMessage as a user message", async () => {
    const c = fakeClients();
    await createVoiceTools(c).run("send_message_to_chat", JSON.stringify({ chat: "chat-a", text: "also add a test" }));
    expect(c.chat.sendMessage).toHaveBeenCalledWith({
      chatId: "chat-a",
      messages: [{ role: MessageRole.USER, content: "also add a test" }],
    });
  });

  it("start_work_chat → ChatService.StartChat in the named project, and reports the chat to the watcher", async () => {
    const c = fakeClients();
    const started = vi.fn();
    const out = JSON.parse(
      await createVoiceTools(c, { onChatStarted: started, newId: () => "11111111-1111-4111-8111-111111111111" }).run(
        "start_work_chat",
        JSON.stringify({ goal: "Add dark mode to settings", project: "landing" }),
      ),
    );
    expect(c.chat.startChat).toHaveBeenCalledWith({
      projectId: "p2",
      title: "Add dark mode to settings",
      messages: [{ role: MessageRole.USER, content: "Add dark mode to settings" }],
      clientMessageId: "11111111-1111-4111-8111-111111111111",
    });
    expect(out).toMatchObject({ started: true, chat_id: "chat-new", project: "landing" });
    expect(started).toHaveBeenCalledWith({ id: "chat-new", title: "Add dark mode" });
  });

  it("start_work_chat with no project uses the most recently active chat's project", async () => {
    const c = fakeClients();
    await createVoiceTools(c).run("start_work_chat", JSON.stringify({ goal: "Investigate flaky test" }));
    expect(c.chat.startChat).toHaveBeenCalledWith(expect.objectContaining({ projectId: "p1" }));
  });

  it("stop_chat → ChatService.PauseChat", async () => {
    const c = fakeClients();
    await createVoiceTools(c).run("stop_chat", JSON.stringify({ chat: "login bug" }));
    expect(c.chat.pauseChat).toHaveBeenCalledWith({ chatId: "chat-a" });
  });

  it("answers an error the agent can speak instead of throwing", async () => {
    const c = fakeClients();
    c.chat.pauseChat.mockRejectedValueOnce(new Error("permission denied"));
    const tools = createVoiceTools(c);
    expect(JSON.parse(await tools.run("stop_chat", '{"chat":"chat-a"}'))).toEqual({ error: "permission denied" });
    expect(JSON.parse(await tools.run("stop_chat", '{"chat":"nothing like it"}')).error).toMatch(/No recent chat matches/);
    expect(JSON.parse(await tools.run("rm_rf", "{}")).error).toMatch(/Unknown tool/);
    expect(JSON.parse(await tools.run("stop_chat", "{not json")).error).toMatch(/not valid JSON/);
  });
});
