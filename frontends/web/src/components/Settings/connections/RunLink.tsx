// Copyright (c) 2026 Reliant Labs

/**
 * A link to the run a connection event or access request names. Those carry
 * the run's id, and a run's page is its chat's, so the click asks for the run
 * (GetRun) and opens its chat. A run with no chat (headless), or one the
 * viewer may not read, says so in a toast.
 */

import { useState } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { ExternalLink } from "lucide-react";

import { runServiceQueries } from "@/hooks/run-service-hooks_gen";
import { useOpenRun } from "@/components/runs/useOpenRun";
import { toast } from "@/lib/toast-manager";
import { cn } from "@/lib/utils";

export function RunLink({ runId, className }: { runId: string; className?: string }) {
  const queryClient = useQueryClient();
  const openRun = useOpenRun();
  const [opening, setOpening] = useState(false);
  if (!runId) return <span className="text-muted-foreground">—</span>;

  const open = async () => {
    setOpening(true);
    try {
      const { run } = await queryClient.fetchQuery(runServiceQueries.getRun({ runId }, { staleTime: 60_000 }));
      if (!run?.sessionId) {
        void toast.error("This run has no conversation to open.");
        return;
      }
      await openRun(run.sessionId);
    } catch (error) {
      void toast.error(error);
    } finally {
      setOpening(false);
    }
  };

  return (
    <button
      type="button"
      onClick={() => void open()}
      disabled={opening}
      title={runId}
      aria-label={`Open run ${runId}`}
      className={cn(
        "inline-flex max-w-full items-center gap-1 rounded-sm text-primary-ink hover:underline focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring disabled:opacity-60",
        className,
      )}
    >
      <span className="truncate font-mono">{runId.length > 12 ? `${runId.slice(0, 12)}…` : runId}</span>
      <ExternalLink className="size-3 shrink-0" aria-hidden="true" />
    </button>
  );
}
