// Copyright (c) 2026 Reliant Labs

/** The router a Tasks page test needs: the URL's search and params, held in memory. */

import { useSyncExternalStore } from "react";

let search: Record<string, unknown> = {};
let params: Record<string, string> = {};
const listeners = new Set<() => void>();
export const visited: string[] = [];

export function setRoute(next: { search?: Record<string, unknown>; params?: Record<string, string> } = {}) {
  search = next.search ?? {};
  params = next.params ?? {};
  visited.length = 0;
  listeners.forEach((listener) => listener());
}

export const currentSearch = () => search;

const subscribe = (listener: () => void) => {
  listeners.add(listener);
  return () => void listeners.delete(listener);
};

export const routerMock = {
  useSearch: () => useSyncExternalStore(subscribe, () => search),
  useParams: () => params,
  useLocation: () => ({ pathname: "/tasks" }),
  useNavigate: () => (to: { to: string; search?: (prev: Record<string, unknown>) => Record<string, unknown> }) => {
    if (typeof to.search !== "function") {
      visited.push(to.to);
      return;
    }
    search = Object.fromEntries(Object.entries(to.search(search)).filter(([, value]) => value !== undefined));
    listeners.forEach((listener) => listener());
  },
  Navigate: ({ to }: { to: string }) => `not found: ${to}`,
};
