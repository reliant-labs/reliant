// Copyright (c) 2026 Reliant Labs

/**
 * What the shop's cloud machine reported over a time range
 * (DaemonRegistryService.GetMachineHistory): an ordinary working day on a
 * healthy machine, the same on every read. A machine that is asleep reported
 * nothing.
 */

import { create } from "@bufbuild/protobuf";
import { timestampFromMs } from "@bufbuild/protobuf/wkt";

import { GetMachineHistoryResponseSchema, type GetMachineHistoryResponse } from "@/gen/reliant/v1/daemon_registry_pb";

const POINTS = 144;

/** A repeatable wobble from 0 to 1, so the lines look like readings. */
const wobble = (i: number, seed: number) => (Math.sin(i * 0.9 + seed) + Math.sin(i * 0.37 + seed * 3) + 2) / 4;

export function machineHistory(rangeSeconds: number, awake: boolean, now: number): GetMachineHistoryResponse {
  const step = Math.max(60, Math.ceil(rangeSeconds / POINTS / 60) * 60);
  const count = awake ? Math.floor(rangeSeconds / step) : 0;
  return create(GetMachineHistoryResponseSchema, {
    stepSeconds: BigInt(step),
    points: Array.from({ length: count }, (_, i) => {
      const work = wobble(i, 1);
      return {
        at: timestampFromMs(now - (count - i) * step * 1000),
        cpuBusyRatio: 0.08 + work * 0.45,
        loadPerCpu: 0.1 + work * 0.6,
        memoryUsedRatio: 0.42 + wobble(i, 2) * 0.12,
        diskUsedRatio: 0.46 + (i / count) * 0.03,
        cpuPressure: work * 0.05,
        memoryPressure: 0,
        ioPressure: 0.005 + wobble(i, 4) * 0.03,
        ioFullPressure: wobble(i, 4) * 0.012,
        diskBusyRatio: 0.03 + wobble(i, 5) * 0.15,
        diskRequestMs: 0.4 + wobble(i, 6) * 1.1,
      };
    }),
  });
}
