/**
 * A wait's result (AgentMessageKind.WAIT_RESULT) is a system notice, never a
 * user bubble or another agent's mail: met, timed out, failed or cancelled,
 * with the note the agent left itself. Read from the stored wait when
 * WaitService answers, else from the body. A kind this page does not know
 * still renders, as the agent-mail line it always was.
 */

import { render, screen } from "@testing-library/react";
import { QueryClientProvider } from "@tanstack/react-query";
import { create } from "@bufbuild/protobuf";
import { Code, ConnectError } from "@connectrpc/connect";
import { afterEach, beforeEach, describe, expect, it } from "vitest";

import type { Message } from "../../../api/client";
import { AgentMessageKind, ContentBlockType } from "../../../gen/reliant/v1/chat_pb";
import { WaitOutcome, WaitSchema, WaitState, type Wait } from "../../../gen/reliant/v1/wait_pb";
import { setTransport } from "../../../lib/connect";
import { queryClient } from "../../../lib/query-client";
import { mockTransport } from "../../../lib/test-utils";
import { AgentMessageCard } from "../AgentMessageCard";

const CHAT_ID = "chat-wait";

function resultMessage(body: string, kind: AgentMessageKind = AgentMessageKind.WAIT_RESULT, id = "m-result"): Message {
  return {
    id,
    chatId: CHAT_ID,
    sender: { threadId: CHAT_ID, title: "", kind, subject: "PR #1234 merged" },
    contentBlocks: [{ type: ContentBlockType.TEXT, content: body }],
  } as unknown as Message;
}

const MET_BODY = [
  "Wait resolved: PR reliant-labs/reliant#1234 merged (merge commit 3f9c2ab) — waited 1d 3h.",
  "Condition (any): github.pr #1234 merged",
  "Your note: Rebase #1240 onto main.",
].join("\n");

let waits: Wait[] = [];
let unimplemented = false;

beforeEach(() => {
  queryClient.clear();
  waits = [];
  unimplemented = false;
  setTransport(
    mockTransport({
      "WaitService.ListWaits": async () => {
        if (unimplemented) throw new ConnectError("ListWaits is not available yet", Code.Unimplemented);
        return { waits };
      },
    }),
  );
});
afterEach(() => queryClient.clear());

function renderCard(message: Message) {
  return render(
    <QueryClientProvider client={queryClient}>
      <AgentMessageCard message={message} chatId={CHAT_ID} />
    </QueryClientProvider>,
  );
}

describe("WaitResultNotice", () => {
  it("reads a met wait from its body when WaitService does not answer", () => {
    unimplemented = true;
    renderCard(resultMessage(MET_BODY));
    const notice = screen.getByTestId("wait-result-notice");
    expect(notice).toHaveAttribute("data-status", "met");
    expect(screen.getByTestId("wait-result-heading")).toHaveTextContent("Wait resolved");
    expect(screen.getByTestId("wait-result-summary")).toHaveTextContent("PR reliant-labs/reliant#1234 merged");
    expect(screen.getByTestId("wait-result-note")).toHaveTextContent("Rebase #1240 onto main.");
    expect(screen.queryByTestId("agent-message-card")).toBeNull();
  });

  it("reads a timeout", () => {
    unimplemented = true;
    renderCard(resultMessage("Wait timed out after 3d: PR #1234 still open (last checked 2 min ago)"));
    expect(screen.getByTestId("wait-result-heading")).toHaveTextContent("Wait timed out");
    expect(screen.getByTestId("wait-result-summary")).toHaveTextContent("PR #1234 still open");
  });

  it("takes the outcome from the stored wait, and says when checks had stopped", async () => {
    waits = [
      create(WaitSchema, {
        id: "w_1",
        chatId: CHAT_ID,
        state: WaitState.DELIVERED,
        outcome: WaitOutcome.TIMED_OUT,
        degraded: "github_reconnect_needed",
        deliveredMessageId: "m-result",
        resumeNote: "Ship it.",
      }),
    ];
    renderCard(resultMessage("Something this page has never seen"));
    expect(await screen.findByTestId("wait-result-degraded")).toHaveTextContent("Reconnect GitHub to keep checking");
    expect(screen.getByTestId("wait-result-notice")).toHaveAttribute("data-status", "timed_out");
    expect(screen.getByTestId("wait-result-note")).toHaveTextContent("Ship it.");
  });

  it("shows a cancelled wait as cancelled", async () => {
    waits = [
      create(WaitSchema, { id: "w_1", chatId: CHAT_ID, state: WaitState.CANCELLED, deliveredMessageId: "m-result" }),
    ];
    renderCard(resultMessage("Wait cancelled"));
    expect(await screen.findByText("Wait cancelled")).toBeInTheDocument();
    expect(screen.getByTestId("wait-result-notice")).toHaveAttribute("data-status", "cancelled");
  });

  it("still shows a body it cannot place, as a wait result", () => {
    unimplemented = true;
    renderCard(resultMessage("A shape from a newer server"));
    expect(screen.getByTestId("wait-result-heading")).toHaveTextContent("Wait result");
  });

  it("falls back to the agent-mail line for a kind this page does not know", () => {
    renderCard(resultMessage("hello", 99 as AgentMessageKind));
    expect(screen.getByTestId("agent-message-card")).toBeInTheDocument();
    expect(screen.queryByTestId("wait-result-notice")).toBeNull();
  });
});
