import { create, type MessageInitShape } from "@bufbuild/protobuf";
import { describe, expect, it } from "@jest/globals";
import { chatSearchResults, MOBILE_CHAT_SEARCH_POLICY } from "@reliantlabs/app-core/chat-search";
import {
  CONTENT_BLOCK,
  DISPLAY_STYLE,
  MESSAGE_ROLE,
} from "@reliantlabs/app-core/transcript-message";
import { createFoldKeys, type FoldKeys } from "@reliantlabs/app-core/transcript-timeline";
import type { ChatAction, ChatState } from "@reliantlabs/sdk/client";

import {
  chatSearchCorpus,
  corpusAction,
  corpusMessage,
  transcriptCorpus,
  type CorpusMessage,
  type CorpusScenario,
} from "../../../packages/app-core/test/transcript-corpus";
import { transcriptRules } from "../../../packages/app-core/test/transcript-rules";
import { createChatState, reduceChat } from "../../../sdk/ts/src/client/chat-reducer";
import { ApprovalStatus } from "../src/gen/reliant/v1/approval_pb";
import {
  AgentMessageKind,
  ContentBlockType,
  DisplayStyle,
  MessageRole,
  MessageSchema,
} from "../src/gen/reliant/v1/chat_pb";
import { transcriptRows } from "../src/lib/transcript-rows";

const message = (m: CorpusMessage) =>
  create(MessageSchema, corpusMessage(m) as unknown as MessageInitShape<typeof MessageSchema>);

function chatState(state: ChatState, scenario: CorpusScenario): ChatState {
  return {
    ...state,
    threads: Object.entries(scenario.threads ?? {}).map(
      ([thread, origin]) => ({ chat_id: "chat", thread, origin }) as ChatState["threads"][number],
    ),
  };
}

/** The rows Conversation draws: a row with nothing to show is not drawn. */
function project(
  state: ChatState,
  foldKeys: FoldKeys,
  reader: { ownerDetails: boolean; viewer: boolean },
) {
  return transcriptRows(state, { ...reader, foldKeys }).flatMap((row) => {
    if (row.work) {
      const reports = (row.work.reports ?? []).map(({ id }) => id);
      const label = `work[${row.work.tools.map(({ id }) => id).join(",")}]${reports.length ? `+[${reports.join(",")}]` : ""}`;
      return [{ key: row.id, label }];
    }
    if (row.surfaced)
      return [{ key: row.id, label: `${row.surfaced}:${row.contentBlocks[0].toolCallId}` }];
    if (!row.body && !row.attachments.length) return [];
    return [
      {
        key: row.id,
        label: `${row.kind === "message" ? "msg" : row.kind}:${row.id.split(":")[0]}`,
      },
    ];
  });
}

const owner = { ownerDetails: true, viewer: false };

describe("shared transcript corpus", () => {
  it("reads the protobuf wire values it was written against", () => {
    expect([MessageRole.USER, MessageRole.ASSISTANT, MessageRole.SYSTEM, MessageRole.TOOL]).toEqual(
      [MESSAGE_ROLE.USER, MESSAGE_ROLE.ASSISTANT, MESSAGE_ROLE.SYSTEM, MESSAGE_ROLE.TOOL],
    );
    expect([
      DisplayStyle.INFO,
      DisplayStyle.WARNING,
      DisplayStyle.SUCCESS,
      DisplayStyle.HIDDEN,
      DisplayStyle.TRANSCRIPT,
    ]).toEqual([
      DISPLAY_STYLE.INFO,
      DISPLAY_STYLE.WARNING,
      DISPLAY_STYLE.SUCCESS,
      DISPLAY_STYLE.HIDDEN,
      DISPLAY_STYLE.TRANSCRIPT,
    ]);
    expect([
      ContentBlockType.TEXT,
      ContentBlockType.TOOL_CALL,
      ContentBlockType.TOOL_RESULT,
      ContentBlockType.THINKING,
    ]).toEqual([
      CONTENT_BLOCK.TEXT,
      CONTENT_BLOCK.TOOL_CALL,
      CONTENT_BLOCK.TOOL_RESULT,
      CONTENT_BLOCK.THINKING,
    ]);
    expect([
      AgentMessageKind.COMPLETION,
      AgentMessageKind.CANCELLED,
      AgentMessageKind.FAILED,
      AgentMessageKind.WAIT_RESULT,
      ApprovalStatus.PENDING,
    ]).toEqual([2, 3, 4, 7, 1]);
  });

  it.each(transcriptCorpus)("$name", (scenario) => {
    for (const steps of scenario.deliveries) {
      let state = createChatState("chat");
      let rows: ReturnType<typeof project> = [];
      const foldKeys = createFoldKeys();
      steps.forEach((step, index) => {
        state = reduceChat(state, corpusAction(step, message, index + 1) as ChatAction);
        const next = project(chatState(state, scenario), foldKeys, owner);
        const keys = next.map(({ key }) => key);
        expect(new Set(keys).size).toBe(keys.length);
        if (scenario.keepsRows)
          expect(keys).toEqual(expect.arrayContaining(rows.map(({ key }) => key)));
        rows = next;
      });
      expect(rows.map(({ label }) => label)).toEqual(scenario.native ?? scenario.rows);
      if (scenario.shared) {
        const shared = project(chatState(state, scenario), createFoldKeys(), {
          ownerDetails: false,
          viewer: true,
        });
        expect(shared.map(({ label }) => label)).toEqual(scenario.shared);
      }
    }
  });

  it("searches chats under the native policy", () => {
    const { chats } = chatSearchCorpus;
    const ids = (term: string, serverSearch: boolean, failed = false, hits?: typeof chats) =>
      chatSearchResults({
        term,
        chats,
        hits,
        serverSearch,
        failed,
        policy: MOBILE_CHAT_SEARCH_POLICY,
      }).map((c) => c.id);
    // The list's own order, and the title native draws for a nameless chat.
    expect(ids("", false)).toEqual(["old", "new", "mid"]);
    expect(ids("untitled", false)).toEqual(["new"]);
    expect(ids("release", true)).toEqual([]);
    expect(ids("release", true, false, chats)).toEqual(["old", "new", "mid"]);
    // Native offers a retry rather than title matches.
    expect(ids("release", true, true)).toEqual([]);
  });
});

describe("shared transcript rules", () => {
  it.each(transcriptRules)("$rule", ({ actual, expected }) => {
    expect(actual()).toEqual(expected);
  });
});
