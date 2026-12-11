// Copyright (c) 2025 Reliant Labs

import { beforeEach, describe, expect, it } from "vitest";

import {
  INTENT_TTL_MS,
  consumeSecretRequestIntent,
  isWorkflowSaveTool,
  recordSecretRequestIntent,
} from "../secretRequestIntents";

describe("secretRequestIntents", () => {
  beforeEach(() => sessionStorage.clear());

  it("names the workflow save tools", () => {
    expect(isWorkflowSaveTool("create_workflow")).toBe(true);
    expect(isWorkflowSaveTool("edit_workflow")).toBe(true);
    expect(isWorkflowSaveTool("write_workflow")).toBe(true);
    expect(isWorkflowSaveTool("shell")).toBe(false);
  });

  it("is consumed once per request while live", () => {
    recordSecretRequestIntent("tc-1", 1000);
    expect(consumeSecretRequestIntent("tc-1", "req-1", 2000)).toBe(true);
    expect(consumeSecretRequestIntent("tc-1", "req-1", 3000)).toBe(false);
    expect(consumeSecretRequestIntent("tc-1", "req-2", 3000)).toBe(true);
  });

  it("ignores other tool calls and expired intents", () => {
    recordSecretRequestIntent("tc-1", 1000);
    expect(consumeSecretRequestIntent("tc-2", "req-1", 2000)).toBe(false);
    expect(consumeSecretRequestIntent("tc-1", "req-1", 1000 + INTENT_TTL_MS)).toBe(false);
  });
});
