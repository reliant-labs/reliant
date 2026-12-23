// Copyright (c) 2026 Reliant Labs

/** The call's tools as the server lists them: what is offered, who runs each, and what is refused after untrusted text. */

import { create, type MessageInitShape } from "@bufbuild/protobuf";
import { Code, ConnectError } from "@connectrpc/connect";
import { describe, expect, it, vi } from "vitest";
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
  tool("gmail_search", UNTRUSTED_READ, SERVER),
];

function setup(opts: { tools?: typeof LIST; list?: LightToolClient["listLightTools"]; chatId?: () => Promise<string>; client?: Record<string, ClientTool>; listTimeoutMs?: number } = {}) {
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
  });
  return { tools, runLightTool, send };
}
const names = async (t: ReturnType<typeof setup>) => (await t.tools.prepare()).definitions.map((d) => d.name);

describe("light tools", () => {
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

  describe("after untrusted text", () => {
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

    it("an error in Reliant's own words withholds nothing", async () => {
      const t = setup();
      await t.tools.prepare();
      t.runLightTool.mockResolvedValueOnce(create(RunLightToolResponseSchema, { content: "Gmail is not connected.", isError: true, class: READ }));
      await t.tools.run("gmail_search", "{}");
      expect((await t.tools.run("send_to_chat", "{}")).content).toBe("sent");
    });

    it("a result that arrives after the person spoke again does not withhold what they asked for", async () => {
      let answer!: () => void;
      const t = setup({ client: { find_chats: () => new Promise((r) => (answer = () => r({ content: "found" }))), send_to_chat: async () => ({ content: "sent" }) } });
      await t.tools.prepare();
      const late = t.tools.run("find_chats", "{}");
      t.tools.personSpoke();
      answer();
      await late;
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
