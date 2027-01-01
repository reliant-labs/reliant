import { expect, it } from "@jest/globals";
import { create } from "@bufbuild/protobuf";
import {
  ContentBlockType,
  DisplayStyle,
  MessageRole,
  MessageSchema,
} from "../src/gen/reliant/v1/chat_pb";
import { messageKind } from "@reliantlabs/app-core/transcript-message";

it("hides hidden and tool messages and shows notices, spoken turns and unstyled system rows", () => {
  const message = create(MessageSchema, {
    role: MessageRole.SYSTEM,
    contentBlocks: [{ type: ContentBlockType.TEXT, content: "The workflow has been terminated." }],
  });
  // The server says a run was stopped, and what to do, in an unstyled system row.
  expect(messageKind(message)).toBe("notice");
  expect(messageKind({ ...message, role: MessageRole.TOOL })).toBe("hidden");
  expect(messageKind({ ...message, displayStyle: DisplayStyle.INFO })).toBe("notice");
  expect(
    messageKind({ ...message, role: MessageRole.USER, displayStyle: DisplayStyle.HIDDEN }),
  ).toBe("hidden");
  expect(
    messageKind({
      ...message,
      role: MessageRole.ASSISTANT,
      displayStyle: DisplayStyle.TRANSCRIPT,
    }),
  ).toBe("message");
  expect(
    messageKind({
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
