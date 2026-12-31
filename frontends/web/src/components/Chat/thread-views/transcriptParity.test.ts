import { expect, it } from "vitest";
import { DisplayStyle } from "../../../gen/reliant/v1/chat_pb";
import { createSurfacedPredicate } from "./surfacedExecutions";
import { transcriptMessages } from "../../../../../mobile/src/lib/transcript-rows";
import { groupTurnWork } from "../../../../../mobile/src/lib/turn-work";
import { transcriptKind } from "../../../../../mobile/src/lib/transcript-visibility";
import {
  buildSimplifiedTimeline,
  createSegmentReader,
} from "./simplifiedTurns";
import { transcriptParityStates } from "../../../test/transcriptParityFixture";

it("projects the same ordered folds from snapshot, live, and replay SDK states", () => {
  for (const state of transcriptParityStates()) {
    expect(state.cursor).toBe(9n);
    // InterleavedTimeline removes HIDDEN messages before the simplified pass.
    // This fixture reproduces that input boundary; it does not render the UI.
    const web = buildSimplifiedTimeline(
      state.messages
        .filter((message) => message.displayStyle !== DisplayStyle.HIDDEN)
        .map((message) => ({
          type: "message" as const,
          message,
          workflow: { thread: "chat" },
        })),
      {
        segmentsOf: createSegmentReader(),
        workflowOf: (item) => item.workflow,
        isSurfaced: createSurfacedPredicate(state.toolResults, []),
      },
    ).map((row) => {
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
    const messages = transcriptMessages(state);
    const { byMessage, foldedReports } = groupTurnWork(state, messages);
    const native = messages.flatMap((message) => {
      const work = byMessage.get(message.id);
      if (work)
        return [
          `work:${work.tools.map((tool) => tool.id).join(",")}:${(work.reports ?? []).map((report) => report.id).join(",")}`,
        ];
      if (foldedReports.has(message.id) || transcriptKind(message) === "hidden")
        return [];
      if (message.surfacedSpawn)
        return [`spawn:${message.contentBlocks[0].toolCallId}`];
      return [`message:${message.id.split(":")[0]}`];
    });
    expect(web).toEqual([
      "message:human",
      "message:intro",
      "work:before:",
      "spawn:spawn",
      "work:after,run:mail-one,mail-two",
      "message:warning",
      "work::mail-three,mail-four",
      "message:finish",
    ]);
    expect(native).toEqual(web);
  }
});
