// Copyright (c) 2026 Reliant Labs

/**
 * Whose items a list shows: the person's own to review (the default, and what
 * the nav counts: ListItems for_me), or everyone's (`?show=everyone`).
 */

import { useNavigate, useSearch } from "@tanstack/react-router";

import Button from "@/components/forge-ui/button";

export function useForMe(): boolean {
  return (useSearch({ strict: false }) as Record<string, unknown>).show !== "everyone";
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
