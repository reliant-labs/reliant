// Copyright (c) 2026 Reliant Labs

import "@/components/Forge/Ml/__tests__/jsdomShims";
import { create } from "@bufbuild/protobuf";
import { describe, expect, it } from "vitest";

import { MlCollection, MlDeviceSchema, MlEventKind, MlEventSchema, MlFieldGroup, MlFieldValueSchema, MlNvlinkPairSchema } from "@/gen/controlplane/services/ml_early_access/v1/ml_early_access_pb";
import { timestampFromMs } from "@bufbuild/protobuf/wkt";

import { deviceMemory, devicePower, eventCountSeries, fmtField, groupFields, groupNotApplicable, groupUncollected, isStale, nodeMemory, nodePower, nvlinkMatrix, parseFleetRoute, plural, STALE_AFTER_MS } from "../fleetModel";

describe("fleetModel", () => {
  it("parses the fleet routes", () => {
    expect(parseFleetRoute([])).toEqual({ page: "overview" });
    expect(parseFleetRoute(["pools", "c", "p"])).toMatchObject({ page: "pool", poolId: "c/p" });
    expect(parseFleetRoute(["c", "n"])).toMatchObject({ page: "node", nodeId: "c/n" });
    expect(parseFleetRoute(["gpus", "GPU-1"])).toEqual({ page: "device", uuid: "GPU-1" });
  });

  it("groups fields in reading order and formats them; not collected is null, never 0", () => {
    const f = (group: MlFieldGroup, key: string, value: number, unit = "", collection = MlCollection.COLLECTED, text = "") => create(MlFieldValueSchema, { group, key, value, unit, collection, text });
    const groups = groupFields([f(MlFieldGroup.THERMAL, "t", 87, "C"), f(MlFieldGroup.UTILIZATION, "u", 0.5, "ratio"), f(MlFieldGroup.PROFILING, "sm", NaN, "ratio", MlCollection.NOT_COLLECTED)]);
    expect(groups.map((g) => g.group)).toEqual([MlFieldGroup.UTILIZATION, MlFieldGroup.PROFILING, MlFieldGroup.THERMAL]);
    expect(groups[1].notCollected).toBe(1);
    expect(fmtField(f(MlFieldGroup.PCIE, "gen", 5))).toBe("5");
    expect(fmtField(f(MlFieldGroup.THERMAL, "t", 87.4, "C"))).toBe("87°C");
    expect(fmtField(f(MlFieldGroup.PROFILING, "sm", NaN, "ratio", MlCollection.NOT_COLLECTED))).toBeNull();
    expect(fmtField(f(MlFieldGroup.CLOCKS, "r", NaN, "", MlCollection.COLLECTED, "HW slowdown"))).toBe("HW slowdown");
  });

  it("builds a symmetric NVLink matrix", () => {
    const m = nvlinkMatrix([create(MlNvlinkPairSchema, { fromIndex: 1, toIndex: 3, state: "degraded", links: 18 })], 4);
    expect(m[1][3].state).toBe("degraded");
    expect(m[3][1].state).toBe("degraded");
    expect(m[2][2].state).toBe("self");
    expect(m[0][1].state).toBe("none");
  });

  it("drops NVLink pairs whose endpoints are not GPUs of the node", () => {
    const pairs = [
      { fromIndex: -1, toIndex: 0 },
      { fromIndex: 0, toIndex: 4 },
      { fromIndex: 0.5, toIndex: 1 },
    ].map((p) => create(MlNvlinkPairSchema, { ...p, state: "down", links: 1 }));
    const m = nvlinkMatrix(pairs, 4);
    expect(m.flat().filter((c) => c.state === "down")).toEqual([]);
    expect(m.flat().filter((c) => c.state === "self")).toHaveLength(4);
  });

  it("counts hardware events into buckets", () => {
    const now = Date.UTC(2026, 10, 26, 12);
    const e = (kind: MlEventKind, hoursAgo: number) => create(MlEventSchema, { kind, at: timestampFromMs(now - hoursAgo * 3600_000) });
    const s = eventCountSeries([e(MlEventKind.XID, 1), e(MlEventKind.THROTTLE, 2), e(MlEventKind.THROTTLE, 2.5), e(MlEventKind.XID, 100)], now, 48, 3);
    expect(s.find((x) => x.label === "Xid")!.y.reduce((a, b) => a + b, 0)).toBe(1);
    expect(s.find((x) => x.label === "Throttle")!.y.at(-1)).toBe(2);
  });

  it("reads real-data edge cases: stale clusters, whole groups not collected, plurals", () => {
    const at = Date.UTC(2026, 10, 26, 12);
    expect(isStale({ lastSeenAt: timestampFromMs(at - STALE_AFTER_MS + 1) }, at)).toBe(false);
    expect(isStale({ lastSeenAt: timestampFromMs(at - STALE_AFTER_MS - 1) }, at)).toBe(true);
    expect(isStale({ lastSeenAt: undefined }, at)).toBe(true);
    const nc = (key: string, group: MlFieldGroup) => create(MlFieldValueSchema, { key, group, value: NaN, collection: MlCollection.NOT_COLLECTED });
    const fields = [create(MlFieldValueSchema, { key: "gpu.util", group: MlFieldGroup.UTILIZATION, value: 0.7, collection: MlCollection.COLLECTED }), nc("gpu.temp", MlFieldGroup.THERMAL), nc("gpu.xid.last", MlFieldGroup.XID)];
    expect(groupUncollected(fields, MlFieldGroup.XID)).toBe(true);
    expect(groupUncollected(fields, MlFieldGroup.UTILIZATION)).toBe(false);
    // A group nothing sent says nothing: neither collected nor "not collected".
    expect(groupUncollected(fields, MlFieldGroup.NVLINK)).toBe(false);
    expect(groupNotApplicable(fields, MlFieldGroup.NVLINK)).toBe(false);
    expect(plural(1, "cluster")).toBe("1 cluster");
    expect(plural(0, "pool")).toBe("0 pools");
  });

  it("device headlines follow the field that backs them, never a scalar the field contradicts", () => {
    const fv = (key: string, value: number, unit: string, collection = MlCollection.COLLECTED) => create(MlFieldValueSchema, { key, value, unit, collection, sourceField: key });
    // Scalars claim 300 W and 80/80 GB; the fields say power and free are not collected.
    const claims = { powerW: 300, powerLimitW: 400, memoryUsedGb: 80, memoryTotalGb: 80 };
    const d = create(MlDeviceSchema, { ...claims, fields: [fv("gpu.memory.used", 81920, "MiB"), fv("gpu.memory.free", NaN, "MiB", MlCollection.NOT_COLLECTED), fv("gpu.power", NaN, "W", MlCollection.NOT_COLLECTED)] });
    expect(devicePower(d).power.state).toBe("not_collected");
    expect(devicePower(d).limit.state).toBe("not_reported");
    const m = deviceMemory(d);
    expect(m.used).toEqual({ state: "collected", value: 80 });
    expect(m.free.state).toBe("not_collected");
    expect(m.totalGb).toBeNull();
    // Free collected, used not: the other half is the missing one.
    const flipped = deviceMemory(create(MlDeviceSchema, { ...claims, fields: [fv("gpu.memory.used", NaN, "MiB", MlCollection.NOT_COLLECTED), fv("gpu.memory.free", 0, "MiB")] }));
    expect(flipped.used.state).toBe("not_collected");
    expect(flipped.free).toEqual({ state: "collected", value: 0 });
    // A collected zero is a real zero: total = used + free.
    const full = create(MlDeviceSchema, { ...claims, fields: [fv("gpu.memory.used", 81920, "MiB"), fv("gpu.memory.free", 0, "MiB"), fv("gpu.power", 250, "W")] });
    expect(deviceMemory(full).totalGb).toBe(80);
    // Node: sums never take a NaN or a scalar default, and total only over GPUs that answer free.
    expect(nodePower([d, full])).toMatchObject({ watts: 250, reporting: 1 });
    expect(nodePower([d])).toMatchObject({ watts: 0, reporting: 0 });
    expect(nodeMemory([d, full])).toMatchObject({ usedGb: 160, totalGb: null, usedReporting: 2, freeMissing: 1 });
    expect(nodeMemory([full, full])).toMatchObject({ usedGb: 160, totalGb: 160, freeMissing: 0 });
    // A device with no field metadata keeps used, but cannot prove free or total.
    const bare = create(MlDeviceSchema, { ...claims, powerW: NaN });
    expect(devicePower(bare).power.state).toBe("not_reported");
    expect(deviceMemory(bare)).toMatchObject({ used: { state: "collected", value: 80 }, free: { state: "not_reported" }, totalGb: null });
  });

  it("does not fall back to memory scalars when unrelated field metadata is present", () => {
    for (const memoryTotalGb of [0, 80, 96, NaN]) {
      const d = create(MlDeviceSchema, {
        memoryUsedGb: 80,
        memoryTotalGb,
        fields: [create(MlFieldValueSchema, { key: "gpu.power", value: 250, unit: "W", collection: MlCollection.COLLECTED })],
      });
      expect(deviceMemory(d)).toMatchObject({ used: { state: "not_reported" }, free: { state: "not_reported" }, totalGb: null });
      expect(nodeMemory([d])).toMatchObject({ usedGb: 0, totalGb: null, usedReporting: 0, freeMissing: 0 });
    }
  });

  it("does not infer collected free or total memory from partial legacy scalars", () => {
    for (const memoryTotalGb of [0, 80, 96, NaN]) {
      const d = create(MlDeviceSchema, { memoryUsedGb: 80, memoryTotalGb });
      expect(d.fields).toEqual([]);
      expect(deviceMemory(d)).toMatchObject({ used: { state: "collected", value: 80 }, free: { state: "not_reported" }, totalGb: null });
      expect(nodeMemory([d])).toMatchObject({ usedGb: 80, totalGb: null, usedReporting: 1, freeMissing: 1 });
    }
  });
});
