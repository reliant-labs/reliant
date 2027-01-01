import { Code, ConnectError } from "@connectrpc/connect";
import { useQuery } from "@tanstack/react-query";
import { ScrollView, Text } from "react-native";

import { readRunDetail } from "../lib/run-detail";
import { runDetailStatus } from "../lib/run-detail-status";
import { usePalette } from "../lib/theme";
import { Action } from "./action";
import { usePollInterval } from "../shell/context";

/** This view deliberately does not open a writable conversation or execution diagnostics. */
export function RunDetailPanel({ runId, orgId }: { runId: string; orgId?: string }) {
  const c = usePalette();
  const poll = usePollInterval(15_000);
  const detail = useQuery({
    queryKey: ["run-detail", orgId, runId],
    queryFn: async ({ signal }) => {
      try {
        return (await readRunDetail(runId, orgId, signal)) ?? null;
      } catch (error) {
        // Replace any cached projection on denial, even if later refetching.
        if (
          error instanceof ConnectError &&
          (error.code === Code.NotFound ||
            error.code === Code.PermissionDenied ||
            error.code === Code.Unauthenticated)
        )
          return null;
        throw error;
      }
    },
    enabled: !!orgId,
    gcTime: 0,
    refetchInterval: ({ state }) => (state.data === null ? false : poll),
    refetchOnMount: "always",
    retry: false,
  });
  // Keep verified data during ordinary polling, but hide it after any error.
  // Retiring the scope drops this observer and its identity-local cache.
  const data = orgId && !detail.isError ? detail.data : undefined;
  const loading = !!orgId && !data && detail.isPending;
  return (
    <ScrollView contentContainerStyle={{ padding: 16, gap: 12 }}>
      {loading ? <Text style={{ color: c.quiet }}>Loading run…</Text> : null}
      {!loading && (!orgId || (!detail.isError && !data)) ? (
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
          <Text style={{ color: c.ink }}>{runDetailStatus(data)}</Text>
          {data.workflowName ? <Text style={{ color: c.quiet }}>{data.workflowName}</Text> : null}
        </>
      ) : null}
    </ScrollView>
  );
}
