// Copyright (c) 2026 Reliant Labs

/** The Inference view-models over the fixture world's answers. */

import { describe, expect, it } from "vitest";

import { MlEarlyAccessService, MlReleaseVerdict, MlSubjectKind, type GetMlInferenceServiceResponse, type ListMlInferenceServicesResponse } from "@/gen/controlplane/services/ml_early_access/v1/ml_early_access_pb";
import { answerMl } from "@/fixtures/shop/handlers/ml";
import { mlObs } from "@/fixtures/shop/model/ml/__tests__/mlObs";
import { REVISIONS, SERVICES } from "@/fixtures/shop/model/ml/world";
import { subjectAlertLabels } from "@/services/controlPlane/ml/telemetry";

import { armDeltaLabel, armMetricRows, armVerdict, byKey, checksSummary, checkStatusOf, ciScaleX, deltaTone, fmtCheckLimit, fmtChecksSummary, fmtDelta, heatmapRows, notApplicable, orderRevisions, owningServiceId, relDelta, servicesKpis, servingAlertBelongsToServices, sloTone } from "../inferenceModel";

const NOW = Date.UTC(2026, 10, 26, 15, 30);
const method = (name: string) => MlEarlyAccessService.methods.find((m) => m.localName === name)!;
const ask = <T>(name: string, req: object) => answerMl(method(name), { orgId: "org", ...req }, () => NOW) as unknown as T;
const prod = () => ask<GetMlInferenceServiceResponse>("getMlInferenceService", { serviceId: SERVICES.prod.id });

describe("inferenceModel", () => {
  it("only includes serving alerts rooted at the current org's known services", () => {
    const { services } = ask<ListMlInferenceServicesResponse>("listMlInferenceServices", {});
    const serviceIds = new Set(services.map((s) => s.id));
    for (const kind of [MlSubjectKind.INFERENCE_SERVICE, MlSubjectKind.REVISION, MlSubjectKind.REPLICA]) {
      const suffix = kind === MlSubjectKind.INFERENCE_SERVICE ? "" : "/child";
      const local = subjectAlertLabels({ kind, id: `${SERVICES.prod.id}${suffix}` });
      const foreign = subjectAlertLabels({ kind, id: `other-org-service${suffix}` });
      expect(servingAlertBelongsToServices(local, serviceIds)).toBe(true);
      expect(servingAlertBelongsToServices(foreign, serviceIds)).toBe(false);
      expect(servingAlertBelongsToServices(local, new Set())).toBe(false);
    }
    expect(servingAlertBelongsToServices({}, serviceIds)).toBe(false);
    expect(servingAlertBelongsToServices(subjectAlertLabels({ kind: MlSubjectKind.RUN, id: SERVICES.prod.id }), serviceIds)).toBe(false);
  });

  it("ciScaleX maps a row's shared scale onto 0-100, clamping and guarding a degenerate scale", () => {
    expect(ciScaleX(10, 10, 30)).toBe(0);
    expect(ciScaleX(20, 10, 30)).toBe(50);
    expect(ciScaleX(30, 10, 30)).toBe(100);
    expect(ciScaleX(5, 10, 30)).toBe(0);
    expect(ciScaleX(40, 10, 30)).toBe(100);
    expect(ciScaleX(7, 7, 7)).toBe(0);
    expect(ciScaleX(NaN, 10, 30)).toBe(0);
  });

  it("resolves a serving subject's owner by full service ID, including IDs that contain a slash", () => {
    const ids = ["team/chat", "team", "team/chat-canary"];
    const own = (kind: MlSubjectKind, id: string) => owningServiceId({ kind, id }, ids);
    expect(own(MlSubjectKind.INFERENCE_SERVICE, "team/chat")).toBe("team/chat");
    expect(own(MlSubjectKind.INFERENCE_SERVICE, "team/other")).toBeNull();
    for (const kind of [MlSubjectKind.REVISION, MlSubjectKind.REPLICA]) {
      expect(own(kind, "team/chat/rev-7")).toBe("team/chat");
      expect(own(kind, "team/chat/rev-7/replica-2")).toBe("team/chat");
      expect(own(kind, "team/chat-canary/rev-1")).toBe("team/chat-canary");
      expect(own(kind, "team/other/rev-1")).toBe("team");
      expect(own(kind, "teamx/rev-1")).toBeNull();
      expect(own(kind, "team/chat")).toBe("team");
    }
    expect(own(MlSubjectKind.RUN, "team/chat/rev-7")).toBeNull();
    expect(owningServiceId(undefined, ids)).toBeNull();
    const alert = subjectAlertLabels({ kind: MlSubjectKind.REPLICA, id: "team/chat/rev-7/replica-2" });
    expect(servingAlertBelongsToServices(alert, new Set(["team/chat"]))).toBe(true);
    expect(servingAlertBelongsToServices(alert, new Set(["chat"]))).toBe(false);
  });

  it("servicesKpis: total rps, the worst SLO and TTFT, blended $/1M and GPU-weighted busy", () => {
    const { services } = ask<ListMlInferenceServicesResponse>("listMlInferenceServices", {});
    const k = servicesKpis(services);
    // The three ledger services and the two Ray Serve services (no GPUs, no SLO, no cost).
    expect(k.services).toBe(5);
    expect(k.gpus).toBe(11);
    expect(k.rps).toBeCloseTo(services.reduce((s, x) => s + x.rps, 0), 6);
    expect(k.worstTtft?.id).toBe(SERVICES.prod.id);
    expect(k.worstSlo?.id).toBe(SERVICES.prod.id);
    // Blended over prod and staging: staging's cost per token is far higher, so the blend is above prod's.
    expect(k.blendedUsdPerMillion).toBeGreaterThan(services[0].usdPerMillionTokens);
    expect(k.busy).toBeGreaterThan(0);
    expect(k.busy).toBeLessThan(1);
  });

  it("sloTone and deltas", () => {
    expect(sloTone(0.991, 0.99)).toBe("success");
    expect(sloTone(0.988, 0.99)).toBe("warning");
    expect(sloTone(0.98, 0.99)).toBe("danger");
    expect(fmtDelta(relDelta({ before: 395, after: 411 }))).toBe("+4.1%");
    expect(fmtDelta(-0.23)).toBe("−23%");
    expect(fmtDelta(0)).toBe("±0%");
    expect(deltaTone({ significant: true, regression: true })).toBe("warning");
    expect(deltaTone({ significant: false, regression: true })).toBe("neutral");
  });

  it("orders live revisions by traffic, then ended ones, and finds the TTFT regression", () => {
    const revs = orderRevisions(prod().revisions);
    expect(revs.map((r) => r.id).slice(0, 2)).toEqual([REVISIONS.prodCurrent, REVISIONS.prodFp8]);
    expect(revs.slice(2).every((r) => r.endedAt)).toBe(true);
    expect(revs[0].verdict).toBe(MlReleaseVerdict.PASS);
    const ttft = revs[0].deltas.find((d) => d.label === "TTFT p95")!;
    expect(relDelta(ttft)).toBeCloseTo(0.0405, 3);
  });

  it("puts the Changes arms side by side on one scale with verdicts", () => {
    const rows = armMetricRows(prod().comparison);
    expect(rows.map((r) => r.label)).toContain("Guardrail trigger rate");
    for (const r of rows) {
      expect(r.lo).toBeLessThan(Math.min(r.control.ciLow, ...r.arms.map((a) => a.metric.ciLow)));
      expect(r.hi).toBeGreaterThan(Math.max(r.control.ciHigh, ...r.arms.map((a) => a.metric.ciHigh)));
    }
    const verdict = (label: string) => armVerdict(rows.find((r) => r.label === label)!.arms[0].metric);
    expect(verdict("TTFT p95")).toEqual({ label: "better", tone: "success" });
    expect(verdict("Guardrail trigger rate")).toEqual({ label: "worse", tone: "warning" });
    expect(verdict("Judge score (1–5)").label).toBe("no significant difference");
    const guard = rows.find((r) => r.label === "Guardrail trigger rate")!;
    expect(armDeltaLabel(guard, guard.arms[0].metric)).toBe("+0.4pt");
    const ttft = rows.find((r) => r.label === "TTFT p95")!;
    expect(armDeltaLabel(ttft, ttft.arms[0].metric)).toBe("−14%");
    expect(armMetricRows(undefined)).toEqual([]);
  });

  it("heatmapRows averages per-replica KV into quarter-hours and flags the hot replica", async () => {
    const res = { series: await mlObs(NOW).series({ kind: MlSubjectKind.INFERENCE_SERVICE, id: SERVICES.prod.id }, ["engine.kv_cache_ratio"], { groupBy: "replica" }) };
    const { rows, columns } = heatmapRows(res.series, 3, undefined, (s) => Math.max(...s.y.filter(Number.isFinite)) >= 0.9);
    expect(rows).toHaveLength(4);
    expect(columns.length).toBe(Math.ceil(res.series[0].x.length / 3));
    expect(rows.find((r) => r.label === "vllm-1")?.tone).toBe("warning");
    // vllm-2 was scaled down for part of the day: those cells are "no sample".
    expect(rows.find((r) => r.label === "vllm-2")!.cells.some((c) => c === null)).toBe(true);
  });

  it("notApplicable names why the reranker has no TTFT", async () => {
    const series = await mlObs(NOW).series({ kind: MlSubjectKind.INFERENCE_SERVICE, id: SERVICES.reranker.id }, ["serve.ttft", "serve.e2e"], { stats: ["p50", "p95", "p99"] });
    expect(notApplicable(byKey(series, "serve.ttft"))).toMatch(/no token generation/);
    expect(notApplicable(byKey(series, "serve.e2e"))).toBeNull();
  });

  it("never reads a check that was not evaluated as a pass", () => {
    expect(checkStatusOf("pass")).toEqual({ label: "Pass", tone: "success" });
    expect(checkStatusOf("warn").tone).toBe("warning");
    expect(checkStatusOf("fail").tone).toBe("danger");
    expect(checkStatusOf("not_evaluated")).toEqual({ label: "Not evaluated", tone: "neutral" });
    // A status a newer server adds reads as itself, neutral.
    expect(checkStatusOf("skipped")).toEqual({ label: "skipped", tone: "neutral" });
    expect(checkStatusOf("")).toEqual({ label: "Unknown", tone: "neutral" });
  });

  it("tallies a service's checks, naming the gating ones that were not evaluated", () => {
    const s = checksSummary([
      { status: "pass", gating: true },
      { status: "warn", gating: false },
      { status: "not_evaluated", gating: true },
      { status: "not_evaluated", gating: false },
      { status: "fail", gating: true },
    ]);
    expect(s).toEqual({ total: 5, pass: 1, warn: 1, fail: 1, notEvaluated: 2, gatingNotEvaluated: 1 });
    expect(fmtChecksSummary(s)).toBe("1 fail · 1 warn · 2 not evaluated (1 gating) · 1 pass");
    expect(fmtChecksSummary(checksSummary([]))).toBe("");
  });

  it("states a check's limit in its unit: at least for throughput, at most otherwise", () => {
    expect(fmtCheckLimit({ code: "inference_ttft", threshold: 592.5, unit: "ms" })).toBe("≤ 593 ms");
    expect(fmtCheckLimit({ code: "inference_kv_cache", threshold: 0.9, unit: "ratio" })).toBe("≤ 90%");
    expect(fmtCheckLimit({ code: "inference_throughput", threshold: 21.84, unit: "tokens/s" })).toBe("≥ 22 tok/s");
    expect(fmtCheckLimit({ code: "inference_itl", threshold: NaN, unit: "ms" })).toBe("—");
  });

  it("gives every fixture service its current revision's verdict, checks and judgement", () => {
    const { services } = ask<ListMlInferenceServicesResponse>("listMlInferenceServices", {});
    const byId = new Map(services.map((s) => [s.id, s]));
    const p = byId.get(SERVICES.prod.id)!;
    expect(p.verdict).toBe(MlReleaseVerdict.PASS);
    expect(fmtChecksSummary(checksSummary(p.checks))).toBe("1 warn · 5 pass");
    expect(p.verdictEvidence).toMatchObject({ kind: MlSubjectKind.REVISION, id: REVISIONS.prodCurrent });
    expect(p.verdictCheckedAt).toBeDefined();
    const staging = byId.get(SERVICES.staging.id)!;
    expect(staging.verdict).toBe(MlReleaseVerdict.NOT_PROVEN);
    expect(checksSummary(staging.checks)).toMatchObject({ notEvaluated: 6, gatingNotEvaluated: 1, pass: 0 });
    expect(checksSummary(byId.get(SERVICES.reranker.id)!.checks)).toMatchObject({ notEvaluated: 6, gatingNotEvaluated: 0, pass: 0 });
  });
});
