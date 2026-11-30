// Copyright (c) 2026 Reliant Labs

/**
 * Where a GTM ask's chat starts (a workspace on the person's machine, the
 * new-chat view that picks No machine for someone with none, or a prompt to
 * copy), and what each page's prompt asks of the agent.
 */

import { describe, expect, it } from "vitest";

import { askWorkspaceName, CALENDAR_ASK_PROMPT, CAMPAIGNS_ASK_PROMPT, draftPositioningPrompt, gtmChatRoute, POSITIONING_ASK_PROMPT } from "../askAgent";

describe("gtmChatRoute", () => {
  it.each([
    { name: "a machine: a workspace on it", input: { handoff: false, hasProject: true, daemons: [{}] }, route: "workspace" },
    { name: "no machine: the new-chat view, which picks No machine", input: { handoff: false, hasProject: true, daemons: [] }, route: "new_chat" },
    { name: "an unread machine list: the new-chat view decides once it has the answer", input: { handoff: false, hasProject: true, daemons: undefined }, route: "new_chat" },
    { name: "no project: the prompt to copy", input: { handoff: false, hasProject: false, daemons: [{}] }, route: "copy" },
    { name: "the forge shell or a demo: the prompt to copy", input: { handoff: true, hasProject: true, daemons: [{}] }, route: "copy" },
  ] as const)("$name", ({ input, route }) => {
    expect(gtmChatRoute(input)).toBe(route);
  });
});

describe("askWorkspaceName", () => {
  it("is a branch-safe name of its own each time", () => {
    const a = askWorkspaceName("positioning");
    expect(a).toMatch(/^ask-gtm-positioning-[a-z0-9]{1,6}$/);
    expect(askWorkspaceName("positioning")).not.toBe(a);
  });
});

describe("draftPositioningPrompt", () => {
  const both = [draftPositioningPrompt({ onMachine: true }), draftPositioningPrompt({ onMachine: false })];

  it.each(both)("drafts positioning and proposes sourced facts, leaving verifying and a person's edits alone (%#)", (prompt) => {
    for (const part of ["get_gtm_positioning", "save_gtm_positioning", "positioning_md", "audiences", "business type", "business models", "save_gtm_fact", "SOURCED", "never VERIFIED"]) {
      expect(prompt).toContain(part);
    }
    // A code source is pinned to a commit and a line range; a docs or product page is its URL; either is quoted.
    expect(prompt).toContain("blob/<full 40-character commit SHA>/<path>#L<start>-L<end>");
    expect(prompt).toContain("never a branch name");
    expect(prompt).toContain("docs or product page");
    expect(prompt).toContain("excerpt quoted");
    expect(prompt).toContain("Never overwrite a person's edit: on a revision conflict, re-read");
  });

  it("reads the checkout on a machine, and GitHub without one, never asking for a credential", () => {
    const [onMachine, noMachine] = both;
    expect(onMachine).toContain("in this workspace");
    expect(onMachine).not.toContain("github__");
    expect(noMachine).toContain("github__repo_get_content");
    expect(noMachine).toContain("github__code_search");
    expect(noMachine).toContain("do not ask me for a token");
  });
});

describe("the pages' prompts", () => {
  it("name the tools each page's work needs, and leave ideas and strategies out", () => {
    expect(POSITIONING_ASK_PROMPT).toContain("Research our product and propose facts with sources");
    expect(POSITIONING_ASK_PROMPT).toContain("save_gtm_fact as SOURCED");
    expect(CAMPAIGNS_ASK_PROMPT).toContain("list_gtm_campaigns");
    expect(CAMPAIGNS_ASK_PROMPT).toContain("save_gtm_item");
    expect(CALENDAR_ASK_PROMPT).toContain("list_gtm_calendar");
    expect(CALENDAR_ASK_PROMPT).toContain("scheduled_at");
    for (const prompt of [POSITIONING_ASK_PROMPT, CAMPAIGNS_ASK_PROMPT, CALENDAR_ASK_PROMPT, ...[true, false].map((onMachine) => draftPositioningPrompt({ onMachine }))]) {
      expect(prompt).not.toMatch(/gtm_idea|gtm_strateg/);
    }
  });
});
