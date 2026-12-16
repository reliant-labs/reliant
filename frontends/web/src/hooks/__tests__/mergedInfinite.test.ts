// Copyright (c) 2026 Reliant Labs

import { QueryClient } from "@tanstack/react-query";
import { describe, expect, it } from "vitest";

import type { LiveEnv } from "@/services/forge/live";

import { memberActivityScopes } from "../activitySetQueries";
import { NO_NAMING, type AppSetValue } from "../appSet";
import { mergePage, type MergeCursor, type MergeStream } from "../mergedInfinite";

/** A member's list of `times` (newest first), served `per` rows a page, recording each page read. */
function stream(id: string, times: number[], per: number, reads: string[]): MergeStream<{ id: string; at: number }> {
  return {
    id,
    fetch: async (token) => {
      reads.push(`${id}:${token || "0"}`);
      const start = Number(token || 0);
      const items = times.slice(start, start + per).map((at) => ({ id: `${id}-${at}`, at }));
      return { items, next: start + per < times.length ? String(start + per) : "" };
    },
  };
}

const newer = (a: { at: number }, b: { at: number }) => a.at > b.at;
const context = { client: new QueryClient(), signal: new AbortController().signal };
const start = (n: number): MergeCursor<{ id: string; at: number }> => ({ streams: Array.from({ length: n }, () => ({ token: "", buffer: [], done: false })), seen: [] });

describe("mergePage", () => {
  it("merges several paged lists newest first, a page at a time, reading a member only when its rows run out", async () => {
    const reads: string[] = [];
    const streams = [stream("a", [90, 70, 50, 30, 10], 2, reads), stream("b", [80, 60, 40, 20], 2, reads)];
    const first = await mergePage(streams, start(2), 3, newer, undefined, context);
    expect(first.items.map((item) => item.at)).toEqual([90, 80, 70]);
    expect(reads).toEqual(["a:0", "b:0"]);
    const second = await mergePage(streams, first.cursor!, 3, newer, undefined, context);
    expect(second.items.map((item) => item.at)).toEqual([60, 50, 40]);
    expect(reads).toEqual(["a:0", "b:0", "a:2", "b:2"]);
    const rest = await mergePage(streams, second.cursor!, 10, newer, undefined, context);
    expect(rest.items.map((item) => item.at)).toEqual([30, 20, 10]);
    expect(rest.cursor).toBeNull();
  });

  it("lists a row two members both return once", async () => {
    const shared = (id: string): MergeStream<{ id: string; at: number }> => ({
      id,
      fetch: async () => ({ items: [{ id: `${id}-own`, at: 5 }, { id: "org-wide", at: 3 }], next: "" }),
    });
    const page = await mergePage([shared("a"), shared("b")], start(2), 10, newer, (item) => item.id, context);
    expect(page.items.map((item) => item.id)).toEqual(["a-own", "b-own", "org-wide"]);
  });
});

function env(id: string, name: string, project: string): LiveEnv {
  return { id, name, project } as LiveEnv;
}

const SET: AppSetValue = {
  focus: "shop",
  members: [
    { app: "shop", name: "shop", key: "p1", projectId: "p1" },
    { app: "billing", name: "billing", key: "p2", projectId: "p2" },
  ],
  beyondCap: 0,
  appOfEnv: new Map([
    ["shop-prod", "shop"],
    ["billing-prod", "billing"],
    ["shop-dev", "shop"],
  ]),
  membersOfEnv: new Map([
    ["appset:prod", [env("shop-prod", "prod", "shop"), env("billing-prod", "prod", "billing")]],
    ["appset:dev", [env("shop-dev", "dev", "shop")]],
  ]),
  liveView: {} as AppSetValue["liveView"],
  naming: NO_NAMING,
};

describe("memberActivityScopes", () => {
  it("is null outside a set and for a scope naming another app", () => {
    expect(memberActivityScopes(null, { orgId: "o", projectId: "shop", envIds: [] })).toBeNull();
    expect(memberActivityScopes(SET, { orgId: "o", projectId: "other", envIds: ["x"] })).toBeNull();
  });

  it("reads every member for the set's app, each in its own environments of the scoped name", () => {
    expect(memberActivityScopes(SET, { orgId: "o", projectId: "shop", envIds: [] })).toEqual([
      { orgId: "o", projectId: "shop", envIds: [] },
      { orgId: "o", projectId: "billing", envIds: [] },
    ]);
    expect(memberActivityScopes(SET, { orgId: "o", projectId: "shop", envIds: ["appset:prod"] })).toEqual([
      { orgId: "o", projectId: "shop", envIds: ["shop-prod"] },
      { orgId: "o", projectId: "billing", envIds: ["billing-prod"] },
    ]);
    // billing has no dev: it has nothing to say there.
    expect(memberActivityScopes(SET, { orgId: "o", projectId: "shop", envIds: ["appset:dev"] })).toEqual([{ orgId: "o", projectId: "shop", envIds: ["shop-dev"] }]);
  });
});
