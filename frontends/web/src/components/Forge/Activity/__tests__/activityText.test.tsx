// Copyright (c) 2025 Reliant Labs

/**
 * How the activity verbs read: the issue triage verbs control-plane records
 * (resolve, ignore, unresolve), the issues worker's observations
 * (issue_opened, issue_regressed), and query_database — "Ada queried prod DB:
 * <reason>" with rows, duration and the statement's hash, never the SQL.
 */

import { describe, expect, it } from "vitest";
import { render, screen, within } from "@testing-library/react";

import type { ActivityEvent } from "@/services/controlPlane/observability/activityApi";

import { ActivityRow } from "../ActivityFeed";
import { activitySentence, activityText, shortSha } from "../activityText";

const T = Date.UTC(2026, 9, 22, 12);

function event(over: Partial<ActivityEvent>): ActivityEvent {
  return {
    id: "a1",
    atMs: T,
    actor: { id: "u1", name: "Ada", kind: "user" },
    verb: "promote",
    target: { kind: "issue", id: "iss-1", label: "TypeError: x is undefined" },
    env: { id: "env-prod", name: "prod" },
    project: "shop",
    via: "console",
    detail: {},
    ...over,
  };
}

const SHA = "3f9a1c2b7d4e5f60718293a4b5c6d7e8f90a1b2c3d4e5f60718293a4b5c6d7e8";

describe("query_database", () => {
  const q = event({
    verb: "query_database",
    via: "cli",
    target: { kind: "database", id: "shop", label: "shop" },
    detail: { reason: "checking the CreateOrder timeouts", row_count: "42", duration_ms: "31", sql_sha256: SHA },
  });

  it("says who queried which environment's database and why, with rows, duration and the short hash", () => {
    expect(activitySentence(q)).toBe("Ada queried prod DB: checking the CreateOrder timeouts via CLI");
    expect(activityText(q).facts).toEqual(["shop", "42 rows", "31 ms", "sql 3f9a1c2b"]);
    expect(shortSha(SHA)).toBe("3f9a1c2b");
  });

  it("never shows SQL: a detail it does not know is not rendered", () => {
    const withSql = event({ ...q, detail: { ...q.detail, sql: "select * from secrets" } });
    render(
      <ol>
        <ActivityRow event={withSql} now={T + 60_000} />
      </ol>
    );
    const row = screen.getByTestId("activity-a1");
    expect(row).toHaveAttribute("data-verb", "query_database");
    expect(row).toHaveTextContent("Ada queried prod DB: checking the CreateOrder timeouts");
    // The channel ends the sentence's line; the second line is only the facts.
    expect(within(row).getByTestId("activity-via")).toHaveTextContent("· via CLI");
    expect(within(row).getByTestId("activity-facts")).toHaveTextContent(/^shop42 rows31 mssql 3f9a1c2b$/);
    expect(row).not.toHaveTextContent("select");
  });

  it("has no second line when the event's only extra is its channel", () => {
    render(
      <ol>
        <ActivityRow event={event({ ...q, verb: "promote", target: { kind: "release", id: "r1", label: "v1.8.3" }, detail: {} })} now={T + 60_000} />
      </ol>
    );
    const row = screen.getByTestId("activity-a1");
    expect(within(row).getByTestId("activity-via")).toHaveTextContent("via CLI");
    expect(within(row).queryByTestId("activity-facts")).toBeNull();
  });

  it("says who opened a database, and who browsed a table, on which environment and why", () => {
    const opened = event({ verb: "describe_database", via: "console", target: { kind: "database", id: "shop", label: "" }, detail: { reason: "checking a refund", duration_ms: "14" } });
    expect(activitySentence(opened)).toBe("Ada opened the shop database on prod: checking a refund");
    expect(activityText(opened).facts).toEqual(["14 ms"]);
    const browsed = event({
      verb: "browse_table",
      via: "console",
      target: { kind: "table", id: "public.orders", label: "" },
      detail: { reason: "checking a refund", database: "shop", duration_ms: "9" },
    });
    expect(activitySentence(browsed)).toBe("Ada browsed public.orders in the shop database on prod: checking a refund");
    render(
      <ol>
        <ActivityRow event={browsed} now={T + 60_000} />
      </ol>
    );
    // The sentence names the environment: the row adds no second "in prod".
    expect(screen.getByTestId("activity-a1")).toHaveTextContent("Ada browsed public.orders in the shop database on prod: checking a refund9 ms");
    expect(activitySentence(event({ ...opened, env: null, detail: {} }))).toBe("Ada opened the shop database");
  });

  it("says one row, and a database with no environment by name", () => {
    const one = event({ ...q, env: null, detail: { row_count: "1" } });
    expect(activitySentence(one)).toBe("Ada queried the shop database via CLI");
    expect(activityText(one).facts).toEqual(["1 row"]);
  });
});

describe("issue triage", () => {
  it("phrases a resolve with when it takes effect", () => {
    expect(activitySentence(event({ verb: "resolve", detail: { resolve_in: "next_release", from: "unresolved" } }))).toBe(
      "Ada resolved TypeError: x is undefined in the next release in prod"
    );
    expect(activitySentence(event({ verb: "resolve", detail: { resolve_in: "version", version: "v1.8.4" } }))).toBe(
      "Ada resolved TypeError: x is undefined in v1.8.4 in prod"
    );
    expect(activityText(event({ verb: "resolve", detail: { from: "regressed", resolve_in: "now" } })).action).toBe("resolved the regression");
  });

  it("phrases an ignore with its end, and a reopen with what it was", () => {
    expect(activityText(event({ verb: "ignore", detail: {} })).tail).toBe("until unignored");
    expect(activityText(event({ verb: "ignore", detail: { ignored_until: new Date(T).toISOString() } })).tail).toMatch(/^until /);
    expect(activitySentence(event({ verb: "unresolve", detail: { from: "resolved" } }))).toBe("Ada reopened TypeError: x is undefined (was resolved) in prod");
  });

  it("names the platform's own observations as Reliant", () => {
    const system = { id: "reliant", name: "reliant", kind: "system" as const };
    expect(activitySentence(event({ verb: "issue_opened", actor: system, via: "reliant", detail: { service: "api", platform: "server", version: "v1.8.3" } }))).toBe(
      "Reliant saw a new issue: TypeError: x is undefined in prod"
    );
    const regressed = activityText(event({ verb: "issue_regressed", actor: system, via: "reliant", detail: { service: "web", version: "v1.8.3" } }));
    expect(`${regressed.action} ${regressed.tail}`).toBe("reopened as regressed");
    expect(regressed.facts).toEqual(["web", "seen again in v1.8.3"]);
  });
});

describe("the storage browser", () => {
  const opened = event({ verb: "open_bucket", target: { kind: "bucket", id: "uploads", label: "" }, detail: { reason: "checking an avatar" } });

  it("says who opened which bucket on which environment and why", () => {
    expect(activitySentence(opened)).toBe("Ada opened the uploads bucket on prod: checking an avatar");
    expect(activityText(opened).facts).toEqual([]);
    expect(activitySentence(event({ ...opened, env: null, detail: {} }))).toBe("Ada opened the uploads bucket");
  });

  it("says a file was downloaded, with its size, and never which file", () => {
    const downloaded = event({
      verb: "download_object",
      via: "console",
      target: { kind: "bucket", id: "uploads", label: "" },
      // A key in the detail would be a server bug: the row must not render it.
      detail: { reason: "checking an avatar", size: "1572864", key: "avatars/ada.png" },
    });
    expect(activitySentence(downloaded)).toBe("Ada downloaded a file from the uploads bucket on prod: checking an avatar");
    expect(activityText(downloaded).facts).toEqual(["1.5 MiB"]);
    render(
      <ol>
        <ActivityRow event={downloaded} now={T + 60_000} />
      </ol>
    );
    const row = screen.getByTestId("activity-a1");
    // The sentence names the environment: the row adds no second "in prod".
    expect(row).toHaveTextContent("Ada downloaded a file from the uploads bucket on prod: checking an avatar1.5 MiB");
    expect(row).not.toHaveTextContent("avatars/ada.png");
    expect(activityText(event({ ...downloaded, detail: { size: "" } })).facts).toEqual([]);
  });
});

describe("other verbs", () => {
  it("phrases the known ones, and shows an unknown token as words rather than guessing a tense", () => {
    expect(activityText(event({ verb: "promote" })).action).toBe("promoted");
    expect(activityText(event({ verb: "set_run_state" })).action).toBe("set run state");
  });
});

describe("restart", () => {
  const backups = event({
    verb: "restart",
    actor: { id: "reliant", name: "reliant", kind: "system" },
    via: "reliant",
    target: { kind: "managed_database", id: "dep-1", label: "notes" },
    env: { id: "env-prod", name: "production" },
    detail: { reason: "backups_turned_on" },
  });

  it("says why Reliant restarted a database, and names the environment once", () => {
    const sentence = "Reliant restarted the database notes in production to turn on its backups";
    expect(activitySentence(backups)).toBe(sentence);
    render(
      <ol>
        <ActivityRow event={backups} now={T + 60_000} />
      </ol>
    );
    const row = screen.getByTestId("activity-a1");
    expect(row).toHaveAccessibleName(sentence);
    expect(within(row).getByText(/^Reliant/).closest("p")).toHaveTextContent(new RegExp(`^${sentence}$`));
    expect(activitySentence({ ...backups, env: null })).toBe("Reliant restarted the database notes to turn on its backups");
  });

  it("words every other restart as before", () => {
    expect(activitySentence({ ...backups, detail: {} })).toBe("Reliant restarted notes in production");
    expect(activitySentence({ ...backups, detail: { reason: "something_else" } })).toBe("Reliant restarted notes in production");
    expect(activitySentence(event({ verb: "restart", target: { kind: "deployment", id: "d1", label: "api" } }))).toBe("Ada restarted api in prod");
  });
});
