// @vitest-environment node
import { create } from "@bufbuild/protobuf";
import { describe, expect, it } from "vitest";
import { agentMailFixture } from "../../../../../../packages/app-core/test/agent-mail-fixture";
import {
  AgentMessageKind,
  MessageSenderSchema,
  ContentBlockType,
  DisplayStyle,
  MessageRole,
  MessageSchema,
  type Message,
} from "../../../gen/reliant/v1/chat_pb";

/** Message fields a fixture may override (a protobuf init, not a full message). */
type MessageExtra = Omit<Partial<Message>, "$typeName" | "$unknown">;
import type { ToolExecution } from "../../../lib/messageProcessor";
import {
  buildSimplifiedTimeline,
  createFoldKeys,
  createSegmentReader,
  isFoldableActivityMessage,
  isSurfacedMediaTool,
  type FoldKeys,
} from "./simplifiedTurns";

type Block = { t: string } | { think: string } | { call: string; tool?: string };
type Item =
  | { type: "message"; message: Message; workflow: { thread: string } }
  | { type: "thread-start" }
  | { type: "handoff" }
  | { type: "error" }
  | { type: "info" };

function msg(
  id: string,
  role: MessageRole,
  blocks: Block[],
  extra: MessageExtra = {},
): Message {
  return create(MessageSchema, {
    id,
    role,
    contentBlocks: blocks.map((b, index) =>
      "t" in b
        ? { id: `${id}-b${index}`, index, type: ContentBlockType.TEXT, content: b.t }
        : "think" in b
          ? { id: `${id}-b${index}`, index, type: ContentBlockType.THINKING, content: b.think }
          : {
            id: `${id}-b${index}`,
            index,
            type: ContentBlockType.TOOL_CALL,
            toolName: b.tool ?? "bash",
            toolCallId: b.call,
            input: "{}",
          },
    ),
    ...extra,
  });
}

const asst = (id: string, blocks: Block[], extra: MessageExtra = {}) =>
  msg(id, MessageRole.ASSISTANT, blocks, extra);

function row(message: Message, thread = "t1"): Item {
  return { type: "message", message, workflow: { thread } };
}

// Stands in for surfacedExecutions.ts: these tools stay on screen.
const SURFACED = new Set(["ask_user", "generate_image"]);

function build(items: Item[], isSurfaced: (execution: ToolExecution) => boolean = (e) => SURFACED.has(e.call.name)) {
  return buildSimplifiedTimeline(items, {
    segmentsOf: createSegmentReader(),
    workflowOf: (item) => item.workflow,
    isSurfaced,
  });
}

type Sliced = Extract<Item, { type: "message" }> & {
  slice?: { segmentIndexes: readonly number[]; role: string; chrome?: boolean; callIds?: readonly string[] };
  key?: string;
};

const calls = (ids: readonly string[] | undefined) => (ids ? `~${ids.join(",")}` : "");

/**
 * One line per row: `work:<key>[<message>:<segments>~<calls> ...]+<events>`,
 * `prose|surfaced:<message>:<segments>~<calls>` (`*` = carries the chrome,
 * `@key` = its own row key), or `msg:<message>` for a whole message.
 * `~<calls>` appears only when a row holds part of a tools segment.
 */
function summarize(out: ReturnType<typeof build>) {
  return out.map((o) => {
    if (o.type === "work") {
      const events = o.work.events?.length ? `+${o.work.events.map((e) => `${e.message.id}@${e.afterPart}`).join(",")}` : "";
      return `work:${o.work.key}[${o.work.parts
        .map((p) => `${p.message.id}:${p.segmentIndexes.join(",")}${calls(p.callIds)}`)
        .join(" ")}]${events}`;
    }
    if (o.type === "message") {
      const m = o as Sliced;
      if (!m.slice) return `msg:${m.message.id}`;
      return `${m.slice.role}:${m.message.id}:${m.slice.segmentIndexes.join(",")}${calls(m.slice.callIds)}${m.slice.chrome ? "*" : ""}${m.key ? `@${m.key}` : ""}`;
    }
    return o.type;
  });
}

const sender = (kind: AgentMessageKind) => create(MessageSenderSchema, { threadId: "child", kind });
const mail = (id: string, extra: MessageExtra = {}) =>
  row(msg(id, MessageRole.USER, [{ t: `report ${id}` }], { sender: sender(AgentMessageKind.MESSAGE), ...extra }));
const notice = (id = "notice", text = 'spawn "research" completed', extra: MessageExtra = {}) =>
  row(msg(id, MessageRole.SYSTEM, [{ t: text }], { displayStyle: DisplayStyle.INFO, ...extra }));

it.each(agentMailFixture)("classifies shared agent-mail boundary: $name", (fixture) => {
  const message = msg("mail", MessageRole.USER, [{ t: "report" }], {
    sender: create(MessageSenderSchema, { threadId: fixture.threadId, kind: fixture.kind as AgentMessageKind }),
    displayStyle: "warning" in fixture && fixture.warning ? DisplayStyle.WARNING : DisplayStyle.UNSPECIFIED,
    attachments: "attachment" in fixture && fixture.attachment ? create(MessageSchema, { attachments: [{ id: "file" }] }).attachments : [],
  });
  expect(isFoldableActivityMessage(message)).toBe(fixture.expected);
});

describe("buildSimplifiedTimeline", () => {
  it("never folds prose: a turn reads as its narration with the tool run folded between", () => {
    const user = row(msg("u1", MessageRole.USER, [{ t: "go" }]));
    const a1 = asst("a1", [{ t: "Looking" }, { call: "c1" }]);
    const a2 = asst("a2", [{ call: "c2" }]);
    const a3 = asst("a3", [{ t: "Done." }]);
    const items = [user, row(a1), row(a2), row(a3)];
    const out = build(items);
    expect(summarize(out)).toEqual(["msg:u1", "prose:a1:0*", "work:work-a1-1[a1:1 a2:0]", "msg:a3"]);
    // The text-only answer is the detailed row itself.
    expect(out[3]).toBe(items[3]);
    const work = out[2] as { workflow: { thread: string }; work: { thread: string } };
    expect(work.workflow).toEqual({ thread: "t1" });
    expect(work.work.thread).toBe("t1");
  });

  it("cuts one message into prose / work / prose, with the chrome on its last prose slice only", () => {
    const a1 = asst("a1", [{ call: "c1" }, { t: "intermediate" }, { call: "c2" }, { t: "final" }]);
    expect(summarize(build([row(a1)]))).toEqual([
      "work:work-a1-0[a1:0]",
      "prose:a1:1",
      "work:work-a1-2[a1:2]",
      "prose:a1:3*@a1:3",
    ]);
  });

  it("gives every row a distinct key", () => {
    const a1 = asst("a1", [{ t: "one" }, { call: "c1" }, { t: "two" }, { call: "c2" }, { t: "three" }]);
    const keys = build([row(a1)]).map((o) => (o.type === "work" ? o.work.key : ((o as Sliced).key ?? (o as Sliced).message.id)));
    expect(keys).toEqual(["a1", "work-a1-1", "a1:2", "work-a1-3", "a1:4"]);
    expect(new Set(keys).size).toBe(keys.length);
  });

  it("ends on the open run while a turn is still working", () => {
    const a1 = asst("a1", [{ t: "Checking" }, { call: "c1" }]);
    expect(summarize(build([row(a1)]))).toEqual(["prose:a1:0*", "work:work-a1-1[a1:1]"]);
  });

  it("emits text-only messages unchanged, by identity", () => {
    const items = [row(asst("a1", [{ t: "hi" }])), row(asst("a2", [{ t: "there" }]))];
    const out = build(items);
    expect(out).toHaveLength(2);
    expect(out[0]).toBe(items[0]);
    expect(out[1]).toBe(items[1]);
  });

  it("passes non-message items and user rows through by identity", () => {
    const items: Item[] = [
      { type: "thread-start" },
      row(msg("u1", MessageRole.USER, [{ t: "go" }])),
      { type: "info" },
    ];
    const out = build(items);
    expect(out.length).toBe(3);
    out.forEach((o, i) => expect(o).toBe(items[i]));
  });

  it("keeps the work key while the run grows at its end", () => {
    const a1 = asst("a1", [{ t: "Starting" }, { call: "c1" }]);
    const before = build([row(a1)]);
    const after = build([row(a1), row(asst("a2", [{ call: "c2" }])), row(asst("a3", [{ call: "c3" }]))]);
    expect(summarize(after)).toEqual(["prose:a1:0*", "work:work-a1-1[a1:1 a2:0 a3:0]"]);
    expect((before[1] as { work: { key: string } }).work.key).toBe((after[1] as { work: { key: string } }).work.key);
  });

  it("keeps a message's first prose row on the message's own key when it starts calling tools", () => {
    const streaming = row(asst("a1", [{ t: "Let me check" }]));
    expect(build([streaming])[0]).toBe(streaming);
    const out = build([row(asst("a1", [{ t: "Let me check" }, { call: "c1" }]))]);
    expect((out[0] as Sliced).key).toBeUndefined();
  });

  it("folds a blank assistant message into the open run, so the live fold stays last", () => {
    const out = build([row(asst("a1", [{ call: "c1" }])), row(asst("a2", [{ t: "  " }]))]);
    expect(summarize(out)).toEqual(["work:work-a1-0[a1:0 a2:0]"]);
    // With no run open it is left alone.
    const lone = row(asst("a3", [{ t: "  " }]));
    expect(build([lone])[0]).toBe(lone);
  });

  it("is stable across rebuilds", () => {
    const items = [row(asst("a1", [{ call: "c1" }])), row(asst("a2", [{ t: "ok" }]))];
    expect(summarize(build(items))).toEqual(summarize(build(items)));
    expect((build(items)[0] as { work: { key: string } }).work.key).toBe("work-a1-0");
  });

  describe("fold keys across rebuilds", () => {
    const buildWith = (items: Item[], foldKeys: FoldKeys) =>
      buildSimplifiedTimeline(items, {
        segmentsOf: createSegmentReader(),
        workflowOf: (item) => item.workflow,
        isSurfaced: (e) => SURFACED.has(e.call.name),
        foldKeys,
      });
    const workKeys = (out: ReturnType<typeof build>) => out.flatMap((o) => (o.type === "work" ? [o.work.key] : []));

    // The regression: a scroll-back page cut the run at the top in half, the
    // older page renamed its fold, the virtualizer could not re-find the
    // reader's row, and every page loaded the next with the reader at the top.
    it("keeps the key of a run whose older half a scroll-back page brings", () => {
      const foldKeys = createFoldKeys();
      const a1 = asst("a1", [{ t: "Looking" }, { call: "c1" }]);
      const a2 = asst("a2", [{ call: "c2" }]);
      const a3 = asst("a3", [{ t: "done" }]);
      expect(workKeys(buildWith([row(a2), row(a3)], foldKeys))).toEqual(["work-a2-0"]);

      const user = row(msg("u1", MessageRole.USER, [{ t: "go" }]));
      const withOlder = buildWith([user, row(a1), row(a2), row(a3)], foldKeys);
      expect(summarize(withOlder)).toEqual(["msg:u1", "prose:a1:0*", "work:work-a2-0[a1:1 a2:0]", "msg:a3"]);
    });

    it("keeps the key when the older half opens on mail", () => {
      const foldKeys = createFoldKeys();
      const a2 = asst("a2", [{ call: "c2" }]);
      expect(workKeys(buildWith([row(a2)], foldKeys))).toEqual(["work-a2-0"]);
      expect(summarize(buildWith([mail("m1"), row(a2)], foldKeys))).toEqual(["work:work-a2-0[a2:0]+m1@0"]);
    });

    it("names a fold of only new work afresh", () => {
      const foldKeys = createFoldKeys();
      const a1 = asst("a1", [{ call: "c1" }]);
      buildWith([row(a1)], foldKeys);
      const out = buildWith(
        [row(a1), row(msg("u2", MessageRole.USER, [{ t: "more" }])), row(asst("b1", [{ call: "c2" }]))],
        foldKeys,
      );
      expect(workKeys(out)).toEqual(["work-a1-0", "work-b1-0"]);
    });

    it("remembers per call, so a message feeding two folds keeps both keys", () => {
      const foldKeys = createFoldKeys();
      const a1 = asst("a1", [{ call: "c1" }, { t: "midway" }, { call: "c2" }]);
      expect(workKeys(buildWith([row(a1)], foldKeys))).toEqual(["work-a1-0", "work-a1-2"]);
      // An older page brings a0, whose call joins a1's first fold: that fold
      // keeps work-a1-0, and the second, of the same message, keeps work-a1-2.
      const a0 = asst("a0", [{ call: "c0" }]);
      expect(workKeys(buildWith([row(a0), row(a1)], foldKeys))).toEqual(["work-a1-0", "work-a1-2"]);
    });

    it("never gives two folds one key when a run splits in two", () => {
      const foldKeys = createFoldKeys();
      const a1 = asst("a1", [{ call: "c1" }]);
      const a2 = asst("a2", [{ call: "c2" }]);
      expect(workKeys(buildWith([row(a1), row(a2)], foldKeys))).toEqual(["work-a1-0"]);
      // A late error row lands between the two messages: two runs now.
      expect(workKeys(buildWith([row(a1), { type: "error" }, row(a2)], foldKeys))).toEqual(["work-a1-0", "work-a2-0"]);
    });

    it("suffixes a fresh key that a remembered one already took", () => {
      const foldKeys = createFoldKeys();
      const a1 = asst("a1", [{ call: "c1" }]);
      const a2 = asst("a2", [{ call: "c2" }]);
      // a2's call remembers work-a1-0; a run opening at a1 later must not reuse it.
      buildWith([row(a1), row(a2)], foldKeys);
      expect(workKeys(buildWith([row(a2), { type: "error" }, row(a1)], foldKeys))).toEqual([
        "work-a1-0",
        "work-a1-0~2",
      ]);
    });
  });

  describe("boundaries", () => {
    const work = (id: string) => row(asst(id, [{ call: `${id}-c` }, { t: `${id} text` }]));

    it.each([
      ["user message", row(msg("u", MessageRole.USER, [{ t: "x" }]))],
      ["thread-start", { type: "thread-start" } as Item],
      ["handoff", { type: "handoff" } as Item],
      ["error", { type: "error" } as Item],
      [
        "displayStyle message",
        row(asst("sys", [{ t: "compacted" }], { displayStyle: DisplayStyle.INFO })),
      ],
    ])("a %s ends the run", (_name, boundary) => {
      const tools = (id: string) => row(asst(id, [{ call: `${id}-c` }]));
      const out = build([tools("a1"), boundary, tools("a2")]);
      expect(summarize(out).filter((x) => x.startsWith("work:"))).toEqual([
        "work:work-a1-0[a1:0]",
        "work:work-a2-0[a2:0]",
      ]);
      expect(out[1]).toBe(boundary);
    });

    it("prose ends the run", () => {
      expect(summarize(build([work("a1"), work("a2")]))).toEqual([
        "work:work-a1-0[a1:0]",
        "prose:a1:1*",
        "work:work-a2-0[a2:0]",
        "prose:a2:1*",
      ]);
    });

    it("a thread switch ends the run", () => {
      const s = summarize(build([row(asst("a1", [{ call: "c" }])), row(asst("b1", [{ call: "c" }]), "t2")]));
      expect(s).toEqual(["work:work-a1-0[a1:0]", "work:work-b1-0[b1:0]"]);
    });
  });

  it("keeps two interleaved threads as separate runs", () => {
    const out = build([
      row(asst("a1", [{ call: "c1" }]), "t1"),
      row(asst("b1", [{ call: "c2" }]), "t2"),
      row(asst("a2", [{ t: "A done" }]), "t1"),
      row(asst("b2", [{ t: "B done" }]), "t2"),
    ]);
    expect(summarize(out)).toEqual([
      "work:work-a1-0[a1:0]",
      "work:work-b1-0[b1:0]",
      "msg:a2",
      "msg:b2",
    ]);
  });

  describe("agent mail and notices", () => {
    it("folds an orchestrator's alternating tool runs and sub-agent mail into one row", () => {
      const out = build([
        row(asst("a1", [{ call: "spawn-1" }])),
        mail("m1"),
        row(asst("a2", [{ call: "c2" }])),
        mail("m2"),
        mail("m3"),
        row(asst("a3", [{ call: "c3" }])),
        row(asst("a4", [{ t: "All three agents reported back." }])),
      ]);
      expect(summarize(out)).toEqual([
        "work:work-a1-0[a1:0 a2:0 a3:0]+m1@1,m2@2,m3@2",
        "msg:a4",
      ]);
    });

    it("folds two or more mail messages with no tool work between", () => {
      expect(summarize(build([mail("m1"), mail("m2"), notice("n1")]))).toEqual([
        "work:work-m1[]+m1@0,m2@0,n1@0",
      ]);
    });

    it("leaves a lone message with no tool work as its own row", () => {
      for (const lone of [mail("m1"), notice()]) {
        expect(build([lone])[0]).toBe(lone);
        const text = row(asst("text", [{ t: "A conversational answer" }]));
        const out = build([text, lone, text]);
        expect(out[1]).toBe(lone);
      }
    });

    it.each(['spawn "research" completed', 'spawn "say \\"hello\\"" completed'])(
      "retains exact legacy completion %s inside the run without fragmenting it", (text) => {
        const event = notice("notice", text);
        const out = build([row(asst("a1", [{ call: "c1" }])), event, row(asst("a2", [{ call: "c2" }])), row(asst("answer", [{ t: "Done" }]))]);
        expect(summarize(out)).toEqual(["work:work-a1-0[a1:0 a2:0]+notice@1", "msg:answer"]);
        expect(out[0].type === "work" && out[0].work.events).toEqual([
          { type: "message", message: (event as Extract<Item, { type: "message" }>).message, afterPart: 1 },
        ]);
      },
    );

    it("folds typed completions", () => {
      const event = notice("n", "Result ready", { sender: sender(AgentMessageKind.COMPLETION) });
      expect(summarize(build([row(asst("a1", [{ t: "Investigating" }, { call: "c1" }])), event]))).toEqual([
        "prose:a1:0*",
        "work:work-a1-1[a1:1]+n@1",
      ]);
    });

    it.each([
      ["a legacy failure", notice("e", 'spawn "research" failed')],
      ["a legacy cancellation", notice("e", 'spawn "research" cancelled')],
      ["an unclassified notice", notice("e", "Other operation completed")],
      ["a completion with trailing text", notice("e", 'spawn "research" completed extra')],
      ["an unclosed quoted name", notice("e", 'spawn "unclosed completed')],
      ["a newline in the quoted name", notice("e", 'spawn "two\nlines" completed')],
      ["a warning", notice("e", 'spawn "research" completed', { displayStyle: DisplayStyle.WARNING })],
      ["a typed failure", notice("e", 'spawn "research" failed', { sender: sender(AgentMessageKind.FAILED) })],
      ["a typed cancellation", mail("e", { sender: sender(AgentMessageKind.CANCELLED) })],
      ["warning mail", mail("e", { displayStyle: DisplayStyle.WARNING })],
      ["mail with attachments", mail("e", { attachments: [{ id: "att" } as never] })],
      ["the human's own message", row(msg("e", MessageRole.USER, [{ t: "stop" }]))],
    ])("keeps %s as a boundary", (_name, event) => {
      const out = build([row(asst("a1", [{ call: "c1" }])), event, row(asst("a2", [{ call: "c2" }]))]);
      expect(out[1]).toBe(event);
      expect(out.filter((item) => item.type === "work")).toHaveLength(2);
    });

    it.each([false, true])("keeps cross-thread completion metadata outside both adjacent folds (typed=%s)", (typed) => {
      const event = notice("notice", 'spawn "research" completed', {
        thread: "other-thread",
        ...(typed ? { sender: sender(AgentMessageKind.COMPLETION) } : {}),
      });
      // Its timeline workflow is the parent, but the durable message belongs
      // elsewhere. It must remain a boundary rather than join either fold.
      const out = build([
        row(asst("before", [{ call: "c1" }], { thread: "t1" })),
        event,
        row(asst("after", [{ call: "c2" }], { thread: "t1" })),
      ]);
      expect(out[1]).toBe(event);
      const folds = out.filter((item) => item.type === "work");
      expect(folds).toHaveLength(2);
      for (const fold of folds) {
        if (fold.type === "work") expect(fold.work.events).toBeUndefined();
      }
    });

    it("does not fold mail into another thread's run", () => {
      const out = build([row(asst("a1", [{ call: "c1" }]), "t2"), mail("m1")]);
      expect(summarize(out)).toEqual(["work:work-a1-0[a1:0]", "msg:m1"]);
    });
  });

  describe("surfaced calls stay at their place", () => {
    const ask = { call: "ask", tool: "ask_user" };
    const img = { call: "img", tool: "generate_image" };

    it("tool, ask_user, tool: fold / card / fold", () => {
      const out = build([
        row(asst("a1", [{ call: "c1" }])),
        row(asst("a2", [ask])),
        row(asst("a3", [{ call: "c3" }])),
      ]);
      expect(summarize(out)).toEqual([
        "work:work-a1-0[a1:0]",
        "surfaced:a2:0~ask@a2:0:ask",
        "work:work-a3-0[a3:0]",
      ]);
    });

    it("cuts one tools segment around a generated image in the middle of the run", () => {
      const a1 = asst("a1", [{ call: "c1" }, img, { call: "c2" }]);
      expect(summarize(build([row(a1), row(asst("a2", [{ call: "c3" }]))]))).toEqual([
        "work:work-a1-0[a1:0~c1]",
        "surfaced:a1:0~img@a1:0:img",
        "work:work-a1-0:c2[a1:0~c2 a2:0]",
      ]);
    });

    it("keeps prose, ordinary calls and a surfaced call of one message in order", () => {
      const a1 = asst("a1", [{ t: "Drawing it" }, { call: "c1" }, img, { t: "Here it is" }]);
      expect(summarize(build([row(a1)]))).toEqual([
        "prose:a1:0",
        "work:work-a1-1[a1:1~c1]",
        "surfaced:a1:1~img@a1:1:img",
        "prose:a1:2*@a1:2",
      ]);
    });

    it("shares one row between adjacent surfaced calls of a segment", () => {
      const a1 = asst("a1", [img, { call: "img2", tool: "generate_image" }, { call: "c1" }]);
      expect(summarize(build([row(a1)]))).toEqual([
        "surfaced:a1:0~img,img2@a1:0:img",
        "work:work-a1-0:c1[a1:0~c1]",
      ]);
    });

    it("keeps mail on its side of the card", () => {
      const out = build([
        row(asst("a1", [{ call: "c1" }])),
        mail("m1"),
        row(asst("a2", [ask])),
        mail("m2"),
        row(asst("a3", [{ call: "c3" }])),
      ]);
      expect(summarize(out)).toEqual([
        "work:work-a1-0[a1:0]+m1@1",
        "surfaced:a2:0~ask@a2:0:ask",
        "work:work-m2[a3:0]+m2@0",
      ]);
    });

    it("keeps the fold's key when its last call surfaces (a deploy finished, an approval arrived)", () => {
      const items = [row(asst("a1", [{ call: "c1" }, { call: "c2" }]))];
      const before = build(items, () => false);
      const after = build(items, (e) => e.call.id === "c2");
      expect(summarize(before)).toEqual(["work:work-a1-0[a1:0]"]);
      expect(summarize(after)).toEqual(["work:work-a1-0[a1:0~c1]", "surfaced:a1:0~c2@a1:0:c2"]);
    });

    it("keeps the fold's key as the run grows past the card", () => {
      const first = build([row(asst("a1", [{ call: "c1" }, ask]))]);
      const grown = build([row(asst("a1", [{ call: "c1" }, ask])), row(asst("a2", [{ call: "c2" }]))]);
      expect(summarize(grown)).toEqual(["work:work-a1-0[a1:0~c1]", "surfaced:a1:0~ask@a1:0:ask", "work:work-a2-0[a2:0]"]);
      expect((first[0] as { work: { key: string } }).work.key).toBe((grown[0] as { work: { key: string } }).work.key);
    });

    it("gives every row a distinct key", () => {
      const a1 = asst("a1", [{ t: "one" }, { call: "c1" }, ask, { call: "c2" }, { t: "two" }, img]);
      const keys = build([row(a1)]).map((o) =>
        o.type === "work" ? o.work.key : ((o as Sliced).key ?? (o as Sliced).message.id));
      expect(keys).toEqual(["a1", "work-a1-1", "a1:1:ask", "work-a1-1:c2", "a1:2", "a1:3:img"]);
    });

    it("leaves a run cut down to blank text unfolded", () => {
      expect(summarize(build([row(asst("a1", [ask])), row(asst("a2", [{ t: " " }]))]))).toEqual([
        "surfaced:a1:0~ask@a1:0:ask",
        "msg:a2",
      ]);
    });
  });

  describe("thinking goes with what it led to", () => {
    it("keeps a turn that thinks before every call one fold, its thinking inside", () => {
      const out = build([
        row(asst("a1", [{ think: "find the readers" }, { call: "c1" }, { call: "c2" }])),
        row(asst("a2", [{ think: "now edit" }, { call: "c3" }])),
        row(asst("a3", [{ think: "sum up" }, { t: "Done." }])),
      ]);
      expect(summarize(out)).toEqual(["work:work-a1-1[a1:0,1 a2:0,1]", "msg:a3"]);
    });

    it("keeps thinking between two calls of one message inside the fold", () => {
      const out = build([row(asst("a1", [{ call: "c1" }, { think: "hm" }, { call: "c2" }]))]);
      expect(summarize(out)).toEqual(["work:work-a1-0[a1:0,1,2]"]);
    });

    it("keeps thinking that leads into prose on screen, above that prose", () => {
      const out = build([row(asst("a1", [{ call: "c1" }, { think: "that is it" }, { t: "Found it." }]))]);
      expect(summarize(out)).toEqual(["work:work-a1-0[a1:0]", "prose:a1:1,2*"]);
    });

    it("folds a message that has only thought so far into the open run", () => {
      const out = build([row(asst("a1", [{ call: "c1" }])), row(asst("a2", [{ think: "next…" }]))]);
      expect(summarize(out)).toEqual(["work:work-a1-0[a1:0 a2:0]"]);
    });

    it("leaves thinking with no run of calls to join as its own row", () => {
      const lone = row(asst("a1", [{ think: "hmm" }]));
      expect(build([lone])[0]).toBe(lone);
      // A run of mail alone is no run of calls: the thought stays out of it.
      const out = build([mail("m1"), row(asst("a2", [{ think: "hmm" }]))]);
      expect(summarize(out)).toEqual(["msg:m1", "msg:a2"]);
    });

    it("keeps thinking that leads into a surfaced call on screen, before its card", () => {
      const out = build([row(asst("a1", [{ think: "ask first" }, { call: "q1", tool: "ask_user" }, { call: "c2" }]))]);
      expect(summarize(out)).toEqual(["prose:a1:0*", "surfaced:a1:1~q1@a1:1:q1", "work:work-a1-1:c2[a1:1~c2]"]);
    });

    it("never renames the fold a call already opened when its thinking arrives first", () => {
      const before = build([row(asst("a1", [{ call: "c1" }]))]);
      const after = build([row(asst("a1", [{ call: "c1" }])), row(asst("a2", [{ think: "more" }, { call: "c2" }]))]);
      expect((after[0] as { work: { key: string } }).work.key).toBe((before[0] as { work: { key: string } }).work.key);
    });
  });

  it("keeps attachments visible on a message that only contributes work", () => {
    const a1 = asst("a1", [{ call: "c1" }], {
      attachments: [{ id: "att" } as never],
    });
    expect(summarize(build([row(a1)]))).toEqual(["work:work-a1-0[a1:0]", "prose:a1:*"]);
  });
});

describe("isSurfacedMediaTool", () => {
  it("surfaces only the generation and presentation tools' media", () => {
    expect(isSurfacedMediaTool("generate_image")).toBe(true);
    expect(isSurfacedMediaTool("generate_video")).toBe(true);
    expect(isSurfacedMediaTool("mcp__reliant__generate_image")).toBe(true);
    expect(isSurfacedMediaTool("present_image")).toBe(true);
    expect(isSurfacedMediaTool("mcp__chrome-devtools__take_screenshot")).toBe(false);
    expect(isSurfacedMediaTool("view")).toBe(false);
  });
});
