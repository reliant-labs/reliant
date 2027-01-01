// Copyright (c) 2026 Reliant Labs

import { create } from "@bufbuild/protobuf";
import { describe, expect, it } from "vitest";

import { ChangeCostSchema } from "@/gen/reliant/v1/change_attribution_pb";

import { costWords, gitHubRepository, pullRequestOf } from "../madeByModel";

describe("pullRequestOf", () => {
  it.each([
    ["feat(web): checkout (#987)", 987],
    ["feat(web): checkout (#987) ", 987],
    ["Merge pull request #12 from acme/fix", 12],
    ['Revert "feat: checkout (#3)" (#44)', 44],
    ["fix #12 for good", null],
    ["feat: (#12) then more", null],
    ["feat: checkout (#0)", null],
    ["", null],
  ])("%j is pull request %s", (subject, want) => expect(pullRequestOf(subject)).toBe(want));
});

describe("gitHubRepository", () => {
  it.each([
    ["github.com/acme/shop", "acme/shop"],
    ["gitlab.com/acme/shop", null],
    ["github.com/acme", null],
    ["github.com.evil.test/acme/shop", null],
    ["", null],
  ])("%j is %s", (repo, want) => expect(gitHubRepository(repo)).toBe(want));
});

describe("costWords", () => {
  const text = (cost: Parameters<typeof create<typeof ChangeCostSchema>>[1]) => costWords(create(ChangeCostSchema, cost)).text;
  it("never calls an unknown cost zero", () => {
    expect(text({ callsWithoutPrice: 3n })).toBe("cost unknown");
    expect(text({ usdNanos: 0n })).toBe("$0.00");
  });
  it("says what a figure leaves out", () => {
    expect(text({ usdNanos: 4_100_000_000n })).toBe("$4.10");
    expect(text({ usdNanos: 4_100_000_000n, callsWithoutPrice: 1n })).toBe("at least $4.10");
    expect(text({ usdNanos: 4_100_000_000n, partial: true })).toBe("at least $4.10");
    expect(text({ usdNanos: 4_100_000_000n, shared: true, orgPaidOnly: true })).toBe("$4.10, org-paid, shared");
  });
});
