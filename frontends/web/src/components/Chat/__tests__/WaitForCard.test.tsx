/**
 * The wait_for card and the composer's waiting band: what the chat waits for
 * in plain words, the countdown to its timeout, Cancel through CancelWait, the
 * reconnect line of a degraded wait, and — on a server that does not serve
 * WaitService — the transcript's own account, with no Cancel and no error.
 */

import { act, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClientProvider } from "@tanstack/react-query";
import { create } from "@bufbuild/protobuf";
import { timestampFromMs } from "@bufbuild/protobuf/wkt";
import { Code, ConnectError } from "@connectrpc/connect";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import {
  GitHubPullRequestCondition_Until,
  WaitConditionSchema,
  WaitMode,
  WaitOutcome,
  WaitSchema,
  WaitState,
  type Wait,
} from "../../../gen/reliant/v1/wait_pb";
import { setTransport } from "../../../lib/connect";
import { queryClient } from "../../../lib/query-client";
import { mockTransport } from "../../../lib/test-utils";
import { triggerRefetch } from "../../../store/refetchStore";
import { WaitForCard } from "../WaitForCard";
import { WaitingNote } from "../WaitingNote";

const CHAT_ID = "chat-wait";
const TOOL_CALL = "call_wait_1";
const NOW = Date.parse("2026-12-16T10:00:00Z");
const HOUR = 3_600_000;

const input = JSON.stringify({
  conditions: [{ kind: "github.pr", repo: "reliant-labs/reliant", number: 5180, until: "merged" }],
  mode: "any",
  timeout: "1d",
  resume_note: "Rebase #5190 onto main.",
});
const result = JSON.stringify({
  wait_id: "w_1",
  state: "open",
  deadline: new Date(NOW + 23 * HOUR + 30 * 60_000).toISOString(),
});

function storedWait(overrides: Omit<Partial<Wait>, "$typeName" | "$unknown"> = {}): Wait {
  return create(WaitSchema, {
    id: "w_1",
    chatId: CHAT_ID,
    toolCallId: TOOL_CALL,
    title: "PR #5180 merged",
    mode: WaitMode.ANY,
    conditions: [
      create(WaitConditionSchema, {
        kind: {
          case: "githubPullRequest",
          value: { repository: "reliant-labs/reliant", number: 5180, until: GitHubPullRequestCondition_Until.MERGED },
        },
      }),
    ],
    resumeNote: "Rebase #5190 onto main.",
    deadline: timestampFromMs(NOW + 23 * HOUR + 30 * 60_000),
    state: WaitState.OPEN,
    ...overrides,
  });
}

const server = vi.hoisted(() => ({
  waits: [] as Wait[],
  unimplemented: false,
  cancel: vi.fn(),
}));

function install() {
  setTransport(
    mockTransport({
      "WaitService.ListWaits": async () => {
        if (server.unimplemented) throw new ConnectError("ListWaits is not available yet", Code.Unimplemented);
        return { waits: server.waits };
      },
      "WaitService.CancelWait": async (req) => {
        const { waitId, reason } = req as { waitId: string; reason: string };
        server.cancel(waitId, reason);
        server.waits = server.waits.map((w) =>
          w.id === waitId ? { ...w, state: WaitState.CANCELLED, outcome: WaitOutcome.CANCELLED, cancelledBy: "user" } : w,
        );
        return { wait: server.waits.find((w) => w.id === waitId) };
      },
    }),
  );
}

function withQuery(node: React.ReactNode) {
  return render(<QueryClientProvider client={queryClient}>{node}</QueryClientProvider>);
}

beforeEach(() => {
  vi.useFakeTimers({ shouldAdvanceTime: true, now: NOW });
  queryClient.clear();
  server.waits = [];
  server.unimplemented = false;
  server.cancel.mockReset();
  install();
});
afterEach(() => {
  vi.useRealTimers();
  queryClient.clear();
});

describe("WaitForCard", () => {
  it("says what the chat waits for, the countdown, and cancels through CancelWait", async () => {
    server.waits = [storedWait()];
    const user = userEvent.setup({ advanceTimers: vi.advanceTimersByTime });
    withQuery(<WaitForCard chatId={CHAT_ID} toolCallId={TOOL_CALL} input={input} result={result} />);

    expect(screen.getByTestId("wait-for-headline")).toHaveTextContent("Waiting for PR #5180 to merge");
    expect(screen.getByTestId("wait-for-status")).toHaveTextContent("times out in 23h");
    expect(screen.getByTestId("wait-conditions")).toHaveTextContent("PR reliant-labs/reliant#5180 merged");
    expect(screen.getByTestId("wait-for-note")).toHaveTextContent("Rebase #5190 onto main.");

    // The countdown moves on its own.
    await act(async () => {
      vi.advanceTimersByTime(14 * HOUR);
    });
    expect(screen.getByTestId("wait-for-status")).toHaveTextContent("times out in 9h 30m");

    await user.click(await screen.findByRole("button", { name: "Cancel" }));
    await waitFor(() => expect(server.cancel).toHaveBeenCalledWith("w_1", "Cancelled from the chat"));
    // Cancelled: the card settles to one line saying who cancelled.
    expect(await screen.findByTestId("wait-for-summary")).toHaveTextContent("Cancelled by you");
  });

  it("without WaitService, shows the transcript's account, with no Cancel and no error", async () => {
    server.unimplemented = true;
    withQuery(<WaitForCard chatId={CHAT_ID} toolCallId={TOOL_CALL} input={input} result={result} />);

    expect(screen.getByTestId("wait-for-headline")).toHaveTextContent("Waiting for PR #5180 to merge");
    expect(screen.getByTestId("wait-for-status")).toHaveTextContent("times out in 23h");
    await act(async () => {
      await vi.advanceTimersByTimeAsync(1_000);
    });
    expect(screen.queryByRole("button", { name: "Cancel" })).toBeNull();
    expect(screen.queryByRole("alert")).toBeNull();
  });

  it("before the call answers, shows the conditions and the timeout it asked for", () => {
    server.unimplemented = true;
    withQuery(<WaitForCard chatId={CHAT_ID} toolCallId={TOOL_CALL} input={input} />);
    expect(screen.getByTestId("wait-for-card")).toHaveAttribute("data-phase", "registering");
    expect(screen.getByTestId("wait-for-status")).toHaveTextContent("Setting up the wait…");
  });

  it("asks for a GitHub reconnect while a wait is degraded", async () => {
    server.waits = [storedWait({ degraded: "github_reconnect_needed" })];
    withQuery(<WaitForCard chatId={CHAT_ID} toolCallId={TOOL_CALL} input={input} result={result} />);
    expect(await screen.findByTestId("wait-degraded")).toHaveTextContent("Reconnect GitHub to keep checking");
    expect(screen.getByRole("button", { name: "Reconnect GitHub to keep checking" })).toBeInTheDocument();
  });

  it("re-reads on the chat's waits refetch: a met wait settles to one line", async () => {
    server.waits = [storedWait()];
    withQuery(<WaitForCard chatId={CHAT_ID} toolCallId={TOOL_CALL} input={input} result={result} />);
    expect(await screen.findByRole("button", { name: "Cancel" })).toBeInTheDocument();

    server.waits = [
      storedWait({ state: WaitState.DELIVERED, outcome: WaitOutcome.MET, resolvedAt: timestampFromMs(NOW + HOUR) }),
    ];
    act(() => triggerRefetch("waits", CHAT_ID));
    await act(async () => {
      await vi.advanceTimersByTimeAsync(500);
    });
    expect(await screen.findByTestId("wait-for-summary")).toHaveTextContent("Condition met");
  });
});

describe("WaitingNote", () => {
  it("reads 'Waiting for PR #5180 to merge · times out in 23h · Cancel'", async () => {
    server.waits = [storedWait()];
    const user = userEvent.setup({ advanceTimers: vi.advanceTimersByTime });
    withQuery(<WaitingNote chatId={CHAT_ID} />);

    const row = await screen.findByTestId("waiting-note-row");
    expect(row).toHaveTextContent("Waiting for PR #5180 to merge");
    expect(row).toHaveTextContent("times out in 23h");
    await user.click(screen.getByRole("button", { name: "Cancel" }));
    await waitFor(() => expect(server.cancel).toHaveBeenCalledWith("w_1", "Cancelled from the chat"));
    // Nothing left waiting: the band goes.
    await waitFor(() => expect(screen.queryByTestId("waiting-note")).toBeNull());
  });

  it("names several waits as one line that opens to each", async () => {
    server.waits = [storedWait(), storedWait({ id: "w_2", toolCallId: "call_wait_2" })];
    const user = userEvent.setup({ advanceTimers: vi.advanceTimersByTime });
    withQuery(<WaitingNote chatId={CHAT_ID} />);
    await user.click(await screen.findByRole("button", { name: /Waiting on 2 conditions/ }));
    expect(screen.getAllByTestId("waiting-note-row")).toHaveLength(2);
  });

  it("shows the reconnect line of a degraded wait", async () => {
    server.waits = [storedWait({ degraded: "github_reconnect_needed" })];
    withQuery(<WaitingNote chatId={CHAT_ID} />);
    expect(await screen.findByTestId("wait-degraded")).toHaveTextContent("Reconnect GitHub to keep checking");
  });

  it("renders nothing when WaitService does not answer", async () => {
    server.unimplemented = true;
    withQuery(<WaitingNote chatId={CHAT_ID} />);
    await act(async () => {
      await vi.advanceTimersByTimeAsync(1_000);
    });
    expect(screen.queryByTestId("waiting-note")).toBeNull();
  });
});
