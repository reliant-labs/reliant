import { expect, it } from "@jest/globals";
import {
  transcriptParityCursor,
  transcriptParityExpected,
} from "../../../packages/app-core/test/transcript-parity-fixture";
import { ContentBlockType } from "../src/gen/reliant/v1/chat_pb";
import { transcriptMessages } from "../src/lib/transcript-rows";
import { groupTurnWork } from "../src/lib/turn-work";
import { transcriptKind } from "../src/lib/transcript-visibility";
import { transcriptParityStates } from "./transcript-parity-fixture";

it("matches the shared transcript golden after snapshot, live, and replay delivery", () => {
  for (const state of transcriptParityStates()) {
    expect(state.cursor).toBe(transcriptParityCursor);
    const messages = transcriptMessages(state);
    const { byMessage, foldedReports } = groupTurnWork(state, messages);
    const native = messages.flatMap((message) => {
      const work = byMessage.get(message.id);
      if (work)
        return [
          `work:${work.tools.map((tool) => tool.id).join(",")}:${(work.reports ?? []).map((report) => report.id).join(",")}`,
        ];
      if (foldedReports.has(message.id) || transcriptKind(message) === "hidden") return [];
      if (message.surfacedSpawn) return [`spawn:${message.contentBlocks[0].toolCallId}`];
      // Conversation renders a row only if it has body, attachments, work or spawn.
      const body = message.contentBlocks.filter(({ type }) => type === ContentBlockType.TEXT)
        .map(({ content }) => content ?? "").join("\n\n");
      if (!body && !message.attachments.length && !message.id.startsWith("failed-send:")) return [];
      return [`message:${message.id.split(":")[0]}`];
    });
    expect(native).toEqual(transcriptParityExpected);
  }
});
