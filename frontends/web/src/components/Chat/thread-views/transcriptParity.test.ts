import { expect, it } from "vitest";
import {
  transcriptParityCursor,
  transcriptParityExpected,
} from "../../../../../../packages/app-core/test/transcript-parity-fixture";
import { DisplayStyle } from "../../../gen/reliant/v1/chat_pb";
import { transcriptParityStates } from "../../../test/transcriptParityFixture";
import {
  buildSimplifiedTimeline,
  createSegmentReader,
} from "./simplifiedTurns";
import { createSurfacedPredicate } from "./surfacedExecutions";

it("matches the shared transcript golden after snapshot, live, and replay delivery", () => {
  for (const state of transcriptParityStates()) {
    expect(state.cursor).toBe(transcriptParityCursor);
    // InterleavedTimeline removes HIDDEN messages before the simplified pass.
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
    expect(web).toEqual(transcriptParityExpected);
  }
});
