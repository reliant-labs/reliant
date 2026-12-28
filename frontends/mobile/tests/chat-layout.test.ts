import { expect, it } from "@jest/globals";
import { chatLayout } from "../src/lib/chat-layout";

it.each([320, 393, 430, 466, 550, 639])("uses one pane at %i points", (width) => {
  expect(chatLayout(width).split).toBe(false);
});

it.each([640, 655, 669, 744, 834, 1194])(
  "uses two panes with enough space for the conversation at %i points",
  (width) => {
    const { listWidth, split } = chatLayout(width);
    expect(split).toBe(true);
    expect(width - listWidth).toBeGreaterThanOrEqual(400);
    expect(listWidth).toBeLessThanOrEqual(320);
  },
);
