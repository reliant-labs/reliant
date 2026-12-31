import { expect, it } from "@jest/globals";
import { activityStepLabel } from "../src/lib/activity-step-label";

it.each([
  ["read", { path: "src/notes.txt" }, "Reading src/notes.txt", "Read src/notes.txt"],
  ["edit", { file_path: "src/transcript.ts" }, "Editing src/transcript.ts", "Edited src/transcript.ts"],
  ["grep", { pattern: "recent runs" }, 'Searching "recent runs"', 'Searched "recent runs"'],
  ["shell", { description: "Check iOS layout", command: "fixture command" }, "Check iOS layout", "Check iOS layout"],
])("matches web action wording for %s", (name, input, live, done) => {
  expect(activityStepLabel(name, JSON.stringify(input), "live")).toBe(live);
  expect(activityStepLabel(name, JSON.stringify(input), "done")).toBe(done);
});

it("never formats raw partial, huge, or invalid inputs", () => {
  expect(activityStepLabel("shell", '{"command":"secret', "live")).toBe("Running");
  expect(activityStepLabel("shell", JSON.stringify({ command: "x".repeat(64_001) }), "live")).toBe("Running");
  expect(activityStepLabel("read", '{"path":42}', "done")).toBe("Read");
  expect(activityStepLabel("__proto__", '{"title":"safe"}', "live")).toBe("__proto__");
  expect(activityStepLabel("constructor", '{"title":"safe"}', "live")).toBe("constructor");
});
