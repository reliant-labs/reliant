// Copyright (c) 2025 Reliant Labs

/**
 * The org-less paths that forward into the tab's org with the flag
 * `web.org_routes` on (control-plane docs/design/unified-shell-and-projects.md
 * §3.4, §12): one row per legacy path, with where it lands in the org `acme`,
 * or that it stays where it is and why.
 */

import { describe, expect, it } from "vitest";

import { legacyOrgForward } from "../legacy";
import { inOrg } from "../org";

const FORWARDED: [path: string, landsAt: string][] = [
  ["/", "/o/acme"],
  ["/inbox", "/o/acme/inbox"],
  ["/inbox/", "/o/acme/inbox"],
  ["/apps", "/o/acme/apps"],
  ["/sites", "/o/acme/sites"],
  ["/usage", "/o/acme/usage"],
  ["/projects", "/o/acme/projects"],
  ["/projects/", "/o/acme/projects"],
  ["/tasks", "/o/acme/tasks"],
  ["/tasks/214", "/o/acme/tasks/214"],
  ["/tasks/goals/g-1", "/o/acme/tasks/goals/g-1"],
  ["/workflows", "/o/acme/workflows"],
  ["/workflows/library", "/o/acme/workflows/library"],
  ["/workflows/library/builtin%3A%2F%2Fget-it-right", "/o/acme/workflows/library/builtin%3A%2F%2Fget-it-right"],
  ["/workflows/runs", "/o/acme/workflows/runs"],
  ["/workflows/automations", "/o/acme/workflows/automations"],
  ["/workflow/new", "/o/acme/workflow/new"],
  ["/new", "/o/acme/new"],
  ["/forge/observability", "/o/acme/observability"],
  ["/forge/observability/logs", "/o/acme/observability/logs"],
  // The ML tab: its `?app=` is a filter, so it forwards whatever the query says.
  ["/forge/ml", "/o/acme/ml"],
  ["/forge/ml/runs", "/o/acme/ml/runs"],
  // An app's console by name: into the tab's org, which its reads already used (U18; ResolveAppOrgs, U4, refines it).
  ["/forge/p/shop", "/o/acme/apps/shop"],
  ["/forge/p/shop/releases", "/o/acme/apps/shop/releases"],
  ["/forge/p/shop/observability/logs", "/o/acme/apps/shop/observability/logs"],
  ["/apps/shop", "/o/acme/apps/shop"],
  ["/apps/shop/releases", "/o/acme/apps/shop/releases"],
];

const STAYS: [path: string, why: string, search?: Record<string, unknown>][] = [
  ["/workflows/library/fix-my-pr", "a saved workflow by name: its own org decides (U4), never the tab's (R7)"],
  ["/workflows/library/builtin-lookalike", "a saved workflow whose name only looks built-in (R7)"],
  ["/workflow/fix-my-pr", "the builder by name: a saved workflow's, or a built-in's bare name, indistinguishable (R7)"],
  ["/project/p-1", "a project by id: its routes' loader goes to the project's org (lib/projectRouteResolve.ts), never the tab's"],
  ["/projects/p-1", "a project's page, by id: the project's org (lib/projectRouteResolve.ts)"],
  ["/projects/p-1/settings", "a project's page, by id: the project's org"],
  ["/projects/p-1/workspaces", "a project's page, by id: the project's org"],
  ["/workflows/runs/c-1", "a run by id: the resolver (U4)"],
  ["/c/c-1", "a chat by id: it names its org, and its route's loader goes there (U5), never the tab's"],
  ["/c/c-1/t/t-1", "a thread of a chat: the chat's org (U5)"],
  ["/workflows/automations/t-1", "an automation by id: the resolver (U4)"],
  ["/forge", "the console's entry: it redirects to the Apps list (an org path) or resolves ?project= (U4)"],
  ["/forge/env/prod", "a retired console path naming an app: U4"],
  ["/forge/observability", "an app in the query: U4", { project: "shop" }],
  ["/forge/observability/logs", "an app in the query: U4", { forgeProject: "shop" }],
  ["/settings", "Settings: the split is U8"],
  ["/settings/machines/d-1", "machines: U8"],
  ["/onboarding", "setup: R11"],
  ["/m/chats", "the mobile tree: U15"],
  ["/m/chats/c-1", "the mobile tree: U15"],
  ["/workflow", "retired: redirects to a current path first"],
  ["/runs/c-1", "retired: redirects to a current path first"],
  ["/automations", "retired: redirects to a current path first"],
  ["/auth", "never org-scoped"],
  ["/oauth/cli", "never org-scoped"],
  ["/claim", "never org-scoped"],
  ["/accept-invite", "never org-scoped"],
  ["/o/acme/inbox", "already in an org"],
];

describe("legacyOrgForward", () => {
  it.each(FORWARDED)("%s forwards to %s", (path, landsAt) => {
    const forwarded = legacyOrgForward(path);
    expect(forwarded).not.toBeNull();
    expect(inOrg("acme", forwarded!)).toBe(landsAt);
  });

  it.each(STAYS)("%s stays (%s)", (path, _why, search) => {
    expect(legacyOrgForward(path, search)).toBeNull();
  });
});
