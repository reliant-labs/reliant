// Copyright (c) 2026 Reliant Labs

import { useSyncExternalStore } from "react";

import { browserOptedOut, demoTelemetry, demoTelemetryNotice, subscribeDemoRegion } from "@/lib/demoTelemetry";

/** The demo's telemetry notice for this visitor; it follows the country lookup telemetry waits for. */
export function useDemoTelemetryNotice(): string | null {
  const level = useSyncExternalStore(subscribeDemoRegion, () => demoTelemetry());
  return demoTelemetryNotice(level, browserOptedOut());
}
