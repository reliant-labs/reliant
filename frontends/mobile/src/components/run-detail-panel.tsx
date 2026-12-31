import { useQuery } from "@tanstack/react-query";
import { ScrollView, Text } from "react-native";

import { WorkflowState, WorkflowStopReason } from "../gen/reliant/v1/chat_pb";
import { readRunDetail } from "../lib/run-detail";
import { usePalette } from "../lib/theme";
import { Action } from "./action";

function status(state: WorkflowState, reason: WorkflowStopReason): string {
  if (state === WorkflowState.ACTIVE) return "Running";
  if (state === WorkflowState.PENDING) return "Starting";
  if (state !== WorkflowState.STOPPED) return "Status unavailable";
  if (reason === WorkflowStopReason.COMPLETED) return "Completed";
  if (reason === WorkflowStopReason.FAILED) return "Failed";
  if (reason === WorkflowStopReason.PAUSED) return "Paused";
  return "Stopped";
}

/** This view deliberately does not open a writable conversation or execution diagnostics. */
export function RunDetailPanel({ runId, orgId }: { runId: string; orgId?: string }) {
  const c = usePalette();
  const detail = useQuery({
    queryKey: ["run-detail", orgId, runId],
    queryFn: async ({ signal }) => (await readRunDetail(runId, orgId, signal)) ?? null,
    enabled: !!orgId,
    gcTime: 0,
    refetchInterval: 15_000,
    retry: false,
  });
  // Never retain a previously authorized result across a failed refresh.
  const data = !detail.isError && !detail.isFetching ? detail.data : undefined;
  return (
    <ScrollView contentContainerStyle={{ padding: 16, gap: 12 }}>
      {detail.isFetching ? <Text style={{ color: c.quiet }}>Loading run…</Text> : null}
      {!detail.isFetching && (!orgId || (!detail.isError && !data)) ? (
        <Text style={{ color: c.quiet }}>Run unavailable in this organization.</Text>
      ) : null}
      {detail.isError ? (
        <>
          <Text style={{ color: c.quiet }}>Run unavailable.</Text>
          <Action label="Retry run" colors={c} onPress={() => void detail.refetch()} />
        </>
      ) : null}
      {data ? (
        <>
          <Text
            accessibilityRole="header"
            style={{ color: c.ink, fontSize: 18, fontWeight: "600" }}
          >
            {data.title || "Untitled run"}
          </Text>
          <Text style={{ color: c.ink }}>
            {status(data.workflowState, data.workflowStopReason)}
          </Text>
          {data.workflowName ? <Text style={{ color: c.quiet }}>{data.workflowName}</Text> : null}
        </>
      ) : null}
    </ScrollView>
  );
}
