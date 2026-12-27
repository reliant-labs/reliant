// Copyright (c) 2026 Reliant Labs

/**
 * The flag's opt-in to Reliant Autopilot turning it off
 * (Change.autopilot_may_stop). Off by default. It is not draft state: it
 * applies at once, whatever is running, and only ever lets the flag be turned
 * off.
 */

import { useId } from "react";

import Card from "@/components/forge-ui/card";
import { NO_REFETCH, useChangeWrites } from "@/hooks/changes-queries";
import { updateChangeDraftRequest } from "@/services/controlPlane/changes/changesRequests";
import type { Change } from "@/services/controlPlane/changes/changesTypes";

import { useObsReadOnly } from "../Observability/obsReadOnly";
import { defaultsOn } from "./changeModel";
import type { ChangeWrite } from "./WhoGetsIt";

export function AutopilotOptIn({ change, busy, onWrite }: { change: Change; busy: string | null; onWrite: ChangeWrite }) {
  const writes = useChangeWrites();
  const id = useId();
  const lock = useObsReadOnly();
  const keepsOn = defaultsOn(change.declaration);
  const set = (autopilotMayStop: boolean) =>
    onWrite("Save Autopilot setting", () => writes.updateChangeDraft(updateChangeDraftRequest(change.id, change.revision, { autopilotMayStop }), NO_REFETCH));
  return (
    <Card padding="md" aria-labelledby={`${id}-title`} className="space-y-2">
      <h2 id={`${id}-title`} className="text-section text-ink">
        Autopilot
      </h2>
      <label className="flex items-start gap-2 text-ui text-ink">
        <input
          type="checkbox"
          className="mt-1"
          checked={change.autopilotMayStop}
          disabled={busy !== null || lock.readOnly}
          onChange={(event) => void set(event.target.checked)}
          data-testid="autopilot-may-stop"
        />
        <span>
          {keepsOn ? "Let Reliant Autopilot return this flag to its default" : "Let Reliant Autopilot turn this flag off"}
          <span className="block text-ink-muted">
            Only when its on-call workflow traces an AI alert to a version this flag is giving a percentage of users, or comparing. It can {keepsOn ? "return the flag to its default" : "turn the flag off"}, never give it to more people.
          </span>
        </span>
      </label>
    </Card>
  );
}
