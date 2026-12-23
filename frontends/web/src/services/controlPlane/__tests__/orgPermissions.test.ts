/**
 * The levels and words of Settings › Members › Permissions. The scope lists
 * themselves are held to forge's catalog by Go (internal/orgpermcontract);
 * these pin what the page derives from them.
 */
import { describe, expect, it } from "vitest";

import { FORGE_TOKEN_SCOPES, ORG_PERMISSION_ONLY_SCOPES } from "../forgeTokens";
import type { GrantEnvironment, MemberPermissions } from "../memberPermissions";
import {
  LEVELS,
  ORG_PERMISSIONS,
  appsWithExtraAccess,
  changeLevel,
  envLabel,
  isSensitive,
  levelById,
  levelOf,
  memberSummary,
  missingFromRole,
  shortLabel,
} from "../orgPermissions";

const viewer = [...levelById("viewer").scopes];
const developer = [...levelById("developer").scopes];

const env = (id: string, project: string, name = "dev", kind: GrantEnvironment["kind"] = "persistent"): GrantEnvironment => ({
  id, project, name, kind, protected: false, grantable: [],
});
const member = (scopes: string[], environmentGrants: MemberPermissions["environmentGrants"] = [], role = "member"): MemberPermissions => ({
  userId: "u", email: "u@example.test", role, scopes, environmentGrants,
});

describe("orgPermissions", () => {
  it("words every offered permission with the Tokens page's labels", () => {
    const labels = new Map([...FORGE_TOKEN_SCOPES, ...ORG_PERMISSION_ONLY_SCOPES].map((s) => [s.scope, s]));
    for (const p of ORG_PERMISSIONS) {
      const source = labels.get(p.scope);
      expect(source, p.scope).toBeDefined();
      expect(p.label).toBe(source!.label);
      expect(source!.short, `${p.scope} needs a short label`).toBeTruthy();
    }
    expect(shortLabel("db:query")).toBe("Query databases");
    expect(shortLabel("future:thing")).toBe("future:thing");
  });

  it("marks exactly the data-revealing scopes sensitive, and puts none in a level", () => {
    const sensitive = ORG_PERMISSIONS.filter((p) => p.sensitive).map((p) => p.scope).sort();
    expect(sensitive).toEqual(["db:query", "deploy:config:read", "obs:content:read", "secret:use", "storage:read"]);
    for (const level of LEVELS) for (const s of level.scopes) expect(isSensitive(s), `${level.id} ${s}`).toBe(false);
  });

  it("offers no member's or person's own scope as an org permission", () => {
    const offered = ORG_PERMISSIONS.map((p) => p.scope);
    for (const s of ["obs:read", "obs:triage", "tests:write", "runbooks:read", "reliant:api", "daemon:connect", "sourcemaps:write"]) {
      expect(offered).not.toContain(s);
    }
  });

  it("reads the widest level held whole, and the rest as extras", () => {
    expect(levelOf([])).toMatchObject({ id: "none", extras: [] });
    expect(levelOf(viewer)).toMatchObject({ id: "viewer", extras: [] });
    expect(levelOf([...developer, "db:query", "secret:read"])).toMatchObject({ id: "developer", extras: ["secret:read", "db:query"] });
    // Part of a level is no level.
    expect(levelOf(["deploy:read", "db:query"])).toMatchObject({ id: "custom", extras: ["deploy:read", "db:query"] });
  });

  it("changes level by swapping the level's scopes and keeping the extras", () => {
    const down = changeLevel([...developer, "db:query"], "viewer");
    expect([...down.next].sort()).toEqual([...viewer, "db:query"].sort());
    expect(down.added).toEqual([]);
    expect(down.removed).toEqual(developer.filter((s) => !viewer.includes(s)).sort((a, b) =>
      ORG_PERMISSIONS.findIndex((p) => p.scope === a) - ORG_PERMISSIONS.findIndex((p) => p.scope === b)));

    const up = changeLevel(["deploy:read", "db:query"], "developer");
    expect(up.removed).toEqual([]);
    expect([...up.next].sort()).toEqual([...developer, "db:query"].sort());

    const off = changeLevel([...viewer, "future:thing"], "none");
    expect(off.next).toEqual(["future:thing"]);
  });

  it("names environments by app, and counts the apps with extra access", () => {
    expect(envLabel(env("a", "shop", "prod"))).toBe("shop/prod");
    expect(envLabel(env("b", "", "dev"))).toBe("dev");
    const envs = [env("cp", "control-plane"), env("shop", "shop"), env("laptop", "shop", "laptop", "local"), env("old", "")];
    const m = member(["deploy:write"], [
      { environmentId: "cp", scopes: ["db:query"] },
      { environmentId: "laptop", scopes: ["db:query"] },
      { environmentId: "old", scopes: ["secret:write"] },
      // Covered org-wide: no extra access.
      { environmentId: "shop", scopes: ["deploy:write"] },
    ]);
    expect(appsWithExtraAccess(m, envs).sort()).toEqual(["No app recorded", "control-plane", "shop"]);
    expect(memberSummary(m, envs)).toBe("Member · Custom · extra access in 3 apps");
    expect(memberSummary(member(viewer), envs)).toBe("Member · Viewer");
    expect(memberSummary(member([]), envs)).toBe("Member · No org-wide access");
  });

  it("says what an owner's role set is missing", () => {
    const all = ORG_PERMISSIONS.map((p) => p.scope);
    expect(missingFromRole(member(all, [], "owner"))).toEqual([]);
    expect(memberSummary(member(all, [], "owner"), [])).toBe("Owner · every permission");
    const short = all.filter((s) => s !== "events:read");
    expect(missingFromRole(member(short, [], "owner"))).toEqual(["events:read"]);
    expect(memberSummary(member(short, [], "admin"), [])).toBe("Admin · missing 1 permission");
  });
});
