// Copyright (c) 2026 Reliant Labs

/** An approval says what it would run, whichever thread the waiting call is in. */

import { create } from "@bufbuild/protobuf";
import { screen } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { ApprovalSchema, ApprovalStatus, ApprovalType } from "../../../gen/reliant/v1/approval_pb";
import { ContentBlockType, MessageRole, MessageSchema } from "../../../gen/reliant/v1/chat_pb";
import { renderWithQuery } from "../../../test/renderWithQuery";
import { ApprovalCalls, WaitingCalls, callText, waitingCalls } from "../ApprovalCalls";

const listMessages = vi.fn();
vi.mock("../../../hooks/chat-actions", () => ({ listMessages: (...args: unknown[]) => listMessages(...args) }));
const fetchContentBlockBodies = vi.fn();
vi.mock("../../../hooks/content-block-bodies", () => ({ fetchContentBlockBodies: (...args: unknown[]) => fetchContentBlockBodies(...args) }));
const listApprovalsByChat = vi.fn();
vi.mock("../../../lib/reliantClient", () => ({ reliantClient: { service: () => ({ listApprovalsByChat }) } }));

const approval = (extra = {}) =>
  create(ApprovalSchema, { id: "a1", chatId: "chat-1", approvalType: ApprovalType.WORKFLOW_STEP, status: ApprovalStatus.PENDING, title: "Approve tool execution?", threadId: "th-agent", ...extra });
const call = (id: string, input: string, extra = {}) => ({ id: `b-${id}`, type: ContentBlockType.TOOL_CALL, toolCallId: id, toolName: "shell", input, ...extra });
const assistant = (seq: number, blocks: object[]) => create(MessageSchema, { id: `m${seq}`, seq: BigInt(seq), role: MessageRole.ASSISTANT, contentBlocks: blocks });
const result = (seq: number, id: string) => create(MessageSchema, { id: `m${seq}`, seq: BigInt(seq), role: MessageRole.TOOL, contentBlocks: [{ type: ContentBlockType.TOOL_RESULT, toolCallId: id }] });

beforeEach(() => {
  listMessages.mockReset();
  listApprovalsByChat.mockReset();
  fetchContentBlockBodies.mockReset();
});

describe("ApprovalCalls", () => {
  it("shows a sub-agent's waiting command, read from the sub-agent's own thread", async () => {
    listMessages.mockResolvedValue({ messages: [assistant(1, [call("c0", '{"command":"ls"}')]), result(2, "c0"), assistant(3, [call("c1", '{"command":"git push origin main"}')])] });
    renderWithQuery(<ApprovalCalls chatId="chat-1" approval={approval()} />);
    expect(await screen.findByText("git push origin main")).toBeInTheDocument();
    expect(screen.queryByText("ls")).toBeNull();
    expect(listMessages).toHaveBeenCalledWith("chat-1", { threadId: "th-agent", recent: 6 });
  });

  it("shows every call of the batch it approves", async () => {
    listMessages.mockResolvedValue({ messages: [assistant(1, [call("c1", '{"command":"make test"}'), call("c2", '{"command":"rm -rf dist"}')])] });
    renderWithQuery(<ApprovalCalls chatId="chat-1" approval={approval()} />);
    expect(await screen.findByText("make test")).toBeInTheDocument();
    expect(screen.getByText("rm -rf dist")).toBeInTheDocument();
  });

  it("reads an input the transcript left out, never showing its skeleton", async () => {
    listMessages.mockResolvedValue({ messages: [assistant(1, [call("c1", '{"command":"git pu"}', { bodyElided: true })])] });
    fetchContentBlockBodies.mockResolvedValue({ bodies: { "b-c1": { input: '{"command":"git push --force"}' } }, notFound: [] });
    renderWithQuery(<ApprovalCalls chatId="chat-1" approval={approval()} />);
    expect(await screen.findByText("git push --force")).toBeInTheDocument();
    expect(screen.queryByText("git pu")).toBeNull();
  });

  it("an Inbox row, which names no thread, reads it from the chat's approvals", async () => {
    listApprovalsByChat.mockResolvedValue({ approvals: [approval({ id: "other", threadId: "th-other" }), approval()] });
    listMessages.mockResolvedValue({ messages: [assistant(1, [call("c1", '{"command":"git push origin main"}')])] });
    renderWithQuery(<WaitingCalls chatId="chat-1" approvalId="a1" />);
    expect(await screen.findByText("git push origin main")).toBeInTheDocument();
    expect(listMessages).toHaveBeenCalledWith("chat-1", { threadId: "th-agent", recent: 6 });
  });

  it("says so when it cannot tell what would run", async () => {
    listApprovalsByChat.mockResolvedValue({ approvals: [approval({ threadId: undefined })] });
    renderWithQuery(<ApprovalCalls chatId="chat-1" approval={approval({ threadId: undefined })} />);
    expect(await screen.findByTestId("approval-calls-unknown")).toHaveTextContent("could not load what this would run");
    expect(listMessages).not.toHaveBeenCalled();
  });

  it("adds nothing to an approval that describes itself", () => {
    const { container } = renderWithQuery(<ApprovalCalls chatId="chat-1" approval={approval({ approvalType: ApprovalType.TOOL_CALL })} />);
    expect(container).toBeEmptyDOMElement();
    expect(listMessages).not.toHaveBeenCalled();
  });

  it("a workflow's own question, with no call waiting, has none", () => {
    expect(waitingCalls([assistant(1, [call("c0", "{}")]), result(2, "c0")])).toEqual([]);
    expect(waitingCalls([assistant(1, [{ type: ContentBlockType.TEXT, content: "Here is the plan." }])])).toEqual([]);
  });

  it("leaves no argument out", () => {
    expect(callText('{"command":"deploy","env":{"FORCE":"1"},"timeout":60}')).toBe('deploy\nenv: {"FORCE":"1"}\ntimeout: 60');
    expect(callText('{"file_path":"/a.ts","new_string":"x"}')).toBe("file_path: /a.ts\nnew_string: x");
    expect(callText("not json")).toBe("not json");
  });
});
