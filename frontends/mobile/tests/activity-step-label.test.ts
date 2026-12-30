import { expect, it } from "@jest/globals";
import { activityStepLabel } from "../src/lib/activity-step-label";

it("labels actual command, edit, search, and sub-agent actions from structured inputs", () => {
  expect(
    activityStepLabel("shell", '{"description":"Check iOS layout","command":"fixture command"}'),
  ).toBe("Check iOS layout");
  expect(
    activityStepLabel(
      "edit",
      '{"file_path":"/workspace/src/transcript.ts","new_string":"not the title"}',
    ),
  ).toBe("Edited transcript.ts");
  expect(activityStepLabel("read", '{"path":"C:\\\\workspace\\\\notes.txt"}')).toBe(
    "Read notes.txt",
  );
  expect(activityStepLabel("grep", '{"pattern":"recent runs"}')).toBe("Searched for recent runs");
  expect(
    activityStepLabel("spawn_send", '{"subject":"Review ready","message":"not the title"}'),
  ).toBe("Messaged sub-agent: Review ready");
});

it("bounds long labels and falls back for malformed or unrelated input", () => {
  expect(activityStepLabel("shell", JSON.stringify({ command: "x".repeat(300) }))).toHaveLength(
    160,
  );
  expect(activityStepLabel("tool", '{"api_key":"fixture value"}')).toBeUndefined();
  expect(activityStepLabel("tool", "not JSON")).toBeUndefined();
});
