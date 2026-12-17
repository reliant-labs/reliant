// Copyright (c) 2026 Reliant Labs

/**
 * GROUPS AND TAGS IN THE URL (project groups, owner 2026-11-29): `?group=`
 * and `?tag=` parse and serialize, a lens wins over a `?projects=` of several,
 * `?projects=<id>` beside a lens is one project zoomed into it, and every URL
 * that worked before (`?projects=all`, `?projects=a,b`, `/project/<id>`)
 * reads as it always did.
 */

import { act, renderHook } from "@testing-library/react";
import { afterEach, describe, expect, it } from "vitest";

import {
  focusParam,
  groupParam,
  lensKey,
  lensOfKey,
  lensOfSearch,
  normalizeTag,
  projectsParam,
  retainShellScope,
  sameLens,
  scopeOfSearch,
  scopeOfUrl,
  tagParam,
  urlNamesScope,
  withLens,
  withScope,
  type ScopeLens,
} from "../shellScope";
import {
  defaultScopeOfView,
  fillView,
  groupSectionScopeOf,
  lensGroupOf,
  resetShellScopeForTests,
  useShellGroupId,
  useShellScope,
  useShellScopeStore,
  viewOfDefaultScope,
} from "../shellScopeStore";
import { useWorkspaceStateStore } from "@/store/workspaceStateStore";
import { readParam, writeParam } from "../searchParams";

describe("?group= and ?tag=", () => {
  it("reads a group id, trimmed; nothing else is a group", () => {
    expect(readParam({ group: " grp-1 " }, groupParam)).toBe("grp-1");
    expect(readParam({ group: 42 }, groupParam)).toBe("42");
    expect(readParam({ group: "" }, groupParam)).toBeUndefined();
    expect(readParam({ group: ["a"] }, groupParam)).toBeUndefined();
  });

  it("reads tags as key:value, lower case, each once; anything else is dropped", () => {
    expect(readParam({ tag: "Team:Mobile" }, tagParam)).toEqual(["team:mobile"]);
    expect(readParam({ tag: "team:mobile,kind:expo,team:mobile" }, tagParam)).toEqual(["team:mobile", "kind:expo"]);
    expect(readParam({ tag: "nocolon, :x, a:b c" }, tagParam)).toBeUndefined();
    expect(readParam({ tag: "lang:go,bad" }, tagParam)).toEqual(["lang:go"]);
  });

  it("serializes back to the form it reads", () => {
    expect(writeParam({}, groupParam, "grp-1")).toEqual({ group: "grp-1" });
    expect(writeParam({}, tagParam, ["team:mobile", "kind:expo"])).toEqual({ tag: "team:mobile,kind:expo" });
    expect(writeParam({ tag: "x:y" }, tagParam, undefined)).toEqual({ tag: undefined });
  });

  it("a group wins over a tag; neither is no lens", () => {
    expect(lensOfSearch({ group: "g", tag: "a:b" })).toEqual({ kind: "group", groupId: "g" });
    expect(lensOfSearch({ tag: "a:b" })).toEqual({ kind: "tag", tags: ["a:b"] });
    expect(lensOfSearch({ projects: "all" })).toBeUndefined();
    expect(lensOfSearch(undefined)).toBeUndefined();
  });

  it("normalizes a tag as SetProjectTags stores it", () => {
    expect(normalizeTag(" Kind:Site ")).toBe("kind:site");
    expect(normalizeTag("repo:reliant-labs/forge")).toBe("repo:reliant-labs/forge");
    expect(normalizeTag("a:b:c")).toBeNull();
    expect(normalizeTag(`k:${"v".repeat(65)}`)).toBeNull();
  });

  it("a lens round-trips through its key (the setting's and storage's form)", () => {
    const lenses: ScopeLens[] = [{ kind: "group", groupId: "grp-1" }, { kind: "tag", tags: ["team:mobile", "kind:expo"] }];
    for (const lens of lenses) {
      expect(lensOfKey(lensKey(lens))).toEqual(lens);
    }
    expect(lensOfKey("project:p1")).toBeUndefined();
    expect(lensOfKey("group:")).toBeUndefined();
    expect(sameLens({ kind: "tag", tags: ["a:b", "c:d"] }, { kind: "tag", tags: ["c:d", "a:b"] })).toBe(true);
    expect(sameLens({ kind: "group", groupId: "g" }, null)).toBe(false);
  });
});

describe("a lens beside the projects", () => {
  it("withLens names the lens and drops several, All and the focus", () => {
    expect(withLens({ projects: "a,b", focus: "a", only: "x" }, { kind: "group", groupId: "g" })).toEqual({
      only: "x",
      group: "g",
      tag: undefined,
      projects: undefined,
      focus: undefined,
    });
  });

  it("withLens with a zoom names the one project inside it", () => {
    const search = withLens({}, { kind: "tag", tags: ["team:web"] }, "p2");
    expect(search).toMatchObject({ tag: "team:web", group: undefined, projects: "p2" });
    expect(scopeOfSearch(search)).toEqual({ mode: "one", projectId: "p2" });
  });

  it("dropping the lens leaves the projects as they were", () => {
    expect(withLens({ group: "g", projects: "a,b" }, undefined)).toMatchObject({ group: undefined, projects: "a,b" });
  });

  it("a lens names the scope; the nav fills nothing over it", () => {
    expect(urlNamesScope("/", { group: "g" })).toBe(true);
    expect(urlNamesScope("/", { tag: "a:b" })).toBe(true);
    expect(urlNamesScope("/", {})).toBe(false);
  });

  it("the lens rides along on a navigation that does not name it, like the projects", () => {
    const next = (search: Record<string, unknown>) => search;
    const kept = retainShellScope({ search: { group: "g", projects: "p1", tag: "a:b" }, next: () => next({ other: 1 }) });
    expect(kept).toMatchObject({ group: "g", projects: "p1", tag: "a:b", other: 1 });
    const named = retainShellScope({ search: { group: "g" }, next: () => next({ group: undefined }) });
    expect(named.group).toBeUndefined();
  });
});

describe("old URLs keep working", () => {
  it("?projects= still reads one, several and All", () => {
    expect(scopeOfSearch({ projects: "all" })).toEqual({ mode: "all" });
    expect(scopeOfSearch({ projects: "p1" })).toEqual({ mode: "one", projectId: "p1" });
    expect(scopeOfSearch({ projects: "p1,p2,p1" })).toEqual({ mode: "many", projectIds: ["p1", "p2"] });
    expect(scopeOfSearch({ projects: 7 })).toEqual({ mode: "one", projectId: "7" });
    expect(lensOfSearch({ projects: "p1,p2" })).toBeUndefined();
  });

  it("/project/<id> still names one project and wins over the search", () => {
    expect(scopeOfUrl("/project/p9", { projects: "all", group: "g" })).toEqual({ scope: { mode: "one", projectId: "p9" }, explicit: true });
  });

  it("withScope and the focus write as before", () => {
    expect(withScope({}, { mode: "many", projectIds: ["a", "b"] }, "a")).toEqual({ projects: "a,b", focus: "a" });
    expect(writeParam({}, projectsParam, { mode: "all" })).toEqual({ projects: "all" });
    expect(readParam({ focus: "app:shop" }, focusParam)).toBe("app:shop");
  });
});

describe("the default scope setting", () => {
  it("reads where I left off, All, a project, a group and a tag", () => {
    expect(viewOfDefaultScope("")).toBeNull();
    expect(viewOfDefaultScope(undefined)).toBeNull();
    expect(viewOfDefaultScope("all")).toEqual({ kind: "scope", scope: { mode: "all" } });
    expect(viewOfDefaultScope("project:p1")).toEqual({ kind: "scope", scope: { mode: "one", projectId: "p1" } });
    expect(viewOfDefaultScope("group:g1")).toEqual({ kind: "lens", lens: { kind: "group", groupId: "g1" } });
    expect(viewOfDefaultScope("tag:team:mobile")).toEqual({ kind: "lens", lens: { kind: "tag", tags: ["team:mobile"] } });
    expect(viewOfDefaultScope("nonsense")).toBeNull();
  });

  it("writes back what it reads", () => {
    for (const value of ["all", "project:p1", "group:g1", "tag:team:mobile"]) expect(defaultScopeOfView(viewOfDefaultScope(value))).toBe(value);
    expect(defaultScopeOfView(null)).toBe("");
  });

  it("fills an empty URL: always-open-in first, then the tab's lens, then the tab's scope", () => {
    const listed = new Set(["p1", "p2"]);
    const base = { setting: [], listed, contextProjectId: null };
    const always = { kind: "lens", lens: { kind: "group", groupId: "g" } } as const;
    expect(fillView({ ...base, always, tabLens: { kind: "tag", tags: ["a:b"] }, tabDefault: { mode: "all" } })).toEqual(always);
    expect(fillView({ ...base, always: null, tabLens: { kind: "tag", tags: ["a:b"] }, tabDefault: { mode: "all" } })).toEqual({
      kind: "lens",
      lens: { kind: "tag", tags: ["a:b"] },
    });
    expect(fillView({ ...base, always: null, tabLens: undefined, tabDefault: { mode: "one", projectId: "p2" } })).toEqual({
      kind: "scope",
      scope: { mode: "one", projectId: "p2" },
    });
    expect(fillView({ ...base, always: null, tabLens: undefined, tabDefault: undefined })).toBeNull();
    expect(fillView({ setting: undefined, listed: undefined, contextProjectId: null, always: null, tabLens: undefined, tabDefault: undefined })).toBe("wait");
  });
});

describe("the shell's group, for a new chat", () => {
  afterEach(() => resetShellScopeForTests());

  it("is the group lens the nav shows, a project zoomed into it included, and nothing else", () => {
    const { result } = renderHook(() => useShellGroupId());
    expect(result.current).toBeNull();
    act(() => useShellScopeStore.setState({ published: { scope: { mode: "many", projectIds: ["a", "b"] }, focus: null, lens: { kind: "group", groupId: "g1" } } }));
    expect(result.current).toBe("g1");
    act(() => useShellScopeStore.setState({ published: { scope: { mode: "one", projectId: "a" }, focus: null, lens: { kind: "group", groupId: "g1" } } }));
    expect(result.current).toBe("g1");
    act(() => useShellScopeStore.setState({ published: { scope: { mode: "many", projectIds: ["a"] }, focus: null, lens: { kind: "tag", tags: ["team:mobile"] } } }));
    expect(result.current).toBeNull();
    act(() => useShellScopeStore.setState({ published: { scope: { mode: "many", projectIds: ["a", "b"] }, focus: null } }));
    expect(result.current).toBeNull();
  });
});

describe("the shell's group sections, for chat search", () => {
  afterEach(() => {
    resetShellScopeForTests();
    useWorkspaceStateStore.setState({ projectFilterId: null });
  });

  const group: ScopeLens = { kind: "group", groupId: "g1" };

  it("a group's lens showing its projects lists the group's chats; a project zoomed into, or a tag, does not", () => {
    const many = { mode: "many" as const, projectIds: ["a", "b"] };
    expect(lensGroupOf(many, group)).toBe("g1");
    expect(groupSectionScopeOf(many, group)).toEqual({ mode: "many", projectIds: ["a", "b"], lensGroupId: "g1" });
    expect(lensGroupOf({ mode: "one", projectId: "a" }, group)).toBeNull();
    expect(groupSectionScopeOf({ mode: "one", projectId: "a" }, group)).toEqual({ mode: "one" });
    expect(lensGroupOf(many, { kind: "tag", tags: ["team:mobile"] })).toBeNull();
    expect(groupSectionScopeOf(many, null)).toEqual({ mode: "many", projectIds: ["a", "b"], lensGroupId: null });
    expect(groupSectionScopeOf({ mode: "all" }, null)).toEqual({ mode: "all" });
  });

  it("useShellScope is what the nav publishes, else the chat list's filter", () => {
    useWorkspaceStateStore.setState({ projectFilterId: "p1" });
    const { result } = renderHook(() => useShellScope());
    expect(result.current).toEqual({ mode: "one", projectId: "p1" });
    act(() => useShellScopeStore.setState({ published: { scope: { mode: "many", projectIds: ["a", "b"] }, focus: null, lens: group } }));
    expect(result.current).toEqual({ mode: "many", projectIds: ["a", "b"] });
    act(() => useShellScopeStore.setState({ published: null }));
    act(() => useWorkspaceStateStore.setState({ projectFilterId: null }));
    expect(result.current).toEqual({ mode: "all" });
  });
});
