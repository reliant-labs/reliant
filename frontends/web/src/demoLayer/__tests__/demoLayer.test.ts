import { afterEach, describe, expect, it } from "vitest";

import { hybridNav } from "@/components/Layout/sidebar/navConfig";
import { applyDemoLayerToRouter, demoAccountDialog, demoLayer, demoLayerRequested, installDemoLayer } from "@/lib/demoLayer";

import { accountEntryOfPath, demoRouteRole, routePathOf } from "../accountRoutes";
import { installPublicDemoLayer, publicDemoLayer, routeComponent } from "../install";
import { builtRow, demoLayerNav } from "../nav";
import { DEFAULT_SIGNUP_URL, signupBase, signupHref } from "../signup";
import { INTENT_WRITES, onWriteRefused, useDemoLayerState } from "../state";
import { ChatService } from "@/gen/reliant/v1/chat_pb";
import { ForgeService } from "@/gen/reliant/v1/forge_pb";
import { RunService } from "@/gen/reliant/v1/run_pb";
import { ScenarioService } from "@/gen/reliant/v1/scenario_pb";

const FIXTURES = { FIXTURES_SCENARIO: "shop", FIXTURES_READ_ONLY: "true" };

afterEach(() => {
  installDemoLayer(null);
  useDemoLayerState.setState({ dialog: null });
});

describe("the switch (lib/demoLayer.ts)", () => {
  it("is on only in fixture mode with DEMO_LAYER exactly \"true\"", () => {
    expect(demoLayerRequested({ ...FIXTURES, DEMO_LAYER: "true" })).toBe(true);
    // A live page (no fixture pack) never turns it on, whatever its config says.
    expect(demoLayerRequested({ DEMO_LAYER: "true" })).toBe(false);
    expect(demoLayerRequested({ FIXTURES_SCENARIO: " ", DEMO_LAYER: "true" })).toBe(false);
    for (const value of ["", "false", "TRUE", "1", undefined]) {
      expect(demoLayerRequested({ ...FIXTURES, DEMO_LAYER: value })).toBe(false);
    }
    expect(demoLayerRequested(undefined)).toBe(false);
  });

  it("has no layer and no replacement dialog until one is installed", () => {
    expect(demoLayer()).toBeNull();
    expect(demoAccountDialog()).toBeNull();
    installPublicDemoLayer();
    expect(demoLayer()).toBe(publicDemoLayer);
    expect(demoAccountDialog()).toBe(publicDemoLayer.AccountDialog);
  });
});

describe("which routes the demo replaces (accountRoutes.ts)", () => {
  it("reads a route's path from its id, in either tree, skipping the root and the layouts", () => {
    expect(routePathOf("__root__")).toBeNull();
    expect(routePathOf("/_app")).toBeNull();
    expect(routePathOf("/_authenticated")).toBeNull();
    expect(routePathOf("/o/$org/_authenticated")).toBeNull();
    expect(routePathOf("/_authenticated/_mobile")).toBeNull();
    expect(routePathOf("/_app/")).toBe("/");
    expect(routePathOf("/o/$org/_app/")).toBe("/");
    expect(routePathOf("/o/$org/_authenticated/usage")).toBe("/usage");
    expect(routePathOf("/_authenticated/_mobile/m/account")).toBe("/m/account");
    expect(routePathOf("/auth/sign-in")).toBe("/auth/sign-in");
  });

  it.each([
    ["/auth", "sign-in"],
    ["/auth/sign-in", "sign-in"],
    ["/auth/callback", "sign-in"],
    ["/auth/social/callback", "sign-in"],
    ["/oauth/consent", "sign-in"],
    ["/oauth/device", "sign-in"],
    ["/reset-password", "sign-in"],
    ["/verify-email", "sign-in"],
    ["/upgrade", "sign-in"],
    ["/claim", "sign-in"],
    ["/accept-invite", "invite"],
    ["/onboarding", "onboarding"],
    ["/settings", "settings"],
    ["/settings/$section", "settings"],
    ["/settings/machines/$machineId", "settings"],
    ["/settings/connectors/authorize", "settings"],
    ["/usage", "billing"],
    ["/connectors", "connectors"],
    ["/connections/oauth/callback", "connectors"],
    ["/projects/$projectId/settings", "settings"],
    ["/m/account", "settings"],
    ["/m/settings", "settings"],
    ["/m/github", "connectors"],
  ])("%s is the %s call to action", (path, entry) => {
    expect(accountEntryOfPath(path)).toBe(entry);
  });

  it.each(["/projects", "/projects/$projectId", "/inbox", "/c/$chatId", "/new", "/how-it-was-built", "/authors", "/settingsx", "/m/chats", "/forge/p/$project"])(
    "%s stays the app's own page",
    (path) => {
      expect(accountEntryOfPath(path)).toBeNull();
    },
  );

  it("gives the home the welcome, and the account routes their page, in both trees", () => {
    expect(demoRouteRole("/_app/")).toEqual({ kind: "home" });
    expect(demoRouteRole("/o/$org/_app/")).toEqual({ kind: "home" });
    expect(demoRouteRole("/o/$org/_authenticated/usage")).toEqual({ kind: "account", entry: "billing" });
    expect(demoRouteRole("/_authenticated/onboarding")).toEqual({ kind: "account", entry: "onboarding" });
    expect(demoRouteRole("/_app")).toBeNull();
    expect(demoRouteRole("/_authenticated/projects")).toBeNull();
    expect(routeComponent("/_authenticated/projects", undefined)).toBeUndefined();
    expect(routeComponent("/auth", undefined)).toBeDefined();
  });

  it("rewrites a router's routes once, and nothing without a layer", () => {
    const own = () => null;
    const routes: Record<string, { id: string; options: { component?: unknown }; update: (o: { component: unknown }) => void }> = {};
    for (const id of ["__root__", "/_app", "/_app/", "/auth", "/_authenticated/projects"]) {
      routes[id] = { id, options: { component: own }, update(o) { Object.assign(this.options, o); } };
    }
    const router = { routesById: routes };
    applyDemoLayerToRouter(router);
    expect(Object.values(routes).every((r) => r.options.component === own)).toBe(true);

    installPublicDemoLayer();
    applyDemoLayerToRouter(router);
    expect(routes["__root__"].options.component).toBe(own);
    expect(routes["/_app"].options.component).toBe(own);
    expect(routes["/_authenticated/projects"].options.component).toBe(own);
    expect(routes["/_app/"].options.component).not.toBe(own);
    const auth = routes["/auth"].options.component;
    expect(auth).not.toBe(own);
    applyDemoLayerToRouter(router);
    expect(routes["/auth"].options.component).toBe(auth);
  });
});

describe("the nav (nav.ts)", () => {
  it("is the app's, with How it was built in the footer and the account rows out", () => {
    const nav = demoLayerNav(hybridNav);
    expect(nav.items).toBe(hybridNav.items);
    const ids = nav.footer.map((item) => item.id);
    expect(ids[0]).toBe(builtRow.id);
    expect(ids).not.toContain("usage-billing");
    expect(ids).not.toContain("settings");
    expect(ids).toEqual([builtRow.id, ...hybridNav.footer.map((item) => item.id).filter((id) => id !== "usage-billing" && id !== "settings")]);
    expect(nav.sectionPages).toBeUndefined();
    expect(builtRow.tour).toBe("nav-built");
  });
});

describe("the sign-up link (signup.ts)", () => {
  it("takes config's https URL, and the default otherwise", () => {
    expect(signupBase("https://app.reliantlabs.io/auth")).toBe("https://app.reliantlabs.io/auth");
    expect(signupBase("")).toBe(DEFAULT_SIGNUP_URL);
    expect(signupBase("http://app.reliantlabs.io/auth")).toBe(DEFAULT_SIGNUP_URL);
    expect(signupBase("javascript:alert(1)")).toBe(DEFAULT_SIGNUP_URL);
  });

  it("names the demo and the placement", () => {
    const url = new URL(signupHref("billing", "https://app.reliantlabs.io/auth?x=1"));
    expect(url.origin + url.pathname).toBe("https://app.reliantlabs.io/auth");
    expect(url.searchParams.get("x")).toBe("1");
    expect(url.searchParams.get("utm_source")).toBe("demo");
    expect(url.searchParams.get("utm_content")).toBe("billing");
  });
});

describe("a refused write (state.ts)", () => {
  const SEND = "reliant.v1.ChatService/SendMessage";

  it("opens the dialog for an intended write, right after the visitor's own gesture", () => {
    onWriteRefused(SEND, { isActive: false });
    expect(useDemoLayerState.getState().dialog).toBeNull();
    onWriteRefused(SEND, undefined);
    expect(useDemoLayerState.getState().dialog).toBeNull();
    onWriteRefused(SEND, { isActive: true });
    expect(useDemoLayerState.getState().dialog).toBe("write");
  });

  it("stays quiet for a write the app makes by itself, even just after a click", () => {
    onWriteRefused("reliant.v1.ProjectService/TouchProject", { isActive: true });
    onWriteRefused("reliant.v1.SettingsService/BatchUpsertSettings", { isActive: true });
    expect(useDemoLayerState.getState().dialog).toBeNull();
  });

  it("names only rpcs that exist", () => {
    const rpcs = [ChatService, ForgeService, RunService, ScenarioService].flatMap((service) => service.methods.map((method) => `${service.typeName}/${method.name}`));
    for (const write of INTENT_WRITES) expect(rpcs).toContain(write);
  });

  it("leaves a dialog that is already open as it is", () => {
    useDemoLayerState.getState().openDialog("add-project");
    onWriteRefused(SEND, { isActive: true });
    expect(useDemoLayerState.getState().dialog).toBe("add-project");
  });
});
