import { expect, test } from "@jest/globals";
import { formatDestination, parseDestination, type Destination } from "../src/lib/destinations";

const cases: [string, Destination][] = [
  ["/", { kind: "chats" }],
  ["/o/team", { kind: "chats", orgSegment: "team" }],
  ["/c/chat-1", { kind: "chat", chatId: "chat-1" }],
  ["/o/team/c/chat_2", { kind: "chat", chatId: "chat_2", orgSegment: "team" }],
  ["/inbox", { kind: "inbox" }],
  ["/o/team/inbox", { kind: "inbox", orgSegment: "team" }],
  ["/workflows/runs", { kind: "runs" }],
  ["/o/team/workflows/runs/run-1", { kind: "run", runId: "run-1", orgSegment: "team" }],
  ["/settings", { kind: "settings" }],
  ["/forge/observability/alerts", { kind: "alerts" }],
  ["/o/team/observability/errors", { kind: "issues", orgSegment: "team" }],
  ["/forge/p/shop/releases", { kind: "releases", app: "shop" }],
  [
    "/o/team/apps/shop/security/vulnerabilities",
    { kind: "vulnerabilities", app: "shop", orgSegment: "team" },
  ],
  ["/forge/p/shop/tests/runs", { kind: "test-runs", app: "shop" }],
  ["/o/team/apps/shop/analytics", { kind: "analytics", app: "shop", orgSegment: "team" }],
];

test.each(cases)("round trips canonical path %s", (path, destination) => {
  expect(parseDestination(path)).toEqual(destination);
  expect(formatDestination(destination)).toBe(path);
});

test("normalizes encoded org segments and the org root slash", () => {
  expect(formatDestination(parseDestination("/o/team%2Db/")!)).toBe("/o/team-b");
});

test.each([
  "https://example.com/c/a",
  "//example.com/c/a",
  "/o//inbox",
  "/o/%2F/inbox",
  "/o/%C0/inbox",
  "/c/../admin",
  "/c/a?x=1",
  "/c/%2f",
  "/c/a/t/thread",
  "/inbox?projects=all",
  "/inbox#x",
  "/workflows/runs/a/extra",
  "/runs",
  "/other",
  `/c/${"a".repeat(65)}`,
  "/o/a/inbox/",
  "/o/team/settings",
  "/settings/billing",
  "/observability/alerts",
  "/o/team/forge/observability/alerts",
  "/forge/p//releases",
  "/forge/p/a/b/releases",
  "/forge/p/%2e/releases",
  "/apps/shop/releases",
  "/o/team/forge/p/shop/releases",
  "/forge/p/shop/releases/v1",
  "/forge/p/shop",
])("rejects noncanonical or unsupported input %s", (path) => {
  expect(parseDestination(path)).toBeNull();
});

test("does not format invalid IDs or org segments", () => {
  expect(() => formatDestination({ kind: "chat", chatId: "../other" })).toThrow();
  expect(() => formatDestination({ kind: "run", runId: "" })).toThrow();
  expect(() => formatDestination({ kind: "inbox", orgSegment: "a/b" })).toThrow();
  expect(() => formatDestination({ kind: "releases", app: "a/b" })).toThrow();
});
