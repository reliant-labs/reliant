// Copyright (c) 2026 Reliant Labs

/**
 * Where a new chat would run if it started now (ChatService.GetNewChatMachine):
 * the user's default machine when they set one that has the project, else the
 * least busy machine that does. The server places the chat by the same rule,
 * so what the picker names is where it goes. Load moves, so the answer is
 * re-read while the screen is open.
 *
 * An older server does not serve it (Unimplemented): the picker then offers no
 * Automatic choice and names the machine lib/chatMachine defaultMachineDaemon
 * works out, as before (api/rpcErrorPolicy PROBED_PROCEDURES).
 */

import { useQuery } from "@tanstack/react-query";
import { Code, ConnectError } from "@connectrpc/connect";

import type { NewChatMachinePreview } from "@/lib/chatMachine";
import { shouldRetryQuery } from "@/lib/queryRetry";

import { chatServiceQueries } from "./chat-service-hooks_gen";

const REFRESH_MS = 30_000;

export interface NewChatMachineInput {
  projectId: string | undefined;
  /** The other projects of a group chat: all of them must be on the machine. */
  attachedProjectIds?: string[];
  /** The workflow it runs; unset is the user's default. */
  workflow?: string;
  enabled?: boolean;
}

export function useNewChatMachine({
  projectId,
  attachedProjectIds = [],
  workflow = "",
  enabled = true,
}: NewChatMachineInput): NewChatMachinePreview | undefined {
  const { data } = useQuery({
    ...chatServiceQueries.getNewChatMachine({ projectId: projectId ?? "", attachedProjectIds, workflow }),
    enabled: enabled && !!projectId,
    staleTime: 0,
    refetchInterval: (query) => (query.state.error ? false : REFRESH_MS),
    retry: (count, error) =>
      !(error instanceof ConnectError && error.code === Code.Unimplemented) && shouldRetryQuery(count, error),
  });
  // On no machine yet: the web names the one a clone is landing on, which the
  // server's answer (any machine of the user's) does not know about.
  if (!data || data.machines.length === 0) return undefined;
  return {
    daemonId: data.daemonId || undefined,
    automatic: data.automatic,
    leastBusyDaemonId: data.leastBusyDaemonId || undefined,
    machineCount: data.machines.length,
  };
}
