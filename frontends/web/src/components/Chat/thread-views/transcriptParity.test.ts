import { expect, it } from "vitest";
import {
  transcriptParityCursor,
  transcriptParityExpected,
} from "../../../../../../packages/app-core/test/transcript-parity-fixture";
import { DisplayStyle, MessageRole } from "../../../gen/reliant/v1/chat_pb";
import { sortMessagesForDisplay } from "../../../lib/messageOrder";
import { transcriptParityStates } from "../../../test/transcriptParityFixture";
import {
  buildSimplifiedTimeline,
  createSegmentReader,
} from "./simplifiedTurns";
import { createSurfacedPredicate } from "./surfacedExecutions";

it("matches the shared transcript golden after snapshot, live, and replay delivery", () => {
  for (const state of transcriptParityStates()) {
    expect(state.cursor).toBe(transcriptParityCursor);
    // Mirror InterleavedTimeline's ordering, spawned-body suppression, first
    // node thread-start and workflow attribution before the simplified pass.
    const seenThreads = new Set<string>();
    const items: Array<
      | { type: "thread-start" }
      | { type: "message"; message: (typeof state.messages)[number]; workflow: { thread: string } }
    > = [];
    for (const message of sortMessagesForDisplay(state.messages, state.chatId)) {
      if (message.role === MessageRole.TOOL || message.thread === "child") continue;
      const thread = message.thread || state.chatId;
      if (thread !== state.chatId && !seenThreads.has(thread)) {
        seenThreads.add(thread);
        items.push({ type: "thread-start" });
      }
      if (message.displayStyle === DisplayStyle.HIDDEN) continue;
      items.push({ type: "message", message, workflow: { thread } });
    }
    const web = buildSimplifiedTimeline(
      items,
      {
        segmentsOf: createSegmentReader(),
        workflowOf: (item) => item.workflow,
        isSurfaced: createSurfacedPredicate(state.toolResults, []),
      },
    ).flatMap((row) => {
      if (row.type === "thread-start") return [];
      if (row.type === "work") {
        const calls = row.work.parts.flatMap(
          (part) =>
            part.callIds ??
            part.message.contentBlocks.flatMap((b) =>
              b.toolCallId ? [b.toolCallId] : [],
            ),
        );
        return `work:${calls.join(",")}:${(row.work.events ?? []).map((event) => event.message.id).join(",")}`;
      }
      if (row.slice?.role === "surfaced")
        return `spawn:${row.slice.callIds?.join(",")}`;
      return `message:${row.message.id}`;
    });
    expect(web).toEqual(transcriptParityExpected);
  }
});
