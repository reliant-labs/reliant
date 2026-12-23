/**
 * A stand-in for the router's search params, for a component that keeps
 * state in the URL (useSearch / useNavigate) rendered without a router:
 * navigate() writes the search the way the router would, and useSearch()
 * re-renders on it.
 *
 *   vi.mock("@tanstack/react-router", async (importOriginal) => ({
 *     ...(await importOriginal<object>()),
 *     ...(await import("@/test/routerSearch")).routerSearchModule(),
 *   }));
 *   import { routerSearch } from "@/test/routerSearch";
 *   beforeEach(() => routerSearch.set({}));
 */
import { useSyncExternalStore } from "react";

type Search = Record<string, unknown>;

let search: Search = {};
const listeners = new Set<() => void>();

export const routerSearch = {
  get: (): Search => search,
  set: (next: Search) => {
    search = next;
    listeners.forEach((l) => l());
  },
  subscribe: (l: () => void) => {
    listeners.add(l);
    return () => {
      listeners.delete(l);
    };
  },
};

/** The parts of @tanstack/react-router that read and write the search; the rest stays the real module's. */
export function routerSearchModule() {
  return {
    useSearch: () => useSyncExternalStore(routerSearch.subscribe, routerSearch.get),
    useNavigate: () => (opts: { search: Search | ((prev: Search) => Search) }) => {
      routerSearch.set(typeof opts.search === "function" ? opts.search(routerSearch.get()) : opts.search);
      return Promise.resolve();
    },
  };
}
