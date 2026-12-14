// Part of @reliantlabs/forge-web-runtime — the web twin of forge/pkg.
//
// One record per client-side navigation to a new route, never for the page
// load itself, held while the SDK loads and handed on in order once it runs.
import { afterEach, describe, expect, it, vi } from "vitest";

import {
  holdRouteChanges,
  MAX_HELD_ROUTE_CHANGES,
  type RouteChange,
  routeChangeAttributes,
} from "./route-changes.js";

afterEach(() => {
  vi.unstubAllGlobals();
});

function clock() {
  let now = 0;
  vi.stubGlobal("performance", { now: () => now });
  return (ms: number) => {
    now = ms;
  };
}

describe("holdRouteChanges", () => {
  it("records a change, never the route at install (the page load) or a repeat", () => {
    const at = clock();
    const out: RouteChange[] = [];
    const routes = holdRouteChanges(() => true);
    routes.attach((c) => out.push(c));

    at(5);
    routes.note("/", null);
    at(10);
    routes.note("/orders/:id", "/");
    routes.note("/orders/:id", "/orders/:id");

    expect(out).toEqual([{ at: 10, route: "/orders/:id", from: "/" }]);
  });

  it("holds changes until attach, then hands them on in order at their own times", () => {
    const at = clock();
    const out: RouteChange[] = [];
    const routes = holdRouteChanges(() => true);
    routes.note("/", null);
    at(100);
    routes.note("/pricing", "/");
    at(200);
    routes.note("/sign-in", "/pricing");
    expect(out).toEqual([]);

    routes.attach((c) => out.push(c));
    at(300);
    routes.note("/", "/sign-in");

    expect(out).toEqual([
      { at: 100, route: "/pricing", from: "/" },
      { at: 200, route: "/sign-in", from: "/pricing" },
      { at: 300, route: "/", from: "/sign-in" },
    ]);
  });

  it(`holds at most ${MAX_HELD_ROUTE_CHANGES}`, () => {
    clock();
    const out: RouteChange[] = [];
    const routes = holdRouteChanges(() => true);
    for (let i = 0; i < MAX_HELD_ROUTE_CHANGES + 10; i++) {
      routes.note(i % 2 ? "/a" : "/b", i % 2 ? "/b" : "/a");
    }
    routes.attach((c) => out.push(c));
    expect(out).toHaveLength(MAX_HELD_ROUTE_CHANGES);
  });

  it("hands nothing on while disabled, after stop(), or when emit throws", () => {
    clock();
    let enabled = false;
    const out: RouteChange[] = [];
    const routes = holdRouteChanges(() => enabled);
    routes.attach((c) => out.push(c));
    routes.note("/a", "/");
    expect(out).toEqual([]);

    enabled = true;
    const throwing = holdRouteChanges(() => true);
    throwing.attach(() => {
      throw new Error("boom");
    });
    expect(() => throwing.note("/a", "/")).not.toThrow();

    routes.note("/b", "/a");
    routes.stop();
    routes.note("/c", "/b");
    routes.attach((c) => out.push(c));
    routes.note("/d", "/c");
    expect(out.map((c) => c.route)).toEqual(["/b"]);
  });
});

describe("routeChangeAttributes", () => {
  it("carries the routes, never a URL", () => {
    expect(
      routeChangeAttributes({ at: 1, route: "/orders/:id", from: "/" }),
    ).toEqual({
      component: "route-change",
      "forge.route": "/orders/:id",
      "forge.route.from": "/",
    });
  });
});
