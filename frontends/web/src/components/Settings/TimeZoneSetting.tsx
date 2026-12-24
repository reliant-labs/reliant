// Copyright (c) 2026 Reliant Labs

/**
 * The person's time zone: the user-level `timezone` setting, which every
 * `timezone: owner` schedule of theirs runs in. The server fills it from the
 * browser while it is unset and never overwrites it, so this is where it is
 * changed. A zone the server refuses is said under the control.
 */

import { useId } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { userMessage } from "@reliantlabs/forge-web-runtime";

import { settingsServiceKeys, useBatchUpsertSettings } from "@/hooks/settings-service-hooks_gen";
import { triggerServiceKeys } from "@/hooks/trigger-service-hooks_gen";
import { useOwnerTimeZone } from "@/hooks/useOwnerTimeZone";
import { browserTimeZone, TIME_ZONE_SETTING_KEY } from "@/lib/timeZone";
import Button from "../forge-ui/button";
import { TimezonePicker } from "../Automations/dialog/TimezonePicker";

export function TimeZoneSetting() {
  const id = useId();
  const queryClient = useQueryClient();
  const stored = useOwnerTimeZone();
  const upsert = useBatchUpsertSettings({
    // Their schedules move with it: re-read when each next runs. On a failure
    // too, and the setting with it: the server can save the zone and then fail
    // to move a schedule, and says to save it again.
    onSettled: () => {
      void queryClient.invalidateQueries({ queryKey: settingsServiceKeys.all });
      void queryClient.invalidateQueries({ queryKey: triggerServiceKeys.all });
    },
  });
  const suggestion = browserTimeZone();
  const loading = stored === undefined;
  // What is being saved shows at once; after that, what is stored.
  const saving = upsert.isPending ? upsert.variables?.settings?.[0]?.value : undefined;
  const value = saving ?? stored ?? "";

  const save = (zone: string) => upsert.mutate({ settings: [{ key: TIME_ZONE_SETTING_KEY, value: zone }] });

  return (
    <section className="space-y-3" aria-labelledby={`${id}-heading`}>
      <div>
        <h3 id={`${id}-heading`} className="text-sm font-semibold">
          Time zone
        </h3>
        <p className="text-xs text-muted-foreground">
          Schedules set to your time zone run at that time where you are. Changing it moves their next runs.
        </p>
      </div>
      <div className="space-y-2 rounded-lg border border-border bg-card px-4 py-3">
        <div className="flex flex-wrap items-center gap-3">
          <TimezonePicker
            id={`${id}-zone`}
            value={value}
            onChange={save}
            offerOwner={false}
            placeholder={loading ? "Loading…" : "Not set"}
            disabled={loading || upsert.isPending}
          />
          {value && <span className="font-mono text-xs text-muted-foreground">{value}</span>}
          {!loading && !value && suggestion && (
            <Button variant="outline" size="sm" onClick={() => save(suggestion)} disabled={upsert.isPending}>
              Use {suggestion}
            </Button>
          )}
        </div>
        {!loading && !value && (
          <p className="text-xs text-muted-foreground">
            {suggestion ? `This browser is in ${suggestion}. ` : ""}Until it is set, those schedules run in UTC.
          </p>
        )}
        {upsert.error && (
          <p role="alert" className="text-xs text-destructive-ink">
            {userMessage(upsert.error, "The time zone could not be saved.")}
          </p>
        )}
      </div>
    </section>
  );
}
