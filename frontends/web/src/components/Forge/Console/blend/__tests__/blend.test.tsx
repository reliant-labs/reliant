// Copyright (c) 2026 Reliant Labs

/**
 * The blended pages' shared parts (dev-docs/design/group-console.md): which
 * apps a page shows and why the others are left out (blendApps), the notes
 * that say so, one tagged list across apps (mergeTagged), and the per-app
 * probes (useFanOut).
 */

import { useMemo } from "react";
import { describe, expect, it } from "vitest";
import { render, screen } from "@testing-library/react";

import type { AppEnv, AppSummary } from "@/services/forge/apps";

vi.mock("@/fixtures/scope", () => ({ AppScopeProvider: ({ children }: { children: React.ReactNode }) => <>{children}</> }));

const { BLEND_MAX_APPS, BlendNotes, blendApps, blendFacts, blendTagged, envNamesOf, mergeTagged, sameFields, useFanOut } = await import("..");

const app = (name: string, deployed = true) => ({ key: `p-${name}`, name, app: name, deployed });

const env = (name: string, extra: Partial<AppEnv> = {}): AppEnv => ({
  id: `env-${name}`,
  name,
  preview: false,
  verdict: "converged",
  release: "v1",
  links: [],
  loading: false,
  unread: false,
  ...extra,
});

const summary = (name: string, envs: AppEnv[], lastDeployedAt?: string): AppSummary => ({ name, envs, previews: 0, lastDeployedAt });

describe("blendApps", () => {
  const apps = [app("shop"), app("billing"), app("docs", false), app("search")];
  const summaries = [
    summary("shop", [env("prod"), env("staging")]),
    summary("billing", [env("prod")]),
    summary("search", [env("staging")]),
  ];

  it("shows every deployed app with the chosen environment, and names the rest with why", () => {
    const out = blendApps(apps, summaries, "prod", undefined);
    expect(out.shown.map((candidate) => candidate.app)).toEqual(["shop", "billing"]);
    expect(out.shown[0]!.envs.map((candidate) => candidate.name)).toEqual(["prod"]);
    expect(out.undeployed.map((candidate) => candidate.app)).toEqual(["docs"]);
    // Strict: search has no prod, so it is not shown in staging instead.
    expect(out.notInEnv.map((candidate) => candidate.app)).toEqual(["search"]);
  });

  it("shows every long-lived environment of every app under all", () => {
    const out = blendApps(apps, [...summaries, summary("search", [env("staging"), env("pr-1", { preview: true })])].slice(1), "all", undefined);
    const search = out.shown.find((candidate) => candidate.app === "search");
    expect(search?.envs.map((candidate) => candidate.name)).toEqual(["staging"]);
  });

  it("narrows to the filtered app", () => {
    const out = blendApps(apps, summaries, "prod", "billing");
    expect(out.shown.map((candidate) => candidate.app)).toEqual(["billing"]);
    expect(out.undeployed).toEqual([]);
    expect(out.notInEnv).toEqual([]);
  });

  it("keeps every app the catalog calls deployed while the org read loads", () => {
    const out = blendApps(apps, undefined, "prod", undefined);
    expect(out.shown.map((candidate) => candidate.app)).toEqual(["shop", "billing", "search"]);
    expect(out.undeployed.map((candidate) => candidate.app)).toEqual(["docs"]);
  });

  it("caps the fan-out at the most recently deployed apps, in the shell's order", () => {
    const many = Array.from({ length: BLEND_MAX_APPS + 2 }, (_, index) => app(`a${index}`));
    const sums = many.map((candidate, index) => summary(candidate.app, [env("prod")], new Date(Date.UTC(2026, 0, 1 + index)).toISOString()));
    const out = blendApps(many, sums, "prod", undefined);
    expect(out.shown).toHaveLength(BLEND_MAX_APPS);
    // The two oldest deploys are left out, and said.
    expect(out.beyondCap.map((candidate) => candidate.app)).toEqual(["a0", "a1"]);
    expect(out.shown[0]!.app).toBe("a2");
  });
});

describe("BlendNotes and facts", () => {
  it("names every app left out, with why", () => {
    render(<BlendNotes scope={{ env: "prod", undeployed: [app("docs", false)], notInEnv: [app("search")], beyondCap: [] }} />);
    expect(screen.getByTestId("blend-notes").textContent).toBe("No prod: search · Not deployed: docs");
  });

  it("says nothing when every app is shown", () => {
    const { container } = render(<BlendNotes scope={{ env: "prod", undeployed: [], notInEnv: [], beyondCap: [] }} />);
    expect(container.textContent).toBe("");
  });

  it("states the apps and the environment", () => {
    expect(blendFacts({ shown: [{ ...app("a"), summary: undefined, envs: [] }, { ...app("b"), summary: undefined, envs: [] }], env: "prod", only: undefined })).toBe("2 apps in prod");
    expect(blendFacts({ shown: [], env: "all", only: "a" })).toBe("One app in all environments");
    expect(blendFacts({ shown: [{ ...app("a"), summary: undefined, envs: [] }], env: "prod", only: undefined, needsDeploy: false })).toBe("1 app");
  });

  it("says how many of the scope's apps it shows when it leaves some out", () => {
    const shown = [app("shop"), app("billing"), app("search")].map((candidate) => ({ ...candidate, summary: undefined, envs: [] }));
    const all = [...shown, app("ledger", false)];
    expect(blendFacts({ shown, all, env: "prod", only: undefined })).toBe("3 of 4 apps in prod");
    expect(blendFacts({ shown, all: shown, env: "prod", only: undefined })).toBe("3 apps in prod");
    // `?only=` narrows on purpose: the filter, not the facts, says which.
    expect(blendFacts({ shown: shown.slice(0, 1), all, env: "prod", only: "shop" })).toBe("One app in prod");
  });

  it("tags each item with its app only when more than one app is shown", () => {
    const shown = (...names: string[]) => names.map((name) => ({ ...app(name), summary: undefined, envs: [] }));
    expect(blendTagged({ shown: shown("a", "b") })).toBe(true);
    // One app (the filter, or a group with one deployed app): the header names it, every tag would repeat it.
    expect(blendTagged({ shown: shown("a") })).toBe(false);
    expect(blendTagged({ shown: [] })).toBe(false);
  });

  it("lists every app's environment names, prod first", () => {
    expect(envNamesOf([summary("a", [env("staging"), env("prod")]), summary("b", [env("dev")]), undefined])).toEqual(["prod", "dev", "staging"]);
  });
});

describe("mergeTagged", () => {
  it("merges every app's items into one list, each with its app, in the page's order", () => {
    const apps = [app("shop"), app("billing"), app("search")];
    const results = new Map([
      ["shop", { items: [3, 1] }],
      ["billing", { items: [2] }],
    ]);
    const merged = mergeTagged(apps, results, (result) => result.items, (a, b) => a - b);
    expect(merged.map((entry) => `${entry.app.app}:${entry.item}`)).toEqual(["shop:1", "billing:2", "shop:3"]);
  });
});

describe("sameFields", () => {
  it("compares results field by field", () => {
    const items = [1];
    expect(sameFields({ items, n: 1 }, { items, n: 1 })).toBe(true);
    expect(sameFields({ items, n: 1 }, { items: [1], n: 1 })).toBe(false);
    expect(sameFields({ n: 1 }, { n: 1, m: 2 })).toBe(false);
    expect(sameFields(1, 1)).toBe(true);
  });
});

describe("useFanOut", () => {
  function useCount(candidate: { app: string }) {
    return useMemo(() => ({ items: [candidate.app.length] }), [candidate.app]);
  }

  function Page({ apps }: { apps: ReturnType<typeof app>[] }) {
    const fan = useFanOut(apps, useCount, { page: { kind: "overview" } });
    const merged = mergeTagged(apps, fan.results, (result) => result.items);
    return (
      <>
        {fan.probes}
        <p data-testid="merged">{merged.map((entry) => `${entry.app.app}=${entry.item}`).join(",")}</p>
        <p data-testid="pending">{fan.pending}</p>
      </>
    );
  }

  it("publishes each app's result and merges them", async () => {
    render(<Page apps={[app("shop"), app("search")]} />);
    expect(await screen.findByText("shop=4,search=6")).toBeTruthy();
    expect(screen.getByTestId("pending").textContent).toBe("0");
  });

  it("drops an app's result when it leaves the page", async () => {
    const { rerender } = render(<Page apps={[app("shop"), app("search")]} />);
    await screen.findByText("shop=4,search=6");
    rerender(<Page apps={[app("search")]} />);
    expect(await screen.findByText("search=6")).toBeTruthy();
  });
});
