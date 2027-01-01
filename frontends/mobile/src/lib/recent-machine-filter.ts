import { useEffect, useLayoutEffect, useMemo, useReducer, useRef, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import {
  NO_MACHINE,
  chatMatchesMachineFilter,
  countByMachine,
  defaultMachineDaemon,
  effectiveMachineFilter,
  machineResolver,
  machinesInOrg,
  type MachineFilter,
} from "@reliantlabs/app-core/machine-filter";
import { ChatActivity, type Chat } from "../gen/reliant/v1/chat_pb";
import { DaemonRegistryService, DaemonStatus } from "../gen/reliant/v1/daemon_registry_pb";
import type { ListWorktreesResponse } from "../gen/reliant/v1/worktree_pb";
import { PERSON_MODE } from "./auth/person";
import { getIdentityEpoch } from "./auth/session-token";
import { connectClient, transportForIdentity } from "./connect";
import { listMachineOrganizations } from "./control-plane-read";
import {
  loadRecentMachinePreference,
  recentMachinePreferenceKey,
  saveRecentMachinePreference,
} from "./recent-machine-filter-preference";
import { usePollInterval } from "../shell/context";

/** Sidebar uses only worktrees already fetched by the new-chat composer. */
export function useRecentMachineFilter({
  enabled,
  subject,
  activeOrgId,
  defaultOrgId,
  multiOrg,
  chats,
}: {
  enabled: boolean;
  subject: string;
  activeOrgId?: string | null;
  defaultOrgId?: string;
  multiOrg: boolean;
  chats: Chat[];
}) {
  const client = useQueryClient();
  const epoch = getIdentityEpoch();
  const [, changed] = useReducer((n: number) => n + 1, 0);
  useEffect(
    () =>
      client.getQueryCache().subscribe((event) => {
        if (event.query.queryKey[0] !== "chat-worktrees") return;
        // The sidebar reads cached rows, not observer options. An options event
        // can come from the composer every render, even with its query disabled.
        // Rendering in response would make the composer publish new options again.
        if (
          event.type === "added" || // Can include initial or hydrated data.
          event.type === "removed" ||
          (event.type === "updated" &&
            (event.action.type === "success" || event.action.type === "setState"))
        ) {
          changed();
        }
      }),
    [client],
  );
  const registryPoll = usePollInterval(30_000);
  const orgPoll = usePollInterval(60_000);
  const registryQuery = useQuery({
    queryKey: ["recent-machine-registry", epoch],
    enabled,
    queryFn: ({ signal }) =>
      connectClient(DaemonRegistryService, transportForIdentity(epoch)).listDaemons({}, { signal }),
    staleTime: 15_000,
    refetchOnWindowFocus: true,
    refetchInterval: registryPoll,
    refetchIntervalInBackground: false,
  });
  const orgQuery = useQuery({
    queryKey: ["recent-machine-orgs", epoch],
    enabled: enabled && multiOrg && PERSON_MODE,
    queryFn: ({ signal }) => listMachineOrganizations(signal),
    staleTime: 60_000,
    refetchOnWindowFocus: true,
    refetchInterval: orgPoll,
    refetchIntervalInBackground: false,
  });
  const preferenceKey =
    enabled && subject && activeOrgId ? recentMachinePreferenceKey(subject, activeOrgId) : null;
  // Returning to the same durable key must not revive a previous menu or read.
  const scope = useMemo(
    () => ({ epoch, enabled, subject, activeOrgId, preferenceKey }),
    [epoch, enabled, subject, activeOrgId, preferenceKey],
  );
  const [selection, setSelection] = useState<{ scope: typeof scope; value: MachineFilter }>();
  const currentScope = useRef<typeof scope | null>(null);
  useLayoutEffect(() => {
    currentScope.current = scope;
    return () => {
      currentScope.current = null;
    };
  }, [scope]);
  const revision = useRef(0);
  useEffect(() => {
    if (!preferenceKey) return;
    let cancelled = false;
    const started = revision.current;
    void loadRecentMachinePreference(preferenceKey).then((value) => {
      if (!cancelled && currentScope.current === scope && revision.current === started) {
        setSelection({ scope, value });
      }
    });
    return () => {
      cancelled = true;
    };
  }, [preferenceKey, scope]);
  const ready =
    enabled &&
    !!registryQuery.data &&
    !registryQuery.isError &&
    (!multiOrg || (PERSON_MODE && !!activeOrgId && !!orgQuery.data && !orgQuery.isError));
  const allMachines = registryQuery.data?.daemons ?? [];
  const selected = ready
    ? effectiveMachineFilter(selection?.scope === scope ? selection.value : null, allMachines)
    : null;
  const machines = ready
    ? machinesInOrg(
        allMachines,
        multiOrg ? orgQuery.data : undefined,
        activeOrgId ?? null,
        defaultOrgId ?? "",
        selected ?? [],
      )
    : [];
  const filter = machines.length >= 2 ? selected : null;
  const defaultMachine = defaultMachineDaemon(
    allMachines,
    (d) => d.status === DaemonStatus.ACTIVE || d.status === DaemonStatus.IDLE,
    (d) => d.status === DaemonStatus.PENDING || d.status === DaemonStatus.SUSPENDED,
  );
  const workspaces = client
    .getQueriesData<ListWorktreesResponse>({ queryKey: ["chat-worktrees"] })
    .flatMap(([, data]) =>
      (data?.worktrees ?? []).map((w) => ({ id: w.id, is_main: w.isMain, daemon_id: w.daemonId })),
    );
  const context = machineResolver(defaultMachine?.daemonId, workspaces);
  const includeNoMachine = chats.some((chat) => chat.noMachine) || !!filter?.includes(NO_MACHINE);
  const counts = countByMachine(
    chats,
    context,
    (chat) =>
      chat.activity === ChatActivity.AWAITING_INPUT ||
      chat.activity === ChatActivity.ERROR ||
      chat.unread,
  );
  return {
    chats: filter
      ? chats.filter((chat) => chat.generalChat || chatMatchesMachineFilter(chat, filter, context))
      : chats,
    menu:
      ready && machines.length >= 2
        ? {
            machines,
            filter,
            counts,
            includeNoMachine,
            setFilter: (value: MachineFilter) => {
              if (currentScope.current !== scope) return;
              revision.current++;
              setSelection({ scope, value });
              if (preferenceKey) saveRecentMachinePreference(preferenceKey, value);
            },
          }
        : undefined,
  };
}
