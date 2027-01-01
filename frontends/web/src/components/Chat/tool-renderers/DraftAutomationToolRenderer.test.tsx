// Copyright (c) 2025 Reliant Labs

/**
 * draft_automation's card: the draft in words and one action, "Review &
 * create", which opens the automation dialog prefilled. It never creates.
 */

import { beforeEach, describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen } from "@testing-library/react";

vi.mock("@/hooks/chat-queries", () => ({ useChat: () => ({ data: { projectId: "proj-7" } }) }));

import { useAutomationDialogStore, closeAutomationDialog } from "../../Automations/dialog/openAutomationDialog";
import { DraftAutomationCard, draftFromToolCall, isDraftAutomationTool } from "./DraftAutomationToolRenderer";

const input = {
  when: { kind: "integration", integration: "github", events: ["pull_request.opened"] },
  prompt: "Review the PR.",
  summary: "When a pull request is opened, review it",
};

beforeEach(() => closeAutomationDialog());

describe("DraftAutomationCard", () => {
  it("reads the draft from the call's arguments", () => {
    expect(draftFromToolCall(input)?.summary).toBe("When a pull request is opened, review it");
    expect(draftFromToolCall(undefined)).toBeUndefined();
    expect(draftFromToolCall("not json")).toBeUndefined();
    expect(draftFromToolCall({ ...input, when: { kind: "email" } })).toBeUndefined();
    expect(draftFromToolCall({ ...input, prompt: " " })).toBeUndefined();
    expect(isDraftAutomationTool("draft_automation")).toBe(true);
    expect(isDraftAutomationTool("mcp__other__draft_automation")).toBe(false);
    expect(isDraftAutomationTool("list_triggers")).toBe(false);
  });

  it("opens the automation dialog prefilled, in the chat's project", () => {
    render(<DraftAutomationCard chatId="chat-1" input={input} />);
    expect(screen.getByText("When a pull request is opened, review it")).toBeInTheDocument();
    expect(screen.getByText("Nothing runs until you review it and press Create.")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Review & create" }));

    const request = useAutomationDialogStore.getState().request;
    expect(request).toMatchObject({ projectId: "proj-7", prefill: { message: "Review the PR.", projectId: "proj-7" } });
    expect(request?.prefill?.source).toMatchObject({ kind: "passthrough", arm: { case: "integration" } });
  });

  it("shows what the agent wrote as text, never as markup", () => {
    const summary = 'On a PR <img src="x" onerror="alert(1)"> [open](javascript:alert(1))';
    const { container } = render(<DraftAutomationCard chatId="chat-1" input={{ ...input, summary }} />);
    expect(screen.getByText(summary)).toBeInTheDocument();
    expect(container.querySelector("img, a")).toBeNull();
    expect(useAutomationDialogStore.getState().request).toBeNull();
  });

  it("renders nothing for arguments that are no draft", () => {
    const { container } = render(<DraftAutomationCard chatId="chat-1" input={{}} />);
    expect(container).toBeEmptyDOMElement();
  });
});
