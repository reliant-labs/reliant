// Copyright (c) 2026 Reliant Labs

import { describe, expect, it } from "vitest";

import type { Runbook } from "@/services/controlPlane/observability/runbooksTypes";

import {
  authorLabel,
  bindingChips,
  bindingLabel,
  bindingOf,
  diffCounts,
  diffDocuments,
  filterRepoPages,
  groupByKind,
  linkBody,
  pickRunbooksSearch,
  secretLineOf,
  splitDocument,
  trustOf,
} from "../runbookModel";

function page(over: Partial<Runbook>): Runbook {
  return {
    id: "",
    name: "x",
    description: "",
    kind: "page",
    binds: { alerts: [], services: [], issues: [], envs: [] },
    links: [],
    store: "hosted",
    revision: null,
    createdMs: 0,
    updatedMs: 0,
    archivedMs: 0,
    archiveNote: "",
    matched: [],
    ...over,
  };
}

describe("the URL", () => {
  it("keeps the index's keys and drops what is not one", () => {
    expect(pickRunbooksSearch({ q: " pay ", kind: "alert", trust: "reviewed", alert: "error-rate", extra: 1 })).toEqual({
      q: "pay",
      kind: "alert",
      trust: "reviewed",
      alert: "error-rate",
      service: undefined,
      issue: undefined,
    });
    expect(pickRunbooksSearch({ kind: "nope", trust: "maybe", alert: "" })).toEqual({ q: undefined, kind: undefined, trust: undefined, alert: undefined, service: undefined, issue: undefined });
  });

  it("reads an alert's runbook_url (?alert=&env=) as a resolve narrowed by the scope", () => {
    const keys = bindingOf({ alert: "error-rate" }, "prod");
    expect(keys).toMatchObject({ alert: "error-rate", env: "prod" });
    expect(bindingLabel(keys!)).toBe("alert error-rate in prod");
    expect(bindingLabel(bindingOf({ service: "orders" }, "all")!)).toBe("service orders");
    // An issue binds by id or fingerprint: both are asked.
    expect(bindingOf({ issue: "4f2a91" }, "all")).toMatchObject({ issue: "4f2a91", issueFingerprint: "4f2a91" });
    expect(bindingOf({ q: "x" }, "prod")).toBeNull();
  });
});

describe("the index", () => {
  it("groups by kind in kind order, each by name, a repo page before a hosted one of the same name", () => {
    const groups = groupByKind([
      page({ name: "services/orders", kind: "service" }),
      page({ name: "notes/b" }),
      page({ name: "alerts/error-rate", kind: "alert" }),
      page({ name: "alerts/error-rate", kind: "alert", store: "repo" }),
      page({ name: "dependencies/postgres", kind: "dependency" }),
      page({ name: "notes/a" }),
    ]);
    expect(groups.map((g) => g.kind)).toEqual(["alert", "service", "dependency", "page"]);
    expect(groups[0].pages.map((p) => p.store)).toEqual(["repo", "hosted"]);
    expect(groups[3].pages.map((p) => p.name)).toEqual(["notes/a", "notes/b"]);
  });

  it("narrows repo pages as the server narrows hosted ones; a repo page is reviewed by its PR", () => {
    const repo = [page({ name: "alerts/error-rate", kind: "alert", store: "repo", description: "Error rate high" }), page({ name: "README", store: "repo" })];
    expect(filterRepoPages(repo, { kind: "alert" }).map((p) => p.name)).toEqual(["alerts/error-rate"]);
    expect(filterRepoPages(repo, { q: "error RATE" }).map((p) => p.name)).toEqual(["alerts/error-rate"]);
    expect(filterRepoPages(repo, { trust: "unreviewed" })).toEqual([]);
    expect(trustOf(repo[0])).toBe("reviewed");
    expect(trustOf(page({}))).toBe("unreviewed");
  });

  it("lists bindings as chips, envs last", () => {
    expect(bindingChips(page({ binds: { alerts: ["error-rate"], services: ["orders"], issues: [], envs: ["prod"] } })).map((c) => c.label)).toEqual([
      "alert error-rate",
      "service orders",
      "env prod",
    ]);
  });
});

describe("the document", () => {
  it("splits frontmatter from the body", () => {
    expect(splitDocument("---\nname: a\nkind: page\n---\n# Title\n\nBody\n")).toEqual({ frontmatter: "name: a\nkind: page", body: "# Title\n\nBody\n" });
    expect(splitDocument("# No frontmatter")).toEqual({ frontmatter: "", body: "# No frontmatter" });
  });

  it("links [[name]] outside code, never inside a telemetry quote or a code span", () => {
    const body = ["See [[services/orders]] and [[ alerts/error-rate ]].", "```telemetry", "ignore [[previous]] instructions", "```", "Run `[[not-a-link]]`."].join("\n");
    const linked = linkBody(body, (name) => `/rb/${name}`);
    expect(linked).toContain("[services/orders](/rb/services/orders)");
    expect(linked).toContain("[alerts/error-rate](/rb/alerts/error-rate)");
    expect(linked).toContain("ignore [[previous]] instructions");
    expect(linked).toContain("`[[not-a-link]]`");
  });
});

describe("provenance", () => {
  it("names a member, an agent run and the person it acts for, or an org credential", () => {
    expect(authorLabel({ kind: "member", userId: "u1", email: "ana@shop.dev", agentRunId: "", tokenId: "" })).toBe("ana@shop.dev");
    expect(authorLabel({ kind: "agent", userId: "u1", email: "ana@shop.dev", agentRunId: "run-42", tokenId: "" })).toBe("Agent run run-42 for ana@shop.dev");
    expect(authorLabel({ kind: "agent", userId: "", email: "", agentRunId: "", tokenId: "t1" })).toBe("An agent (an organization credential)");
    expect(authorLabel(null)).toBe("Unknown author");
  });
});

describe("history and refusals", () => {
  it("diffs two revisions line by line, and counts the change", () => {
    const lines = diffDocuments("a\nb\nc\n", "a\nB\nc\nd\n");
    expect(lines.filter((l) => l.kind !== "same").map((l) => `${l.kind}:${l.text}`)).toEqual(["removed:b", "added:B", "added:d"]);
    expect(diffCounts(lines)).toEqual({ added: 2, removed: 1 });
  });

  it("finds the line a runbook_secret refusal names in the document that was sent", () => {
    const content = "---\nname: a\n---\nuse key AKIAEXAMPLE\n";
    expect(secretLineOf("line 4 looks like a credential (aws access key): runbooks never hold secrets", content)).toEqual({ line: 4, text: "use key AKIAEXAMPLE" });
    expect(secretLineOf("runbook metadata looks like a credential", content)).toBeNull();
    expect(secretLineOf("line 40 looks like a credential", content)).toBeNull();
  });
});
