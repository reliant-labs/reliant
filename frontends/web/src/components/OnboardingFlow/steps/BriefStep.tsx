// Copyright (c) 2026 Reliant Labs

import { useState } from "react";
import { Sunrise } from "lucide-react";

import Button from "@/components/forge-ui/button";
import ToggleSwitch from "@/components/forge-ui/toggle_switch";
import { ConnectIntegrationDialog, type ConnectIntegrationTarget } from "@/components/workflow/connections/ConnectIntegrationDialog";
import { useAllConnections, useIntegrations } from "@/hooks/connection-queries";
import { briefConnectionState, DEFAULT_BRIEF_TIME, localTimezone } from "@/lib/dailyBrief";
import { StepFooterAction } from "../StepFooter";
import type { StepProps } from "../types";

/** What the offer asks to connect: two sources the brief reads, and Slack, where it can be sent. */
const OFFERED: ReadonlyArray<{ integration: string; name: string; why: string }> = [
  { integration: "gmail", name: "Gmail", why: "Unread mail of the last day" },
  { integration: "google_calendar", name: "Google Calendar", why: "Your next 24 hours" },
  { integration: "slack", name: "Slack", why: "Get the brief as a direct message" },
];

/**
 * The daily brief offer. ON by default, reading only Reliant's own runs; the
 * person may connect Gmail, Calendar and Slack here, or skip it.
 *
 * Its answer is RECORDED, never acted on: Continue and Skip only write
 * `plan.brief`, and derivation moves on. The brief's trigger is created by the
 * terminal step after onboarding completes (applyBriefChoice.ts), so leaving
 * the flow here, or going Back, leaves nothing behind. Connecting an account is
 * the person's own act in the connect dialog, not a side effect of the offer.
 */
export function BriefStep({ plan, updatePlan }: StepProps) {
  const [on, setOn] = useState(plan.brief !== "off");
  const [connecting, setConnecting] = useState<ConnectIntegrationTarget | null>(null);
  const connections = useAllConnections();
  const integrations = useIntegrations();
  const listed = integrations.data;

  const connectTarget = (integration: string, name: string): ConnectIntegrationTarget => {
    const entry = listed?.find((i) => i.id === integration);
    return entry
      ? { integrationId: integration, displayName: entry.displayName, connection: { methods: entry.methods, params: entry.params, requiresAllowedHosts: entry.requiresAllowedHosts } }
      : { ref: integration, integrationId: integration, displayName: name };
  };

  // Only what this deployment lists can be connected; until the list loads, offer all three.
  const offered = OFFERED.filter((o) => !listed || listed.some((i) => i.id === o.integration));

  return (
    <div className="space-y-6">
      <div className="space-y-2 text-center">
        <Sunrise className="mx-auto h-6 w-6 text-primary-ink" aria-hidden />
        <h2 className="text-2xl font-semibold tracking-tight text-foreground">Start each day with a brief</h2>
        <p className="mx-auto max-w-lg text-sm text-muted-foreground text-pretty">
          One message each weekday at {DEFAULT_BRIEF_TIME} ({localTimezone()}) with what needs you: runs that failed or
          wait on you, and what you connect below. Reply in it to ask about an item or start a fix. It bills your
          account like any chat; change or turn it off any time in Settings.
        </p>
      </div>

      <div className="mx-auto max-w-lg rounded-lg border border-border bg-background px-4 py-3">
        <ToggleSwitch checked={on} onChange={setOn} label="Send me a daily brief" description="Reads your Reliant runs." />
      </div>

      {on && offered.length > 0 && (
        <div className="mx-auto max-w-lg space-y-2">
          <p className="text-xs font-medium text-muted-foreground">Add more to it (optional)</p>
          <ul className="divide-y divide-border rounded-lg border border-border">
            {offered.map((o) => {
              const state = briefConnectionState(connections.data ?? [], o.integration);
              return (
                <li key={o.integration} className="flex items-center justify-between gap-4 px-4 py-3" data-testid={`brief-offer-${o.integration}`}>
                  <div className="min-w-0">
                    <p className="text-sm font-medium text-foreground">{o.name}</p>
                    <p className="text-xs text-muted-foreground">{o.why}</p>
                  </div>
                  {state === "connected" ? (
                    <span className="shrink-0 text-xs text-muted-foreground">Connected</span>
                  ) : (
                    <Button variant="outline" size="sm" onClick={() => setConnecting(connectTarget(o.integration, o.name))} aria-label={`Connect ${o.name}`}>
                      {state === "reauth" ? "Reconnect" : "Connect"}
                    </Button>
                  )}
                </li>
              );
            })}
          </ul>
        </div>
      )}

      <ConnectIntegrationDialog target={connecting} onClose={() => setConnecting(null)} onConnected={() => setConnecting(null)} />

      <StepFooterAction>
        <Button variant="ghost" onClick={() => void updatePlan({ brief: "off" })} data-testid="onboarding-brief-skip">
          Skip
        </Button>
        <Button onClick={() => void updatePlan({ brief: on ? "on" : "off" })} data-testid="onboarding-brief-continue">
          Continue
        </Button>
      </StepFooterAction>
    </div>
  );
}
