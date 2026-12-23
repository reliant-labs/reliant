import { readFileSync } from "node:fs";
import { resolve } from "node:path";
import { afterEach, describe, expect, it, vi } from "vitest";

const loaded = vi.hoisted(() => [] as string[]);
vi.mock("../../App", () => (loaded.push("App"), { default: null }));
vi.mock("../../components/inbox/InboxPage", () => (loaded.push("InboxPage"), {}));
vi.mock("../../components/Projects/ProjectsPage", () => (loaded.push("ProjectsPage"), {}));
vi.mock("../../components/Mobile/MobileShell", () => (loaded.push("MobileShell"), {}));
vi.mock("../../components/Mobile/MobileSplitLayout", () => (loaded.push("MobileSplitLayout"), {}));
vi.mock("../../components/Mobile/MobileChatScreen", () => (loaded.push("MobileChatScreen"), {}));

import { firstPageImporters, startFirstPageChunks } from "../firstPageChunks";

const source = (file: string) => readFileSync(resolve(__dirname, "../..", file), "utf8");
const settle = () => new Promise((done) => setTimeout(done, 20));

afterEach(() => {
  localStorage.clear();
  window.history.replaceState(null, "", "/");
});

describe("first page chunks", () => {
  it("asks for nothing when nobody is signed in", async () => {
    startFirstPageChunks();
    await settle();
    expect(loaded).toEqual([]);
  });

  it("asks for the page a signed-in person opens, and not for the others", async () => {
    localStorage.setItem("supabase-auth", "{}");
    window.history.replaceState(null, "", "/o/acme/inbox");
    startFirstPageChunks();
    await vi.waitFor(() => expect(loaded).toEqual(["InboxPage"]));
  });

  it.each([
    ["/", false, 1],
    ["/o/acme", false, 1],
    ["/o/acme/projects", false, 1],
    ["/m/chats", false, 2],
    ["/m/chats/abc", false, 3],
    ["/", true, 2],
    ["/settings/billing", false, 0],
    ["/auth", false, 0],
  ])("%s (phone: %s) starts %i chunks", (path, phone, count) => {
    expect(firstPageImporters(path, phone)).toHaveLength(count);
  });

  it("names only modules the route tree loads lazily, under the session key supabase uses", () => {
    const routes = source("routes.tsx");
    const modules = [...source("lib/firstPageChunks.ts").matchAll(/import\("\.\.\/([^"]+)"\)/g)].map((m) => m[1]);
    expect(modules).toHaveLength(6);
    for (const module of modules) expect(routes).toContain(`import('./${module}')`);
    expect(source("lib/supabase.ts")).toContain("const STORAGE_KEY = 'supabase-auth'");
  });
});
