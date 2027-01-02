import { FAILED_SEND_PREFIX } from "@reliantlabs/sdk/client";
import { createFoldKeys } from "@reliantlabs/app-core/transcript-timeline";
import { useQuery } from "@tanstack/react-query";
import { useMemo, useState } from "react";

import type { Chat } from "../gen/reliant/v1/chat_pb";
import { WaitService, WaitState, type Wait } from "../gen/reliant/v1/wait_pb";
import { connectClient } from "./connect";
import { spawnProjection, withRunPaused, type SpawnActivity } from "./spawn-activity";
import { questionProjection } from "./surfaced-question";
import { transcriptRows, type TranscriptMessage, type TranscriptState } from "./transcript-rows";

const waitService = connectClient(WaitService);

/** A transcript row joined to what the call it shows is about. */
export type TranscriptRow = TranscriptMessage & {
  unconfirmed: boolean;
  spawn?: SpawnActivity | null;
  question?: { status: string; text?: string } | null;
  wait?: { title: string; status: string };
  prompt?: string;
};

/** The rows of a chat's transcript, or of one sub-agent's (`thread`). */
export function useTranscriptRows(
  state: TranscriptState,
  chat: Chat,
  {
    ownerDetails,
    waits,
    runPaused,
    thread,
  }: { ownerDetails: boolean; waits: boolean; runPaused: boolean; thread?: string },
): TranscriptRow[] {
  // Fold keys outlive each rebuild, so an older page does not remount a fold.
  const [foldKeys] = useState(createFoldKeys);
  const viewer = !!chat.viewerAccess;
  const timeline = useMemo(
    () => transcriptRows(state, { ownerDetails, viewer, foldKeys, thread }),
    [state, ownerDetails, viewer, foldKeys, thread],
  );
  const projectQuestion = useMemo(
    () => (ownerDetails ? questionProjection(state) : undefined),
    [state, ownerDetails],
  );
  // A bounded, chat-scoped snapshot; absence from a page is never evidence of
  // absence. The SDK does not expose the waits refetch event, so do not claim
  // an open snapshot is still live or poll in the background.
  const canReadWaitDetails = waits && state.chatId === chat.id;
  const waitSnapshot = useQuery({
    queryKey: ["chat-waits-snapshot", chat.id],
    enabled: canReadWaitDetails && !!chat.id && timeline.some((row) => row.surfacedWait),
    queryFn: ({ signal }) => waitService.listWaits({ chatId: chat.id, pageSize: 100 }, { signal }),
    refetchOnWindowFocus: "always",
  });
  const waitsByCall = useMemo(() => {
    const index = new Map<string, Wait | null>();
    if (!canReadWaitDetails || waitSnapshot.isError) return index;
    for (const wait of waitSnapshot.data?.waits ?? []) {
      if (wait.chatId !== chat.id || !wait.toolCallId) continue;
      index.set(wait.toolCallId, index.has(wait.toolCallId) ? null : wait);
    }
    return index;
  }, [canReadWaitDetails, chat.id, waitSnapshot.data, waitSnapshot.isError]);
  const { chatId, messages, streaming, threads, toolCalls, workflowStatus } = state;
  // Someone the chat is shared with may open its agents too, as on web.
  const projectSpawn = useMemo(
    () =>
      spawnProjection(
        { chatId, messages, streaming, threads, toolCalls, workflowStatus },
        ownerDetails,
      ),
    [chatId, messages, streaming, threads, toolCalls, workflowStatus, ownerDetails],
  );
  return useMemo(() => {
    return timeline.flatMap((message): TranscriptRow[] => {
      const { work } = message;
      const prompt =
        message.surfaced === "machine"
          ? chat.noMachine
            ? "The agent needs a machine. Connect one in the web app."
            : "The agent asked for a machine."
          : message.surfaced === "automation"
            ? "Automation drafted. Review and create it in the web app."
            : undefined;
      const spawned = projectSpawn(message);
      const spawn = spawned && withRunPaused(spawned, runPaused);
      const question = projectQuestion?.(message);
      const waitCall = message.surfacedWait ? message.contentBlocks[0]?.toolCallId : undefined;
      const storedWait = waitCall ? waitsByCall.get(waitCall) : undefined;
      const wait = message.surfacedWait
        ? {
            title: storedWait?.title || "Wait",
            status: storedWait
              ? storedWait.state === WaitState.CANCELLED
                ? "Cancelled"
                : storedWait.state === WaitState.DELIVERED
                  ? "Result delivered"
                  : storedWait.state === WaitState.RESOLVED
                    ? "Resolved"
                    : storedWait.state === WaitState.OPEN
                      ? "Registered"
                      : "Status unknown"
              : "Status unknown",
          }
        : undefined;
      const unconfirmed = message.id.startsWith(FAILED_SEND_PREFIX);
      if (
        !message.body &&
        message.attachments.length === 0 &&
        !unconfirmed &&
        !work &&
        !spawn &&
        !question &&
        !wait &&
        !prompt
      )
        return [];
      return [{ ...message, unconfirmed, spawn, question, wait, prompt }];
    });
  }, [timeline, projectSpawn, projectQuestion, waitsByCall, chat.noMachine, runPaused]);
}
