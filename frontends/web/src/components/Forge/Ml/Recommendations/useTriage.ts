// Copyright (c) 2026 Reliant Labs

/**
 * The inbox's triage writes (AssignMlFinding, SnoozeMlFinding,
 * ResolveMlFinding, ReopenMlFinding), each with the reason the rpc requires.
 * On success every ML read of the org is invalidated, so the inbox and the
 * finding's history re-read what the server stored.
 */

import { timestampFromMs } from "@bufbuild/protobuf/wkt";
import { useMutation, useQueryClient } from "@tanstack/react-query";

import type { MlFinding } from "@/gen/controlplane/services/ml_early_access/v1/ml_early_access_pb";
import { mlKeys } from "@/hooks/ml-queries";
import { useMlApi } from "@/services/controlPlane/ml/MlApiContext";

import { useMlGate } from "../MlParts";

export type TriageRequest =
  | { action: "assign"; findingId: string; reason: string; assignee: string }
  | { action: "snooze"; findingId: string; reason: string; untilMs: number }
  | { action: "resolve"; findingId: string; reason: string }
  | { action: "reopen"; findingId: string; reason: string };

export function useTriage() {
  const api = useMlApi();
  const { orgId } = useMlGate();
  const qc = useQueryClient();
  return useMutation({
    mutationKey: [...mlKeys.all(orgId), "triage"],
    mutationFn: async (r: TriageRequest): Promise<MlFinding | undefined> => {
      const { findingId, reason } = r;
      const out =
        r.action === "assign"
          ? await api.read(orgId, "assignMlFinding", { findingId, reason, assignee: r.assignee })
          : r.action === "snooze"
            ? await api.read(orgId, "snoozeMlFinding", { findingId, reason, until: timestampFromMs(r.untilMs) })
            : r.action === "resolve"
              ? await api.read(orgId, "resolveMlFinding", { findingId, reason })
              : await api.read(orgId, "reopenMlFinding", { findingId, reason });
      if (out.kind !== "ok") throw new Error(out.kind === "not-entitled" ? "This organization is not entitled to ML." : "This control plane cannot triage findings yet.");
      return out.data.finding;
    },
    onSuccess: () => qc.invalidateQueries({ queryKey: mlKeys.all(orgId) }),
  });
}
