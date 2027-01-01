// Copyright (c) 2026 Reliant Labs

/** A Tasks page's view state lives in its URL: what is open, filtered and shown. */

import { useNavigate, useSearch } from "@tanstack/react-router";
import { useCallback } from "react";

export function useWorkSearch() {
  const search = useSearch({ strict: false }) as Record<string, unknown>;
  const navigate = useNavigate();
  const set = useCallback(
    (patch: Record<string, unknown>, options: { replace?: boolean } = {}) =>
      void navigate({ to: ".", replace: options.replace, search: (prev: Record<string, unknown>) => ({ ...prev, ...patch }) } as never),
    [navigate],
  );
  const text = useCallback((key: string) => (typeof search[key] === "string" || typeof search[key] === "number" ? String(search[key]) : ""), [search]);
  const flag = useCallback((key: string) => [true, 1, "true", "1"].includes(search[key] as boolean), [search]);
  return { search, set, text, flag };
}
