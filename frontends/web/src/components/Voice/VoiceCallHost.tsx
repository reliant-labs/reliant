// Copyright (c) 2026 Reliant Labs

import { Suspense, lazy } from "react";
import { useVoiceCallStore } from "./voiceCallStore";

const VoiceCallDock = lazy(() => import("./VoiceCallDock").then((m) => ({ default: m.VoiceCallDock })));

/**
 * Mounted once at the app's root: the call bar (or the mobile call pill),
 * loaded only once a call has been started.
 */
export function VoiceCallHost() {
  const active = useVoiceCallStore((s) => s.phase !== "idle");
  if (!active) return null;
  return (
    <Suspense fallback={null}>
      <VoiceCallDock />
    </Suspense>
  );
}
