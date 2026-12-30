import { expect, it } from "@jest/globals";
import { create } from "@bufbuild/protobuf";
import {
  ContentBlockType,
  DisplayStyle,
  MessageRole,
  MessageSchema,
} from "../src/gen/reliant/v1/chat_pb";
import { transcriptKind } from "../src/lib/transcript-visibility";

it("hides internal system and hidden messages but preserves explicit notices and spoken turns", () => {
  const message = create(MessageSchema, {
    role: MessageRole.SYSTEM,
    contentBlocks: [{ type: ContentBlockType.TEXT, content: "Internal instructions" }],
  });
  expect(transcriptKind(message)).toBe("hidden");
  expect(transcriptKind({ ...message, displayStyle: DisplayStyle.INFO })).toBe("notice");
  expect(
    transcriptKind({ ...message, role: MessageRole.USER, displayStyle: DisplayStyle.HIDDEN }),
  ).toBe("hidden");
  expect(
    transcriptKind({
      ...message,
      role: MessageRole.ASSISTANT,
      displayStyle: DisplayStyle.TRANSCRIPT,
    }),
  ).toBe("message");
  expect(
    transcriptKind({
      ...message,
      contentBlocks: [
        {
          ...message.contentBlocks[0],
          content: "This session is being continued from a previous conversation",
        },
      ],
    }),
  ).toBe("compaction");
});
