// Copyright (c) 2026 Reliant Labs

/**
 * GTM settings › Ad caps (SetAdCaps): the org's ceiling on every ad's
 * budget, in one currency. Amounts are typed in major units and sent in
 * minor units of the currency (its own exponent: cents for USD, none for
 * JPY). Both 0 turns ads off. The server lets only an owner or admin set
 * them; the form is shown to everyone and the refusal says why.
 */

import { ConnectError } from "@connectrpc/connect";
import { useEffect, useState } from "react";

import Button from "@/components/forge-ui/button";
import Input from "@/components/forge-ui/input";
import { useListAds, useSetAdCaps } from "@/hooks/gtm-service-hooks_gen";

import { useGtmOrgId } from "../shared/GtmShell";
import { formatMinor, majorToMinor, minorToMajorText } from "../shared/money";
import { formatDay } from "../shared/ui";

const COMMON_CURRENCIES = ["USD", "EUR", "GBP", "SEK", "JPY", "CAD", "AUD"];
const OTHER = "other";

export function AdCapsSettings() {
  const orgId = useGtmOrgId();
  const q = useListAds({ orgId }, { enabled: !!orgId });
  const caps = q.data?.caps;
  const [pick, setPick] = useState("USD");
  const [other, setOther] = useState("");
  const [daily, setDaily] = useState("");
  const [lifetime, setLifetime] = useState("");
  const [message, setMessage] = useState<string | null>(null);
  const save = useSetAdCaps({
    onSuccess: () => setMessage("Saved."),
    onError: (e) => setMessage(ConnectError.from(e).rawMessage || "The caps could not be saved."),
  });

  useEffect(() => {
    if (!caps) return;
    const known = COMMON_CURRENCIES.includes(caps.currency);
    setPick(known ? caps.currency : OTHER);
    setOther(known ? "" : caps.currency);
    setDaily(minorToMajorText(caps.maxDailyMinor, caps.currency));
    setLifetime(minorToMajorText(caps.maxLifetimeMinor, caps.currency));
  }, [caps]);

  const currency = (pick === OTHER ? other : pick).trim().toUpperCase();
  const validCurrency = /^[A-Z]{3}$/.test(currency);
  const dailyMinor = validCurrency ? majorToMinor(daily, currency) : null;
  const lifetimeMinor = validCurrency ? majorToMinor(lifetime, currency) : null;
  const ready = validCurrency && dailyMinor !== null && lifetimeMinor !== null;

  return (
    <div className="space-y-4" data-testid="gtm-ad-caps-settings">
      <p className="text-sm text-ink-muted">No ad may cap its budget above these. Both 0 turns ads off. Owners and admins only.</p>
      <p className="text-sm text-ink" data-testid="gtm-ad-caps-current">
        {q.isPending
          ? "Loading…"
          : q.isError
            ? "The caps could not be read."
            : caps && (caps.maxDailyMinor > 0n || caps.maxLifetimeMinor > 0n)
              ? `${formatMinor(caps.maxDailyMinor, caps.currency)} a day, ${formatMinor(caps.maxLifetimeMinor, caps.currency)} per ad in all (${caps.currency}). Set by ${caps.updatedBy || "unknown"}, ${formatDay(caps.updatedAt)}.`
              : "Not set: no ad can be created until they are."}
      </p>
      <form
        className="grid gap-3 sm:grid-cols-3"
        onSubmit={(e) => {
          e.preventDefault();
          if (!ready) return;
          setMessage(null);
          save.mutate({ orgId, currency, maxDailyMinor: dailyMinor, maxLifetimeMinor: lifetimeMinor });
        }}
      >
        <label className="space-y-1 text-sm text-ink">
          <span className="block text-ink-muted">Currency</span>
          <select
            aria-label="Currency"
            className="h-9 w-full rounded-md border border-border bg-surface px-2 text-sm text-ink"
            value={pick}
            onChange={(e) => setPick(e.target.value)}
          >
            {COMMON_CURRENCIES.map((c) => (
              <option key={c} value={c}>
                {c}
              </option>
            ))}
            <option value={OTHER}>Other…</option>
          </select>
          {pick === OTHER && <Input aria-label="Currency code" placeholder="CHF" maxLength={3} value={other} onChange={(e) => setOther(e.target.value)} />}
        </label>
        <label className="space-y-1 text-sm text-ink">
          <span className="block text-ink-muted">Max per day</span>
          <Input aria-label="Max per day" inputMode="decimal" placeholder="0" value={daily} onChange={(e) => setDaily(e.target.value)} />
        </label>
        <label className="space-y-1 text-sm text-ink">
          <span className="block text-ink-muted">Max per ad in all</span>
          <Input aria-label="Max per ad in all" inputMode="decimal" placeholder="0" value={lifetime} onChange={(e) => setLifetime(e.target.value)} />
        </label>
        <div className="flex flex-wrap items-center gap-3 sm:col-span-3">
          <Button type="submit" variant="primary" size="sm" disabled={!ready} loading={save.isPending}>
            Save caps
          </Button>
          {message && (
            <span className="text-sm text-ink-muted" role="status">
              {message}
            </span>
          )}
        </div>
      </form>
    </div>
  );
}
