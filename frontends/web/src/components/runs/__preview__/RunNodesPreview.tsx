// Copyright (c) 2026 Reliant Labs

/**
 * DEV-ONLY proving harness for a run's node executions. NOT a product surface.
 *
 * The real RunNodes section of the run page, over the shop fixture pack plus a
 * GetRun overlay, for looking at in every colour scheme and at a phone's
 * width. Mock data only.
 *
 *   /run-nodes-preview                    light
 *   …?dark=1&scheme=pure-black            dark
 */

import { useEffect, useMemo } from "react";
import { useSearch } from "@tanstack/react-router";
import { create } from "@bufbuild/protobuf";

import { WorkflowState, WorkflowStopReason } from "@/gen/reliant/v1/chat_pb";
import { GetRunResponseSchema, RunService } from "@/gen/reliant/v1/run_pb";
import { answering } from "@/fixtures/overlay";
import { FixturePreview } from "@/fixtures/preview";
import { SHOP_SERVE, shopPack } from "@/fixtures/shop";

import { RunNodes } from "../RunNodes";

const SHOP = shopPack();
const RUN = "run-nightly-build";
const MINUTE = 60_000;

/** A finished build: two steps that ran commands, one that ran none. */
function run(now: number) {
  const node = (nodeId: string, startedAgo: number, durationMs: number, extra: Record<string, unknown> = {}) => ({
    id: nodeId,
    workflowId: RUN,
    nodeId,
    nodePath: nodeId,
    status: "completed",
    attempt: 1,
    durationMs: BigInt(durationMs),
    startedAt: new Date(now - startedAgo).toISOString(),
    completedAt: new Date(now - startedAgo + durationMs).toISOString(),
    ...extra,
  });
  return create(GetRunResponseSchema, {
    run: { id: RUN, state: WorkflowState.STOPPED, stopReason: WorkflowStopReason.COMPLETED },
    usage: { cpuMs: 2_712_000n, peakMemoryBytes: 6_340_000_000n, writtenBytes: 53_100_000_000n },
    nodes: [
      node("publish", 4 * MINUTE, 38_000, { exitCode: 0, usage: { cpuMs: 2_400n, peakMemoryBytes: 88_000_000n, writtenBytes: 1_200_000n } }),
      node("review", 9 * MINUTE, 240_000),
      node("build", 31 * MINUTE, 1_290_000, { exitCode: 0, usage: { cpuMs: 2_655_000n, peakMemoryBytes: 6_340_000_000n, writtenBytes: 52_800_000_000n } }),
    ],
  });
}

type PreviewSearch = { dark?: string; scheme?: string };

export default function RunNodesPreview() {
  const search = useSearch({ strict: false }) as PreviewSearch;
  const dark = !!search.dark && search.dark !== "0";
  const scheme = search.scheme ?? "reliant";
  // One clock read per mount: the fixture is relative to it.
  const now = useMemo(() => Date.now(), []);
  const fixtures = useMemo(() => answering("run-nodes", RunService.method.getRun, () => run(now)), [now]);

  useEffect(() => {
    document.documentElement.classList.toggle("dark", dark);
    document.documentElement.setAttribute("data-color-scheme", scheme);
  }, [dark, scheme]);

  return (
    <FixturePreview pack={SHOP} overlay={fixtures} serve={SHOP_SERVE}>
      <div className="min-h-screen bg-background text-foreground" data-testid="run-nodes-preview">
        <RunNodes workflowId={RUN} />
      </div>
    </FixturePreview>
  );
}
