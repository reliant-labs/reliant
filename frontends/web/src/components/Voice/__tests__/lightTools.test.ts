// Copyright (c) 2026 Reliant Labs

/** The call's tools as the server lists them: what is offered, who runs each, and what is refused after untrusted text. */

import { create, type MessageInitShape } from "@bufbuild/protobuf";
import { Code, ConnectError } from "@connectrpc/connect";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { LightToolClass, LightToolRunner, LightToolSchema, ListLightToolsResponseSchema, RunLightToolResponseSchema } from "../../../gen/reliant/v1/light_tool_pb";
import { createLightTools, type ClientTool, type LightToolClient } from "../lightTools";

const { READ, UNTRUSTED_READ, ACTION } = LightToolClass;
const { SERVER, CLIENT } = LightToolRunner;

const tool = (name: string, cls: LightToolClass, runner: LightToolRunner, extra: MessageInitShape<typeof LightToolSchema> = {}) =>
  create(LightToolSchema, { name, description: `about ${name}`, parametersJson: '{"type":"object"}', class: cls, runner, displayName: `Use ${name}`, withheldAfterUntrusted: cls === ACTION, ...extra });

const LIST = [
  tool("find_chats", UNTRUSTED_READ, CLIENT),
  tool("send_to_chat", ACTION, CLIENT),
  tool("web_search", UNTRUSTED_READ, SERVER, { withheldAfterUntrusted: true }),
  tool("gmail_search", UNTRUSTED_READ, SERVER, { app: "gmail" }),
];

function setup(opts: { tools?: typeof LIST; list?: LightToolClient["listLightTools"]; chatId?: () => Promise<string>; client?: Record<string, ClientTool>; listTimeoutMs?: number; shared?: () => Promise<boolean>; readsChat?: boolean } = {}) {
  const runLightTool = vi.fn(async (_req: { chatId?: string; name?: string; argumentsJson?: string }) => create(RunLightToolResponseSchema, { content: "server says", class: UNTRUSTED_READ }));
  const send = vi.fn(async () => ({ content: "sent" }));
  const tools = createLightTools({
    light: {
      listLightTools: opts.list ?? (async () => create(ListLightToolsResponseSchema, { tools: opts.tools ?? LIST, instructions: "<how>", untrustedNotice: "<notice>" })),
      runLightTool,
    } as unknown as LightToolClient,
    chatId: opts.chatId ?? (async () => "chat-1"),
    client: opts.client ?? { find_chats: async () => ({ content: "found" }), send_to_chat: send },
    fallback: [{ name: "spawn", description: "the app's own", parameters: {} }],
    listTimeoutMs: opts.listTimeoutMs,
    shared: opts.shared ?? (async () => false),
    readsChat: opts.readsChat,
  });
  tools.personSpoke(); // as the first turn of a call does
  return { tools, runLightTool, send };
}
const names = async (t: ReturnType<typeof setup>) => (await t.tools.prepare()).definitions.map((d) => d.name);

describe("light tools", () => {
  it("passes on what the server says of the person, and nothing from a server that says nothing", async () => {
    const told = setup({ list: async () => create(ListLightToolsResponseSchema, { tools: LIST, context: "<rules>" }) });
    expect((await told.tools.prepare()).context).toBe("<rules>");
    expect((await setup().tools.prepare()).context).toBe("");
  });

  it.each([
    ["shared", async () => true],
    ["unknown", async () => { throw new Error("down"); }],
    ["unanswered", () => new Promise<boolean>(() => undefined)],
  ])("discards private context when the audience is %s, but keeps explicitly shared-safe context", async (_audience, shared) => {
    for (const seenByOthers of [false, true]) {
      const context = seenByOthers ? "<project rules>" : "<global reliant.md and personal facts>";
      const t = setup({
        list: async () => create(ListLightToolsResponseSchema, { tools: LIST, seenByOthers, context }),
        shared,
        listTimeoutMs: 5,
      });
      expect((await t.tools.prepare()).context).toBe(seenByOthers ? context : "");
    }
  });

  it("offers the server's list in its order, with its words, and its instructions", async () => {
    const { definitions, instructions } = await setup().tools.prepare();
    expect(definitions.map((d) => d.name)).toEqual(LIST.map((t) => t.name));
    expect(definitions[1]).toEqual({ name: "send_to_chat", description: "about send_to_chat", parameters: { type: "object" }, class: "action", withheldAfterUntrusted: true, displayName: "Use send_to_chat" });
    expect(instructions).toBe("<how>");
  });

  it("leaves out a client tool this app does not have, and a runner or schema it does not know", async () => {
    const t = setup({ tools: [...LIST, tool("brand_new", READ, CLIENT), tool("odd", READ, 99 as LightToolRunner), tool("bad", READ, SERVER, { parametersJson: "{" }), tool("toString", READ, CLIENT)] });
    expect(await names(t)).toEqual(LIST.map((x) => x.name));
  });

  it("treats a class it does not know as an action, withheld", async () => {
    const t = setup({ tools: [tool("mystery", 9 as LightToolClass, SERVER, { withheldAfterUntrusted: false })] });
    expect((await t.tools.prepare()).definitions[0]).toMatchObject({ class: "action", withheldAfterUntrusted: true });
  });

  it.each([
    ["an older server", { list: async () => Promise.reject(new ConnectError("no", Code.Unimplemented)) }],
    ["a list that does not come in time", { list: () => new Promise<never>(() => undefined), listTimeoutMs: 5 }],
    ["a chat that is still being created", { chatId: () => new Promise<never>(() => undefined), listTimeoutMs: 5 }],
  ])("%s leaves the app's own tools, and no instructions", async (_what, opts) => {
    const { definitions, instructions } = await setup(opts as never).tools.prepare();
    expect(definitions.map((d) => d.name)).toEqual(["spawn"]);
    expect(instructions).toBe("");
  });

  it("runs a server tool with the model's arguments as they came, and a client tool here", async () => {
    const t = setup();
    await t.tools.prepare();
    expect(await t.tools.run("gmail_search", '{"query": "from:anna"}')).toEqual({ content: "server says", isError: false, class: "untrusted_read" });
    expect(t.runLightTool.mock.calls[0][0]).toEqual({ chatId: "chat-1", name: "gmail_search", argumentsJson: '{"query": "from:anna"}' });
    // The server's own results already end with the notice; the app adds it to its own.
    expect(await t.tools.run("find_chats", "")).toEqual({ content: "found\n\n<notice>", isError: undefined, class: "untrusted_read" });
  });

  describe("in a chat other people can read", () => {
    const EVERYTHING = [
      ...["whats_waiting", "find_chats", "read_chat", "send_to_chat", "recall", "pr_status"].map((n) => tool(n, UNTRUSTED_READ, CLIENT)),
      tool("web_search", UNTRUSTED_READ, SERVER),
      tool("github_search", UNTRUSTED_READ, SERVER, { app: "github" }),
      tool("gmail_search", UNTRUSTED_READ, SERVER, { app: "gmail" }),
      tool("calendar_events", UNTRUSTED_READ, SERVER, { app: "google_calendar" }),
      tool("slack_read", UNTRUSTED_READ, SERVER, { app: "slack" }),
    ];
    const client = Object.fromEntries(EVERYTHING.filter((t) => t.runner === CLIENT).map((t) => [t.name, vi.fn(async () => ({ content: `ran ${t.name}` }))]));

    it("the person's mail, calendar, Slack, Inbox and other chats are not offered; the rest is", async () => {
      expect(await names(setup({ tools: EVERYTHING, client, shared: async () => true }))).toEqual(["read_chat", "recall", "pr_status", "web_search", "github_search"]);
      expect(await names(setup({ tools: EVERYTHING, client }))).toHaveLength(EVERYTHING.length);
    });

    it("read_chat reads the call's own chat and no other", async () => {
      const t = setup({ tools: EVERYTHING, client, shared: async () => true });
      await t.tools.prepare();
      expect((await t.tools.run("read_chat", '{"chat_id":"chat-1"}')).content).toContain("ran read_chat");
      client.read_chat.mockClear();
      const other = await t.tools.run("read_chat", '{"chat_id":"chat-2"}');
      expect(other).toMatchObject({ isError: true, class: "read" });
      expect(other.content).toContain("private call");
      expect(client.read_chat).not.toHaveBeenCalled();
    });

    it("shared during the call: what was offered before is refused, and nothing is looked up", async () => {
      let shared = false;
      const t = setup({ tools: EVERYTHING, client, shared: async () => shared });
      await t.tools.prepare();
      expect((await t.tools.run("gmail_search", "{}")).isError).toBeFalsy();
      shared = true;
      t.runLightTool.mockClear();
      client.whats_waiting.mockClear();
      for (const name of ["gmail_search", "calendar_events", "slack_read", "whats_waiting", "find_chats"]) expect((await t.tools.run(name, "{}")).content).toContain("Not looked up");
      expect(t.runLightTool).not.toHaveBeenCalled();
      expect(client.whats_waiting).not.toHaveBeenCalled();
      expect((await t.tools.run("web_search", "{}")).isError).toBeFalsy();
    });

    it("found shared during the call, the tools are listed again, and one no longer listed is refused, server's or app's", async () => {
      let shared = false;
      const kept = EVERYTHING.filter((t) => ["read_chat", "web_search"].includes(t.name));
      const list = vi.fn(async () => create(ListLightToolsResponseSchema, { tools: shared ? kept : EVERYTHING }));
      const t = setup({ list: list as unknown as LightToolClient["listLightTools"], client, shared: async () => shared });
      await t.tools.prepare();
      expect((await t.tools.run("recall", "{}")).content).toContain("ran recall");
      shared = true;
      expect((await t.tools.run("whats_waiting", "{}")).content).toContain("Not looked up");
      await vi.waitFor(() => expect(list).toHaveBeenCalledTimes(2));
      await vi.waitFor(async () => expect((await t.tools.run("recall", "{}")).content).toContain("Not looked up"));
      t.runLightTool.mockClear();
      expect((await t.tools.run("github_search", "{}")).content).toContain("Not looked up");
      expect(t.runLightTool).not.toHaveBeenCalled();
      expect((await t.tools.run("web_search", "{}")).isError).toBeFalsy();
      expect(list).toHaveBeenCalledTimes(2);
    });

    it("a second list that fails leaves the rest of the tools in place", async () => {
      let shared = false;
      const list = async () => (shared ? Promise.reject(new Error("down")) : create(ListLightToolsResponseSchema, { tools: EVERYTHING }));
      const t = setup({ list: list as unknown as LightToolClient["listLightTools"], client, shared: async () => shared });
      await t.tools.prepare();
      shared = true;
      for (let i = 0; i < 2; i++) expect((await t.tools.run("gmail_search", "{}")).content).toContain("Not looked up");
      expect((await t.tools.run("web_search", "{}")).isError).toBeFalsy();
    });

    it.each([
      ["whats_waiting", "{}"],
      ["find_chats", "{}"],
      ["read_chat", '{"chat_id":"chat-2"}'],
    ])("shared, or not to be told, while %s was read here: what it read is thrown away", async (name, args) => {
      for (const after of [async () => true, async () => Promise.reject(new Error("down"))]) {
        let shared: () => Promise<boolean> = async () => false;
        let answer!: () => void;
        const slow = { ...client, [name]: () => new Promise<{ content: string }>((r) => (answer = () => r({ content: "private words" }))) };
        const t = setup({ tools: EVERYTHING, client: slow, shared: () => shared() });
        await t.tools.prepare();
        const reading = t.tools.run(name, args);
        await vi.waitFor(() => expect(answer).toBeDefined());
        shared = after;
        answer();
        const result = await reading;
        expect(result).toMatchObject({ isError: true, class: "read" });
        expect(result.content).toContain("Not looked up");
        expect(result.content).not.toContain("private words");
      }
    });

    it("shared while a message was being sent: it was sent, and is said to be", async () => {
      let shared = false;
      const t = setup({ client: { find_chats: async () => ({ content: "" }), send_to_chat: async () => ((shared = true), { content: "sent" }) }, shared: async () => shared });
      await t.tools.prepare();
      expect(await t.tools.run("send_to_chat", "{}")).toMatchObject({ content: "sent" });
    });

    it("an answer about who reads the chat that never comes does not keep the call from starting", async () => {
      expect(await names(setup({ tools: EVERYTHING, client, shared: () => new Promise(() => undefined), listTimeoutMs: 5 }))).toEqual(["read_chat", "recall", "pr_status", "web_search", "github_search"]);
    });

    it("leaves saying why to the server when it says so itself, and to the app's prompt in a shared chat", async () => {
      const list = (async () => create(ListLightToolsResponseSchema, { tools: LIST, instructions: "<how>", seenByOthers: true })) as unknown as LightToolClient["listLightTools"];
      expect((await setup({ list, client, shared: async () => Promise.reject(new Error("down")) }).tools.prepare()).instructions).toBe("<how>");
      expect((await setup({ client, shared: async () => true }).tools.prepare()).instructions).toBe("<how>");
    });

    it("when it cannot be told who reads the chat, nothing personal is offered or looked up", async () => {
      let ok = false;
      const shared = async () => (ok ? false : Promise.reject(new Error("down")));
      const t = setup({ tools: EVERYTHING, client, shared });
      const unknown = await t.tools.prepare();
      expect(unknown.definitions.map((d) => d.name)).not.toContain("gmail_search");
      expect(unknown.instructions).toMatch(/^<how>\n\nReliant could not check who else can read this chat/);
      ok = true;
      expect((await t.tools.prepare()).instructions).toBe("<how>");
      ok = false;
      expect((await t.tools.run("gmail_search", "{}")).content).toContain("could not check who else");
      expect(t.runLightTool).not.toHaveBeenCalled();
    });
  });

  describe("on a call that is creating its chat", () => {
    /** The chat is created when the test says so. */
    function starting(list: LightToolClient["listLightTools"], over: { orgId?: string | null; client?: Record<string, ClientTool>; withoutChat?: Set<string>; shared?: () => Promise<boolean> } = {}) {
      let made!: (id: string) => void;
      let lost!: (err: Error) => void;
      let exists = false;
      const chat = new Promise<string>((resolve, reject) => {
        made = (id) => ((exists = true), resolve(id));
        lost = reject;
      });
      chat.catch(() => undefined);
      const runLightTool = vi.fn(async (_req: unknown) => create(RunLightToolResponseSchema, { content: "server says", class: UNTRUSTED_READ }));
      const send = vi.fn(async () => ({ content: "sent" }));
      const shared = vi.fn(over.shared ?? (async () => (await chat) !== "chat-1"));
      const tools = createLightTools({
        light: { listLightTools: list, runLightTool } as unknown as LightToolClient,
        chatId: () => chat,
        client: over.client ?? { find_chats: async () => ({ content: "found" }), send_to_chat: send },
        fallback: [],
        shared,
        newChat: { projectId: "p1", orgId: over.orgId === undefined ? "o1" : over.orgId, exists: () => exists },
        withoutChat: over.withoutChat,
      });
      return { tools, made, lost, runLightTool, send, shared };
    }
    const listed = () => create(ListLightToolsResponseSchema, { tools: LIST, instructions: "<how>", untrustedNotice: "<notice>" });

    beforeEach(() => void vi.useFakeTimers());
    afterEach(() => void vi.useRealTimers());

    it("lists by project and organization at once, asking nothing of the chat; a later connection lists by the chat", async () => {
      const list = vi.fn(async (_req: unknown) => listed());
      const t = starting(list as never);
      expect((await t.tools.prepare()).definitions.map((d) => d.name)).toEqual(LIST.map((x) => x.name));
      expect(list.mock.calls.map(([req]) => req)).toEqual([{ projectId: "p1", orgId: "o1" }]);
      expect(t.shared).not.toHaveBeenCalled();
      t.made("chat-1");
      await t.tools.prepare();
      expect(list.mock.calls.at(-1)![0]).toEqual({ chatId: "chat-1" });
      expect(t.shared).toHaveBeenCalledTimes(1);
    });

    it("a new chat's list comes with the server's words alone; listed by the chat, not being able to tell who reads it is said", async () => {
      const t = starting((async () => listed()) as never, { shared: async () => Promise.reject(new Error("down")) });
      expect((await t.tools.prepare()).instructions).toBe("<how>");
      t.made("chat-1");
      expect((await t.tools.prepare()).instructions).toContain("could not check who else can read this chat");
    });

    it.each([Code.InvalidArgument, Code.Unimplemented, Code.NotFound, Code.Internal])("on error %s it lists by the chat once that exists, as before", async (code) => {
      const list = vi.fn(async (req: { chatId?: string }) => {
        if (!req.chatId) throw new ConnectError("no", code);
        return listed();
      });
      const t = starting(list as never);
      const prepared = t.tools.prepare();
      await vi.advanceTimersByTimeAsync(0);
      expect(list).toHaveBeenCalledTimes(1);
      t.made("chat-1");
      expect((await prepared).definitions).toHaveLength(LIST.length);
      expect(list.mock.calls.map(([r]) => r)).toEqual([{ projectId: "p1", orgId: "o1" }, { chatId: "chat-1" }]);
    });

    it("a project list that never answers is given up after 4 s; an organization not known is not guessed", async () => {
      const list = vi.fn((req: { chatId?: string }) => (req.chatId ? Promise.resolve(listed()) : new Promise(() => undefined)));
      const t = starting(list as never);
      const prepared = t.tools.prepare();
      t.made("chat-1");
      await vi.advanceTimersByTimeAsync(4_000);
      expect((await prepared).definitions).toHaveLength(LIST.length);

      const unknown = vi.fn(async (_req: unknown) => listed());
      const u = starting(unknown as never, { orgId: null });
      u.made("chat-1");
      await u.tools.prepare();
      expect(unknown.mock.calls.map(([r]) => r)).toEqual([{ chatId: "chat-1" }]);
    });

    it("a tool called first runs once the chat exists, and still asks who can read it", async () => {
      const t = starting((async () => listed()) as never);
      await t.tools.prepare();
      t.tools.personSpoke();
      const found = t.tools.run("gmail_search", "{}");
      await vi.advanceTimersByTimeAsync(2_000);
      expect(t.runLightTool).not.toHaveBeenCalled();
      t.made("chat-1");
      expect((await found).content).toBe("server says");
      expect(t.runLightTool).toHaveBeenCalledTimes(1);
      expect(t.shared).toHaveBeenCalledTimes(1);

      const s = starting((async () => listed()) as never, { shared: async () => true });
      await s.tools.prepare();
      s.made("chat-1");
      expect((await s.tools.run("gmail_search", "{}")).content).toContain("other people can read this chat");
      expect(s.runLightTool).not.toHaveBeenCalled();
    });

    it("says plainly that nothing was done when the chat is late or could not be made, and never does it later", async () => {
      const t = starting((async () => listed()) as never);
      await t.tools.prepare();
      t.tools.personSpoke();
      const late = t.tools.run("send_to_chat", "{}");
      await vi.advanceTimersByTimeAsync(5_000);
      expect(await late).toMatchObject({ isError: true, content: expect.stringContaining("still being created") });
      t.made("chat-1");
      await vi.advanceTimersByTimeAsync(20_000);
      expect(t.send).not.toHaveBeenCalled();
      expect((await t.tools.run("send_to_chat", "{}")).content).toBe("sent");

      const f = starting((async () => listed()) as never);
      await f.tools.prepare();
      f.tools.personSpoke();
      f.lost(new Error("no"));
      expect(await f.tools.run("send_to_chat", "{}")).toMatchObject({ isError: true, content: expect.stringContaining("could not be created") });
      expect(f.send).not.toHaveBeenCalled();
    });

    it("a tool that needs no chat does not wait for it", async () => {
      const t = starting((async () => create(ListLightToolsResponseSchema, { tools: [tool("pr_status", UNTRUSTED_READ, CLIENT)] })) as never, { client: { pr_status: async () => ({ content: "open" }) }, withoutChat: new Set(["pr_status"]) });
      await t.tools.prepare();
      expect((await t.tools.run("pr_status", "{}")).content).toContain("open");
    });
  });

  it("answers inside the voice server's 20 s: a lookup as failed, an action as not confirmed; a lookup that never arrived withholds nothing", async () => {
    vi.useFakeTimers();
    try {
      let answer!: (r: { content: string }) => void;
      const t = setup({ client: { find_chats: () => new Promise((r) => (answer = r)), send_to_chat: () => new Promise(() => undefined) } });
      await t.tools.prepare();
      const read = t.tools.run("find_chats", "{}");
      await vi.advanceTimersByTimeAsync(18_000);
      expect(await read).toMatchObject({ isError: true, content: expect.stringContaining("too long") });
      answer({ content: "found" });
      const act = t.tools.run("send_to_chat", "{}");
      await vi.advanceTimersByTimeAsync(18_000);
      const said = await act;
      expect(said.isError).toBeFalsy();
      expect(said.content).toContain("Not confirmed");
    } finally {
      vi.useRealTimers();
    }
  });

  describe("after untrusted text", () => {
    it("a call that starts with a view of its chat withholds actions until the person first speaks", async () => {
      const t = setup({ readsChat: true });
      await t.tools.prepare();
      expect((await t.tools.run("send_to_chat", "{}")).content).toContain("Not done");
      t.tools.personSpoke();
      expect((await t.tools.run("send_to_chat", "{}")).content).toBe("sent");
    });

    it.each(["find_chats", "gmail_search"])("read with %s, everything withheld is refused until the person speaks", async (reader) => {
      const t = setup();
      await t.tools.prepare();
      expect((await t.tools.run("send_to_chat", "{}")).content).toBe("sent"); // nothing was read yet
      await t.tools.run(reader, "{}");
      t.runLightTool.mockClear();
      t.send.mockClear();
      for (const name of ["send_to_chat", "web_search"]) {
        const refused = await t.tools.run(name, "{}");
        expect(refused).toMatchObject({ isError: true, class: "read" });
        expect(refused.content).toContain("Not done");
      }
      expect(t.send).not.toHaveBeenCalled();
      expect(t.runLightTool).not.toHaveBeenCalled();
      expect((await t.tools.run("find_chats", "{}")).isError).toBeFalsy(); // reading on is fine
      t.tools.personSpoke();
      expect((await t.tools.run("send_to_chat", "{}")).content).toBe("sent");
    });

    it("an unasked update that quotes others withholds them too, and so does the start of a call", async () => {
      const t = setup();
      await t.tools.prepare();
      t.tools.untrustedText();
      for (const name of ["send_to_chat", "web_search"]) expect((await t.tools.run(name, "{}")).content).toContain("Not done");
      await t.tools.prepare(); // a reconnect
      expect((await t.tools.run("send_to_chat", "{}")).content).toContain("Not done");
      expect(t.send).not.toHaveBeenCalled();
      t.tools.personSpoke();
      expect((await t.tools.run("send_to_chat", "{}")).content).toBe("sent");

      const fresh = createLightTools({ chatId: async () => "chat-1", client: { spawn: t.send }, fallback: [{ name: "spawn", description: "", parameters: {}, class: "action", withheldAfterUntrusted: true }], shared: async () => false });
      await fresh.prepare();
      expect((await fresh.run("spawn", "{}")).content).toContain("Not done");
    });

    it("an error in Reliant's own words withholds nothing", async () => {
      const t = setup();
      await t.tools.prepare();
      t.runLightTool.mockResolvedValueOnce(create(RunLightToolResponseSchema, { content: "Gmail is not connected.", isError: true, class: READ }));
      await t.tools.run("gmail_search", "{}");
      expect((await t.tools.run("send_to_chat", "{}")).content).toBe("sent");
    });

    it("a result that arrives after the person spoke again withholds all the same, until they speak once more", async () => {
      let answer!: () => void;
      const t = setup({ client: { find_chats: () => new Promise((r) => (answer = () => r({ content: "found" }))), send_to_chat: async () => ({ content: "sent" }) } });
      await t.tools.prepare();
      const late = t.tools.run("find_chats", "{}");
      t.tools.personSpoke();
      await vi.waitFor(() => expect(answer).toBeDefined());
      answer();
      await late;
      expect((await t.tools.run("send_to_chat", "{}")).content).toContain("Not done");
      t.tools.personSpoke();
      expect((await t.tools.run("send_to_chat", "{}")).content).toBe("sent");
    });

    it("listing the tools again, as a reconnect does, does not lift it", async () => {
      const t = setup();
      await t.tools.prepare();
      await t.tools.run("find_chats", "{}");
      await t.tools.prepare();
      expect((await t.tools.run("send_to_chat", "{}")).isError).toBe(true);
    });
  });

  it("answers bad arguments, an unknown tool and a failed call as errors the model can relay", async () => {
    const t = setup({ client: { find_chats: async () => Promise.reject(new ConnectError("no such chat", Code.NotFound)), send_to_chat: async () => ({ content: "" }) } });
    await t.tools.prepare();
    expect((await t.tools.run("find_chats", "{nope")).content).toContain("not valid JSON");
    expect((await t.tools.run("find_chats", "[]")).content).toContain("not a JSON object");
    expect((await t.tools.run("rm_rf", "{}")).content).toContain("Unknown tool");
    expect(JSON.parse((await t.tools.run("find_chats", "{}")).content)).toEqual({ error: "no such chat" });
    t.runLightTool.mockRejectedValueOnce(new ConnectError("slow", Code.DeadlineExceeded));
    expect((await t.tools.run("gmail_search", "{}")).content).toContain("too long");
  });
});
