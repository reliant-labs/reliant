/**
 * What the cards for draft_automation, start_run and get_run read of a call
 * is what the server's tools write. internal/llm/tools/chat_cards_test.go
 * holds the tools to the same file.
 */
import { readFileSync } from "node:fs";
import { resolve } from "node:path";
import { describe, expect, it } from "vitest";

import { automationDraftFromJson } from "@/hooks/trigger-model";
import { draftFromToolCall } from "./DraftAutomationToolRenderer";
import { runToolResult } from "./RunToolRenderer";

const corpus = JSON.parse(
  readFileSync(resolve(__dirname, "../../../../../../internal/llm/tools/testdata/chat_cards.json"), "utf8"),
) as {
  drafts: Array<{ name: string; input: Record<string, unknown>; draft: Record<string, unknown> }>;
  started: Array<{ already_started: boolean; run_id: string; text: string }>;
  read: { run_id: string; title: string; state: string; text_start: string };
};

describe("the chat's cards read what the tools write", () => {
  it.each(corpus.drafts.map((c) => [c.name, c] as const))("draft_automation: %s", (_name, { input, draft }) => {
    const want = automationDraftFromJson(draft);
    expect(want).toBeDefined();
    expect(draftFromToolCall(input)).toEqual(want);
    expect(draftFromToolCall(JSON.stringify(input))).toEqual(want);
  });

  it.each(corpus.started.map((c) => [c.already_started, c] as const))("start_run, already started: %s", (already, { run_id, text }) => {
    const run = runToolResult("start_run", text);
    expect(run.runId).toBe(run_id);
    expect(Boolean(run.alreadyStarted)).toBe(already);
  });

  it("get_run", () => {
    const { run_id: runId, title, state, text_start } = corpus.read;
    expect(runToolResult("get_run", `${text_start}Workflow: x\n`)).toEqual({ runId, title, state });
  });
});
