// Copyright (c) 2025 Reliant Labs
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { render, screen } from "@testing-library/react";
import { ForgeConsoleContext, type ForgeConsole } from "../../Console/consoleContext";
import { IdentityRowLink } from "../IdentityRowLink";
import { AppSetProvider, type AppSetValue } from "@/hooks/appSet";
const s = vi.hoisted(() => ({ data: { hasInstance: true }, error: null as unknown, status: vi.fn() }));
vi.mock("@/components/forge-ui/link", () => ({ default: ({ children, ...props }: React.AnchorHTMLAttributes<HTMLAnchorElement>) => <a {...props}>{children}</a> }));
vi.mock("@/hooks/identity-queries", () => ({ useIdentityOrg: () => ({ orgId: "org" }), useIdentityStatus: (...args: unknown[]) => { s.status(...args); return s; } }));
beforeEach(() => { s.data = { hasInstance: true }; s.error = null; vi.clearAllMocks(); });
const href = vi.fn((_page: unknown, search: unknown) => `/identity?${new URLSearchParams(search as Record<string, string>)}`);
function show({ set = null, envId = "prod-id", target = { user: "a&b/'\"" } }: { set?: AppSetValue | null; envId?: string; target?: { user: string } | { q: string } } = {}) {
 return render(<AppSetProvider value={set}><ForgeConsoleContext.Provider value={{ href } as unknown as ForgeConsole}><IdentityRowLink env={{ id: envId, name: "prod" }} target={target} /></ForgeConsoleContext.Provider></AppSetProvider>);
}
afterEach(() => vi.unstubAllEnvs());
it("contains optional links without a status probe", () => {
 vi.stubEnv("VITE_IDENTITY_DATA_LINKS", "disabled");
 show();
 expect(screen.queryByRole("link")).not.toBeInTheDocument();
 expect(s.status).not.toHaveBeenCalled();
});
it("uses actual scoped environment and exact subject, not an owner or a remembered environment", () => {
 show();
 expect(s.status).toHaveBeenCalledWith("org", "prod-id");
 expect(href).toHaveBeenCalledWith({ kind: "users" }, { env: "prod", user: "a&b/'\"" });
 expect(screen.getByRole("link", { name: "Open in Users" })).toBeInTheDocument();
});
it("never emits a link when identity is not declared", () => {
 s.data = { hasInstance: false }; show();
 expect(screen.queryByRole("link")).not.toBeInTheDocument();
});
it("never emits a link after an IAM refusal even if cached status exists", () => {
 s.error = new Error("denied"); show();
 expect(screen.queryByRole("link")).not.toBeInTheDocument();
});
it("over a set of apps, a user link names the row's member environment, which several members' users can share an id across", () => {
 show({ set: {} as AppSetValue, envId: "billing_env-prod", target: { user: "sub_1" } });
 expect(href).toHaveBeenCalledWith({ kind: "users" }, { env: "prod", user: "sub_1", userEnv: "billing_env-prod" });
});
it("over a set, never names the set's merged environment, and an email search names none", () => {
 show({ set: {} as AppSetValue, envId: "appset:prod", target: { user: "sub_1" } });
 expect(href).toHaveBeenLastCalledWith({ kind: "users" }, { env: "prod", user: "sub_1" });
 show({ set: {} as AppSetValue, envId: "billing_env-prod", target: { q: "a@b.co" } });
 expect(href).toHaveBeenLastCalledWith({ kind: "users" }, { env: "prod", q: "a@b.co" });
});
