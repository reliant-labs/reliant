// Copyright (c) 2026 Reliant Labs

/**
 * The audit log's filter bar: the search box sends its text once typing
 * rests and follows a change from outside (Clear filters, a link); Action
 * and Object type pick any of several values; a picker the server cut says
 * so; a control plane from before search gets no search box and one value
 * at a time. And useFeedFacets: which of those the server is, read from
 * ListActivityFacets' answer (Unimplemented: from before search).
 */

import type { ReactNode } from "react";
import { act, cleanup, fireEvent, render, renderHook, screen, waitFor, within } from "@testing-library/react";
import { QueryClientProvider } from "@tanstack/react-query";
import { Code, ConnectError } from "@connectrpc/connect";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

vi.mock("@/services/controlPlane/config", () => ({ CONTROL_PLANE_API_URL: "https://cp.test", hasControlPlane: true }));

import { setTransport } from "@/lib/connect";
import { mockTransport } from "@/lib/test-utils";
import { createTestQueryClient } from "@/test/renderWithQuery";

import { ActivityFilterBar, activitySearchView, SEARCH_DEBOUNCE_MS, useFeedFacets } from "../ActivityFilterBar";
import { NO_FACETS, serverFacets, type ActivityFacets, type ActivitySearch } from "../activityUrl-model";

afterEach(() => {
  cleanup();
  vi.useRealTimers();
});

const FACETS: ActivityFacets = serverFacets({
  actor: [],
  verb: [{ actors: [], verbs: [{ value: "promote", count: 6 }, { value: "rollback", count: 2 }], targetKinds: [], vias: [], truncated: false }],
  kind: [],
  via: [],
});

function bar(search: ActivitySearch, support: "full" | "legacy" | "pending" = "full", facets: ActivityFacets = FACETS) {
  const onSearch = vi.fn();
  const view = render(<ActivityFilterBar search={search} onSearch={onSearch} facets={facets} support={support} />);
  const rerender = (next: ActivitySearch) => view.rerender(<ActivityFilterBar search={next} onSearch={onSearch} facets={facets} support={support} />);
  return { onSearch, rerender };
}

describe("the search box", () => {
  it("sends the text once typing rests, trimmed, with the other filters", () => {
    vi.useFakeTimers();
    const { onSearch } = bar({ via: "cli" });
    const box = screen.getByTestId("activity-filters-q");
    fireEvent.change(box, { target: { value: "ref" } });
    act(() => vi.advanceTimersByTime(SEARCH_DEBOUNCE_MS - 50));
    fireEvent.change(box, { target: { value: "refund " } });
    act(() => vi.advanceTimersByTime(SEARCH_DEBOUNCE_MS - 50));
    expect(onSearch).not.toHaveBeenCalled();
    act(() => vi.advanceTimersByTime(50));
    expect(onSearch.mock.calls).toEqual([[{ via: "cli", q: "refund" }]]);
    // What was typed stays, the trailing space too.
    expect(box).toHaveValue("refund ");
  });

  it("clears with Clear filters, and shows a link's text", () => {
    const { rerender } = bar({ q: "refund" });
    expect(screen.getByTestId("activity-filters-q")).toHaveValue("refund");
    rerender({});
    expect(screen.getByTestId("activity-filters-q")).toHaveValue("");
    rerender({ q: "token" });
    expect(screen.getByTestId("activity-filters-q")).toHaveValue("token");
  });
});

describe("the pickers", () => {
  it("picks several actions, each with its count, staying open", async () => {
    const { onSearch, rerender } = bar({});
    fireEvent.click(screen.getByTestId("activity-filters-verb"));
    const menu = screen.getByRole("menu", { name: "Action" });
    expect(within(menu).getAllByRole("menuitemcheckbox").map((item) => item.textContent)).toEqual(["Promoted6", "Rolled back2"]);
    fireEvent.click(within(menu).getByRole("menuitemcheckbox", { name: /Promoted/ }));
    expect(onSearch).toHaveBeenLastCalledWith({ verb: ["promote"] });
    rerender({ verb: ["promote"] });
    fireEvent.click(within(screen.getByRole("menu", { name: "Action" })).getByRole("menuitemcheckbox", { name: /Rolled back/ }));
    expect(onSearch).toHaveBeenLastCalledWith({ verb: ["promote", "rollback"] });
    rerender({ verb: ["promote", "rollback"] });
    expect(screen.getByTestId("activity-filters-verb")).toHaveTextContent("Action: Promoted+1");
    fireEvent.click(screen.getByTestId("activity-filters-verb-clear"));
    expect(onSearch).toHaveBeenLastCalledWith({ verb: undefined });
  });

  it("says when the server cut a picker's list at 100", () => {
    const facets = { ...FACETS, truncated: new Set(["verb"] as const) };
    bar({}, "full", facets);
    fireEvent.click(screen.getByTestId("activity-filters-verb"));
    expect(screen.getByRole("menu", { name: "Action" })).toHaveTextContent("Showing the top 100. Search to find others.");
    fireEvent.click(screen.getByTestId("activity-filters-via"));
    expect(screen.getByRole("menu", { name: "Via" })).not.toHaveTextContent("Showing the top");
  });
});

describe("on a control plane from before search", () => {
  it("offers no search box, and one action at a time", () => {
    const { onSearch } = bar({}, "legacy", NO_FACETS);
    expect(screen.queryByTestId("activity-filters-q")).toBeNull();
    fireEvent.click(screen.getByTestId("activity-filters-verb"));
    expect(screen.queryByRole("menuitemcheckbox")).toBeNull();
    expect(screen.getAllByRole("menuitemradio")[0]).toHaveTextContent("Any action");
    expect(onSearch).not.toHaveBeenCalled();
  });

  it("sends only what it applies, says what it left out, and is not filtered by it", () => {
    const view = activitySearchView({ q: "refund", verb: ["promote", "rollback"] }, "legacy");
    expect(view.filters).toEqual({});
    expect(view.dropped).toEqual(["search", "several actions"]);
    expect(view.filtered).toBe(false);
    // A newer one sends it all.
    expect(activitySearchView({ q: "refund", verb: ["promote", "rollback"] }, "full").filters).toEqual({ query: "refund", verbs: ["promote", "rollback"] });
  });

  it("is not sent a search longer than the server takes", () => {
    expect(activitySearchView({ q: "x".repeat(201) }, "full").queryError).toMatch(/at most 200 characters/);
  });
});

describe("useFeedFacets", () => {
  const SCOPE = { orgId: "org-a", projectId: "shop", envIds: [] as string[] };
  let requests: Record<string, unknown>[];
  beforeEach(() => {
    requests = [];
    setTransport(null);
  });

  function facetsOf(answer: { response: object } | { error: Error }, search: ActivitySearch = {}) {
    setTransport(
      mockTransport({
        "ActivityService.ListActivityFacets": (req: unknown) => {
          requests.push(req as Record<string, unknown>);
          if ("error" in answer) throw answer.error;
          return answer.response;
        },
      }),
    );
    const client = createTestQueryClient();
    const wrapper = ({ children }: { children: ReactNode }) => <QueryClientProvider client={client}>{children}</QueryClientProvider>;
    return renderHook(() => useFeedFacets(SCOPE, search), { wrapper });
  }

  it("is full once the server counts, each picker's answer its own", async () => {
    const { result } = facetsOf({ response: { verbs: [{ value: "promote", count: 3n }] } });
    await waitFor(() => expect(result.current.support).toBe("full"));
    expect(result.current.answers.verb?.verbs).toEqual([{ value: "promote", count: 3 }]);
  });

  it("asks each picker without its own filter (one request when none is set)", async () => {
    const { result } = facetsOf({ response: {} }, { q: "refund", verb: ["promote"] });
    await waitFor(() => expect(result.current.support).toBe("full"));
    const asked = requests.map((req) => [req.query, req.verbs]);
    expect(asked).toContainEqual(["refund", []]);
    expect(asked).toContainEqual(["refund", ["promote"]]);
  });

  it("is legacy when ListActivityFacets is Unimplemented, and asks once", async () => {
    const { result } = facetsOf({ error: new ConnectError("no such rpc", Code.Unimplemented) });
    await waitFor(() => expect(result.current.support).toBe("legacy"));
    expect(requests).toHaveLength(1);
  });

  it("blocks searched results on a failed capability probe", async () => {
    const { result } = facetsOf({ error: new ConnectError("denied", Code.PermissionDenied) });
    await waitFor(() => expect(result.current.support).toBe("error"));
    expect(activitySearchView({ q: "refund" }, result.current.support).queryError).toMatch(/Could not verify/);
  });

  it("blocks every new search field until a deferred probe succeeds", async () => {
    let resolve!: (value: object) => void;
    const response = new Promise<object>((done) => { resolve = done; });
    setTransport(mockTransport({ "ActivityService.ListActivityFacets": () => response }));
    const client = createTestQueryClient();
    const wrapper = ({ children }: { children: ReactNode }) => <QueryClientProvider client={client}>{children}</QueryClientProvider>;
    const { result } = renderHook(() => useFeedFacets(SCOPE, {}), { wrapper });
    for (const search of [{ q: "refund" }, { verb: ["promote", "rollback"] }, { kind: ["release", "issue"] }]) {
      expect(activitySearchView(search, result.current.support).queryError).toMatch(/Checking/);
    }
    await act(async () => resolve({}));
    await waitFor(() => expect(result.current.support).toBe("full"));
    expect(activitySearchView({ q: "refund" }, result.current.support).queryError).toBeUndefined();
  });

  it.each([
    { orgId: "org-b", projectId: "shop", envIds: [] },
    { orgId: "org-a", projectId: "other", envIds: [] },
    { orgId: "org-a", projectId: "shop", envIds: ["prod"] },
  ])("drops facet metadata immediately on scope change to %j, even on denial", async (nextScope) => {
    let deny!: (error: Error) => void;
    const pending = new Promise<object>((_, reject) => { deny = reject; });
    let first = true;
    setTransport(mockTransport({ "ActivityService.ListActivityFacets": () => {
      if (!first) return pending;
      first = false;
      return { actors: [{ actor: { id: "alice", name: "Alice" }, count: 7n }], verbs: [{ value: "promote", count: 7n }] };
    } }));
    const client = createTestQueryClient();
    const wrapper = ({ children }: { children: ReactNode }) => <QueryClientProvider client={client}>{children}</QueryClientProvider>;
    const { result, rerender } = renderHook(({ scope }) => useFeedFacets(scope, {}), { wrapper, initialProps: { scope: SCOPE } });
    await waitFor(() => expect(result.current.answers.actor?.actors[0]).toMatchObject({ count: 7 }));
    rerender({ scope: nextScope });
    expect(Object.values(result.current.answers).every((answer) => answer === undefined)).toBe(true);
    expect(result.current.support).toBe("pending");
    await act(async () => deny(new ConnectError("denied", Code.PermissionDenied)));
    await waitFor(() => expect(result.current.support).toBe("error"));
    expect(Object.values(result.current.answers).every((answer) => answer === undefined)).toBe(true);
  });
});
