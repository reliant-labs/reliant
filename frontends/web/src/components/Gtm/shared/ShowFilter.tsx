// Copyright (c) 2026 Reliant Labs

/**
 * Whose items a list shows: the person's own to review (the default, and what
 * the nav counts: ListItems for_me), or everyone's (`?show=everyone`).
 */

import { useNavigate, useSearch } from "@tanstack/react-router";

import Button from "@/components/forge-ui/button";
import EmptyState from "@/components/forge-ui/empty_state";

export function useForMe(): boolean {
  return (useSearch({ strict: false }) as Record<string, unknown>).show !== "everyone";
}

/**
 * In place of a "For me" list the server did not confirm it filtered
 * (ListItemsResponse.for_me): one older than the filter, during a rollout,
 * lists everyone's items.
 */
export function ForMeUnavailable({ onRetry }: { onRetry: () => void }) {
  return (
    <div data-testid="gtm-for-me-unavailable">
      <EmptyState title="Can't show only your items right now" description="Reliant may be updating. Try again in a few minutes, or choose Everyone." actionLabel="Try again" onAction={onRetry} />
    </div>
  );
}

export function ShowFilter() {
  const forMe = useForMe();
  const navigate = useNavigate();
  const show = (value: "everyone" | undefined) => void navigate({ to: ".", search: (prev: Record<string, unknown>) => ({ ...prev, show: value }) } as never);
  return (
    <div role="group" aria-label="Whose items" className="flex gap-1">
      <Button variant={forMe ? "secondary" : "ghost"} size="sm" aria-pressed={forMe} onClick={() => show(undefined)}>
        For me
      </Button>
      <Button variant={forMe ? "ghost" : "secondary"} size="sm" aria-pressed={!forMe} onClick={() => show("everyone")}>
        Everyone
      </Button>
    </div>
  );
}
