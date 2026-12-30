import { expect, it } from "@jest/globals";
import { chatLayout, isDuoDisplay } from "../src/lib/chat-layout";

it("recognizes Duo’s native model and its two simulated displays", () => {
  expect(isDuoDisplay("iPhone19,4", true, 466, 678)).toBe(true);
  expect(isDuoDisplay("x86_64", false, 466, 678)).toBe(true);
  expect(isDuoDisplay("x86_64", false, 951, 669)).toBe(true);
  expect(isDuoDisplay("iPad17,3", true, 669, 951)).toBe(false);
  expect(isDuoDisplay("x86_64", false, 402, 874)).toBe(false);
});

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
