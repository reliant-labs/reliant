// Copyright (c) 2026 Reliant Labs

/** The Queues view-models over the fixture world's answers. */

import { create } from "@bufbuild/protobuf";
import { describe, expect, it } from "vitest";

import { MlClusterQueueSchema, MlEarlyAccessService, MlPendingReason, MlQueuesSummarySchema, type GetMlQueuesResponse } from "@/gen/controlplane/services/ml_early_access/v1/ml_early_access_pb";
import { answerMl } from "@/fixtures/shop/handlers/ml";
import { attemptId, QUEUES, RUNS } from "@/fixtures/shop/model/ml/world";

import { filterPending, fmtQuantity, pendingGpus, podStartGantt, podStartSegments, queueQuotaKnown, queueRows, quotaGaps, reasonCounts, reasonKey, reasonText, selectionOf, summaryNumbers, topStage } from "../queuesModel";

const NOW = Date.UTC(2026, 10, 26, 15, 30);
const method = (name: string) => MlEarlyAccessService.methods.find((m) => m.localName === name)!;
const queues = () => answerMl(method("getMlQueues"), { orgId: "org" }, () => NOW) as unknown as GetMlQueuesResponse;

describe("queuesModel", () => {
  it("queueRows: one row per queue flavor, fill against nominal + borrowing limit", () => {
    const rows = queueRows(queues().queues);
    const research = rows.find((r) => r.key === QUEUES.research.id)!;
    expect(research.fill).toBe(1);
    expect(research.borrowed).toBe(16);
    expect(rows).toHaveLength(5);
  });

  it("a quota nobody reports is not collected: no fill, no fair share, one gap naming its source", () => {
    const q = queues();
    const serving = queueRows(q.queues).find((r) => r.key === QUEUES.serving.id)!;
    expect(serving).toMatchObject({ quota: "not-collected", fill: null });
    expect(serving.used).toBeGreaterThan(0);
    expect(queueQuotaKnown(q.queues.find((x) => x.id === QUEUES.serving.id)!)).toBe(false);
    expect(queueQuotaKnown(q.queues.find((x) => x.id === QUEUES.research.id)!)).toBe(true);
    const gaps = quotaGaps(q.queues);
    expect(gaps).toHaveLength(1);
    expect(gaps[0].queues).toEqual(["batch-offline", "serving"]);
    expect(gaps[0].source).toContain("spec.resourceGroups");
  });

  it("an older server's flavor (no quota_collection) reads as collected; a CPU flavor keys by resource", () => {
    const old = create(MlClusterQueueSchema, { id: "c/q", name: "q", flavors: [{ flavor: "h100", resource: "nvidia.com/gpu", nominal: 8, used: 4 }] });
    expect(queueRows([old])[0]).toMatchObject({ quota: "collected", fill: 0.5 });
    expect(quotaGaps([old])).toEqual([]);
    const mixed = create(MlClusterQueueSchema, { id: "c/m", name: "m", flavors: [{ flavor: "default", resource: "nvidia.com/gpu", used: 2 }, { flavor: "default", resource: "cpu", used: 2.5 }] });
    expect(new Set(queueRows([mixed]).map((r) => r.key)).size).toBe(2);
    expect(fmtQuantity(2.5, "cpu")).toBe("2.5");
    expect(fmtQuantity(2 ** 30, "memory")).toMatch(/GiB|GB/);
  });

  it("reasonCounts and filterPending by the reason's URL key", () => {
    const q = queues();
    const counts = reasonCounts(q.pending);
    expect(counts[0]).toMatchObject({ reason: MlPendingReason.INSUFFICIENT_QUOTA, key: "insufficient-quota", workloads: 3, gpus: 48 }); // the DPO ablation, sweep trial 5, support-sft-embed-ray
    expect(counts.find((c) => c.reason === MlPendingReason.INACTIVE_QUEUE)).toMatchObject({ key: "inactive-queue", label: "Inactive queue", workloads: 1 });
    expect(reasonCounts([{ ...q.pending[0], reason: MlPendingReason.UNSPECIFIED }])[0].label).toBe("Not classified");
    expect(counts.reduce((s, c) => s + c.workloads, 0)).toBe(q.pending.length);
    expect(filterPending(q.pending, reasonKey(MlPendingReason.UNTOLERATED_TAINT)).map((p) => p.name)).toEqual(["jupyter-jon-a100-0"]);
    expect(filterPending(q.pending, undefined)).toHaveLength(q.pending.length);
    expect(filterPending(q.pending, "bogus")).toHaveLength(q.pending.length);
  });

  it("selectionOf resolves a queue, or a workload and its queue", () => {
    const q = queues();
    expect(selectionOf(QUEUES.eval.id, q.queues, q.pending).queue?.name).toBe("eval");
    const dpo = selectionOf(attemptId(RUNS.dpo.id, "dpo", 1), q.queues, q.pending);
    expect(dpo.workload?.gpus).toBe(32);
    expect(dpo.queue?.id).toBe(QUEUES.research.id);
    expect(selectionOf("nothing", q.queues, q.pending)).toEqual({});
  });

  it("summaryNumbers: the shortfall of GPUs", () => {
    const k = summaryNumbers(queues().summary);
    expect(k.demanded).toBe(58);
    expect(k.shortfall).toBe(k.demanded - k.free);
    expect(summaryNumbers(undefined).pending).toBe(0);
  });

  it("summaryNumbers: an unset free count beside an uncollected quota is unknown, not 0; so is an unread demand", () => {
    const q = queues();
    const s = create(MlQueuesSummarySchema, { pending: 3, gpusDemanded: 0, gpusFree: 0 });
    const k = summaryNumbers(s, q.queues);
    expect(k).toMatchObject({ freeKnown: false, demandedKnown: false, shortfall: 0 });
    expect(summaryNumbers(create(MlQueuesSummarySchema, { pending: 0, gpusFree: 0 }), [])).toMatchObject({ freeKnown: true, demandedKnown: true });
  });

  it("an empty reason message reads what the reason means; GPUs not read are a dash", () => {
    expect(reasonText({ reason: MlPendingReason.INACTIVE_QUEUE, reasonMessage: "" })).toMatch(/inactive/);
    expect(reasonText({ reason: MlPendingReason.INACTIVE_QUEUE, reasonMessage: "ClusterQueue q is inactive: Stopped" })).toBe("ClusterQueue q is inactive: Stopped");
    expect(pendingGpus({ gpus: 0, flavor: "" })).toBe("—");
    expect(pendingGpus({ gpus: 4, flavor: "l4" })).toBe("4×l4");
  });

  it("pod start: queued is the top stage, segments drop empty stages, waterfalls stack in order", () => {
    const q = queues();
    expect(topStage(q.podStart)?.stage).toBe("queued");
    expect(podStartSegments(q.podStart).every((s) => s.value > 0)).toBe(true);
    const { rows, to } = podStartGantt(q.podStartExamples);
    expect(rows).toHaveLength(3);
    for (const r of rows) for (let i = 1; i < r.spans.length; i++) expect(r.spans[i].start).toBeGreaterThanOrEqual(r.spans[i - 1].end!);
    expect(to).toBeGreaterThan(200);
  });
});
