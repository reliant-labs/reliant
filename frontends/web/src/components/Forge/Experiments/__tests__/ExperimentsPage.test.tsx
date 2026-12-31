// Copyright (c) 2025 Reliant Labs

/**
 * The Experiments page against a fake ChangesService behind the app's
 * transport (fakeChangesService.ts): the generated hooks and the page's
 * readers over an in-memory Connect router, so what is asserted is what the
 * page sends on the wire (protojson) and what it does with each answer — the list, the empty and not-available states, a new change, the
 * approval-code flow, a revision conflict, and Stop.
 */

import type { ReactElement, ReactNode } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { render, renderHook, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { Code, ConnectError } from "@connectrpc/connect";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";

import { createTestQueryClient } from "@/test/renderWithQuery";
import { useRouteOrgScope } from "@/lib/routeOrg";

import { ChangeDetail } from "../ChangeDetail";
import { useDeclaredChanges } from "@/hooks/changes-queries";
import { ExperimentsPage, useChangeLinks } from "../ExperimentsPage";
import type { Change } from "@/services/controlPlane/changes/changesTypes";
import { consolePath, withSearch, type ConsolePage } from "../../Console/paths";
import { installFakeChangesService, type FakeChangesService, type FakeHandler } from "./fakeChangesService";

const state = vi.hoisted(() => ({
  console: {} as Record<string, unknown>,
  navigate: vi.fn(),
  search: {} as Record<string, unknown>,
}));

vi.mock("@/services/controlPlane/orgs", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/services/controlPlane/orgs")>()),
  currentOrgId: async () => "org-1",
}));
vi.mock("../../Console/consoleContext", () => ({ useForgeConsole: () => state.console }));
vi.mock("@/components/forge-ui/link", () => ({
  default: ({ href, children, className }: { href: string; children: ReactNode; className?: string }) => (
    <a href={href} className={className}>
      {children}
    </a>
  ),
}));
vi.mock("@tanstack/react-router", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@tanstack/react-router")>()),
  useNavigate: () => state.navigate,
  useSearch: () => state.search,
  useParams: () => ({}),
}));

const ENVS = [
  { id: "env-prod", name: "prod" },
  { id: "env-staging", name: "staging" },
];

/** A change as the control plane sends it (protojson). */
function wireChange(overrides: Record<string, unknown> = {}) {
  return {
    id: "chg-1",
    orgId: "org-1",
    environmentId: "env-prod",
    key: "new-checkout",
    description: "The one-page checkout",
    mode: "CHANGE_MODE_OFF",
    unit: "CHANGE_UNIT_USER",
    percentBp: 1000,
    split: [
      { variant: "control", weightBp: 5000 },
      { variant: "treatment", weightBp: 5000 },
    ],
    metric: { event: "checkout_completed", windowHours: 48 },
    revision: "7",
    declaration: {
      type: "bool",
      defaultVariant: "control",
      variants: [
        { name: "control", valueJson: "false" },
        { name: "treatment", valueJson: "true" },
      ],
    },
    approvalRequired: true,
    ...overrides,
  };
}

let installed: FakeChangesService | null = null;

/** Every environment asked about was read and declares nothing. */
const declaresNothing: FakeHandler = (body) => ({ environments: (body.environmentIds as string[]).map((environmentId) => ({ environmentId })) });

/**
 * The fake service: one handler per method, every call recorded. Releases
 * declare nothing unless a test says otherwise; `ListDeclaredChanges:
 * undefined` is a control plane without the rpc.
 */
function fakeService(handlers: Record<string, FakeHandler | undefined>) {
  installed?.restore();
  installed = installFakeChangesService({ ListDeclaredChanges: declaresNothing, ...handlers } as Record<string, FakeHandler>);
  return installed;
}

afterEach(() => {
  installed?.restore();
  installed = null;
});

const reason = (r: string, code: Code, message = r) => new ConnectError(message, code, new Headers({ "x-forge-error-reason": r }));

function roster() {
  return {
    isLoading: false,
    resolvingName: false,
    live: { isLoading: false, data: { availability: "available" } },
    envs: ENVS.map((e) => ({ name: e.name, lifecycle: "deployed", live: { id: e.id, name: e.name }, forge: null, source: "backend" })),
  };
}

/**
 * The declarations read sets its own retry, so a failed one is tried again
 * whatever the test client says. No wait between tries: the real backoff (1s,
 * then 2s) outlasts findBy's budget on a quiet machine.
 */
function renderNow(ui: ReactElement) {
  const client = createTestQueryClient();
  client.setDefaultOptions({ queries: { ...client.getDefaultOptions().queries, retryDelay: 0 } });
  return render(<QueryClientProvider client={client}>{ui}</QueryClientProvider>);
}

function renderPage(_service: FakeChangesService) {
  return renderNow(<ExperimentsPage />);
}

function renderDetail(_service: FakeChangesService) {
  return renderNow(<ChangeDetail changeId="chg-1" envs={ENVS} backHref="/forge/p/shop/experiments" />);
}

beforeEach(() => {
  state.navigate.mockReset();
  state.search = {};
  state.console = {
    forgeProject: "shop",
    env: "all",
    roster: roster(),
    setEnv: vi.fn(),
    href: (page: { kind: string; changeId?: string; env?: string; version?: string }) =>
      page.changeId
        ? `/forge/p/shop/experiments/${page.changeId}`
        : page.env
          ? `/forge/p/shop/environments/${page.env}`
          : page.version
            ? `/forge/p/shop/releases/${page.version}`
            : `/forge/p/shop/${page.kind}`,
  };
});

describe("useChangeLinks", () => {
  it.each(["all", "dev"])("links a prod change to prod data while %s is selected", (env) => {
    state.console = {
      ...state.console,
      env,
      href: (target: ConsolePage, extra: Record<string, unknown> = {}) => withSearch(consolePath("shop", target), { env, ...extra }),
    };
    const { result } = renderHook(() => useChangeLinks());
    const links = result.current({ environmentId: "env-prod" } as Change);
    expect(links.siteHref?.("storefront")).toBe("/forge/p/shop/services/storefront?env=prod");
    expect(links.eventsHref).toBe("/forge/p/shop/events?env=prod");
  });
});

describe("ExperimentsPage", () => {
  it("lists the project's changes with their mode, environment and who gets them", async () => {
    const service = fakeService({
      ListChanges: () => ({
        changes: [
          wireChange({ mode: "CHANGE_MODE_EXPERIMENT", percentBp: 2000, currentRun: { id: "r_abcdefgh", kind: "experiment", startedAt: new Date(Date.now() - 3 * 3600_000).toISOString() } }),
          wireChange({ id: "chg-2", key: "dark-mode", environmentId: "env-staging", mode: "CHANGE_MODE_EVERYONE", everyoneVariant: "on", declaration: undefined }),
        ],
      }),
    });
    renderPage(service);

    const row = await screen.findByTestId("change-row-new-checkout");
    expect(within(row).getByText("Comparing")).toBeInTheDocument();
    expect(within(row).getByText("prod")).toBeInTheDocument();
    expect(within(row).getByText("20% of users are in the comparison")).toBeInTheDocument();
    expect(within(row).getByText("3h")).toBeInTheDocument();
    expect(within(row).getByRole("link", { name: "new-checkout" })).toHaveAttribute("href", "/forge/p/shop/experiments/chg-1");
    // The environment's page, from the roster; no release is bound in the test roster, so it says Declared.
    expect(within(row).getByRole("link", { name: "prod" })).toHaveAttribute("href", "/forge/p/shop/environments/prod");
    expect(within(row).getByText("Declared")).toBeInTheDocument();
    const other = screen.getByTestId("change-row-dark-mode");
    expect(within(other).getByText("Everyone gets on")).toBeInTheDocument();
    expect(within(other).getByText("Not declared yet")).toBeInTheDocument();
    // Scoped by org and project; "All" sends no environment.
    expect(service.of("ListChanges")[0]!.body).toMatchObject({ orgId: "org-1", project: "shop" });
    expect(service.of("ListChanges")[0]!.body).not.toHaveProperty("environmentId");
  });

  it("says flag: the page's title and button, with no Beta label", async () => {
    renderPage(fakeService({ ListChanges: () => ({ changes: [wireChange()] }) }));
    await screen.findByTestId("change-row-new-checkout");
    expect(screen.getByRole("heading", { level: 1 })).toHaveTextContent(/^Feature flags & experiments$/);
    expect(screen.getByRole("button", { name: /New flag/ })).toBeInTheDocument();
    expect(screen.getByTestId("console-experiments")).not.toHaveTextContent(/\bBeta\b/);
  });

  it("reads every page of a project's changes", async () => {
    const service = fakeService({
      ListChanges: (body) =>
        body.pageToken === "p2"
          ? { changes: [wireChange({ id: "chg-2", key: "dark-mode" })] }
          : { changes: [wireChange()], nextPageToken: "p2" },
    });
    renderPage(service);
    expect(await screen.findByTestId("change-row-dark-mode")).toBeInTheDocument();
    expect(screen.getByTestId("change-row-new-checkout")).toBeInTheDocument();
    expect(service.of("ListChanges").map((c) => c.body.pageToken ?? "")).toEqual(["", "p2"]);
    expect(screen.queryByTestId("changes-truncated")).not.toBeInTheDocument();
  });

  it("lists the route's org's changes, and another org's after a switch, for the same project name", async () => {
    const before = useRouteOrgScope.getState();
    try {
      useRouteOrgScope.setState({ scope: { kind: "member", org: { id: "org-a", slug: "a" } } });
      const service = fakeService({
        ListChanges: (body) => ({ changes: [wireChange(body.orgId === "org-a" ? { key: "only-in-a" } : { id: "chg-b", key: "only-in-b" })] }),
      });
      renderPage(service);
      expect(await screen.findByTestId("change-row-only-in-a")).toBeInTheDocument();
      useRouteOrgScope.setState({ scope: { kind: "member", org: { id: "org-b", slug: "b" } } });
      expect(await screen.findByTestId("change-row-only-in-b")).toBeInTheDocument();
      expect(screen.queryByTestId("change-row-only-in-a")).not.toBeInTheDocument();
      expect(service.of("ListChanges").map((c) => c.body.orgId)).toEqual(["org-a", "org-b"]);
    } finally {
      useRouteOrgScope.setState(before);
    }
  });

  it("narrows the list to the top bar's environment", async () => {
    state.console = { ...state.console, env: "staging" };
    const service = fakeService({ ListChanges: () => ({ changes: [] }) });
    renderPage(service);
    await screen.findByText("No flags yet");
    expect(service.of("ListChanges")[0]!.body).toMatchObject({ environmentId: "env-staging" });
  });

  it("offers New flag when there are none", async () => {
    renderPage(fakeService({ ListChanges: () => ({ changes: [] }) }));
    expect(await screen.findByText("No flags yet")).toBeInTheDocument();
    expect(screen.getAllByRole("button", { name: /New flag/ }).length).toBeGreaterThan(0);
  });

  it("says so when the control plane has no ChangesService", async () => {
    renderPage(fakeService({}));
    expect(await screen.findByText("Feature flags aren't available here yet")).toBeInTheDocument();
  });

  it("drafts a new change, noting a key no release declares yet", async () => {
    const service = fakeService({
      ListChanges: () => ({ changes: [wireChange()] }),
      CreateChange: (body) => ({ change: wireChange({ id: "chg-new", key: body.key, environmentId: body.environmentId, declaration: undefined }) }),
    });
    renderPage(service);
    await screen.findByTestId("change-row-new-checkout");
    await userEvent.click(screen.getByRole("button", { name: /New flag/ }));

    await userEvent.type(screen.getByTestId("new-change-key"), "pricing-page");
    expect(screen.getByTestId("new-change-undeclared")).toHaveTextContent("Not declared yet");
    await userEvent.selectOptions(screen.getByTestId("new-change-env"), "env-staging");
    // A new flag asks for no version, audience or metric.
    expect(screen.queryByRole("radio")).not.toBeInTheDocument();
    await userEvent.click(screen.getByTestId("new-change-submit"));

    await waitFor(() => expect(service.of("CreateChange")).toHaveLength(1));
    expect(service.of("CreateChange")[0]!.body).toEqual({ environmentId: "env-staging", key: "pricing-page", unit: "CHANGE_UNIT_USER" });
    await waitFor(() => expect(state.navigate).toHaveBeenCalledWith({ href: "/forge/p/shop/experiments/chg-new" }));
  });
});

describe("ChangeDetail", () => {
  it("asks for an approval code when a protected environment refuses a launch, then retries with it", async () => {
    let launches = 0;
    const service = fakeService({
      GetChange: () => ({ change: wireChange() }),
      ListChangeEvents: () => ({ events: [] }),
      LaunchChange: () => {
        launches++;
        if (launches === 1) throw reason("approval_required", Code.PermissionDenied);
        return { change: wireChange({ mode: "CHANGE_MODE_EXPERIMENT", revision: "8", currentRun: { id: "r_new", kind: "experiment" } }) };
      },
      RequestChangeApproval: () => ({ sentTo: "a***@example.com", expiresAt: "2026-11-20T10:10:00Z" }),
    });
    renderDetail(service);
    await userEvent.click(await screen.findByTestId("who-launch"));

    const panel = await screen.findByTestId("change-approval");
    expect(panel).toHaveTextContent("prod is a protected environment");
    await userEvent.click(within(panel).getByTestId("approval-send"));
    expect(await within(panel).findByText(/We sent a code to a\*\*\*@example.com/)).toBeInTheDocument();
    await userEvent.type(within(panel).getByTestId("approval-code"), "123456");
    await userEvent.click(within(panel).getByRole("button", { name: "Approve and start comparing" }));

    await waitFor(() => expect(screen.queryByTestId("change-approval")).not.toBeInTheDocument());
    const [first, retry] = service.of("LaunchChange");
    expect(first!.body).toEqual({ changeId: "chg-1", expectedRevision: "7", percentBp: 1000 });
    expect(retry!.body).toEqual({ changeId: "chg-1", expectedRevision: "7", percentBp: 1000, stepUpCode: "123456" });
    expect(await screen.findByText("Revision 8")).toBeInTheDocument();
  });

  it("refetches on a revision conflict and says what moved, saving nothing", async () => {
    let reads = 0;
    const service = fakeService({
      GetChange: () => {
        reads++;
        return { change: reads === 1 ? wireChange() : wireChange({ revision: "9", percentBp: 3000, mode: "CHANGE_MODE_EXPERIMENT" }) };
      },
      ListChangeEvents: () => ({ events: [] }),
      LaunchChange: () => {
        throw reason("change_revision_conflict", Code.FailedPrecondition);
      },
    });
    renderDetail(service);
    await userEvent.click(await screen.findByTestId("who-launch"));

    const notice = await screen.findByTestId("change-conflict");
    expect(notice).toHaveTextContent("Someone changed this while you were looking");
    expect(notice).toHaveTextContent("State: Off → Comparing");
    expect(notice).toHaveTextContent("Percentage: 10% → 30%");
    expect(await screen.findByText("Revision 9")).toBeInTheDocument();
    expect(service.of("LaunchChange")).toHaveLength(1);
  });

  it("rolls out another version of a running rollout instead of ramping the old one", async () => {
    const rollout = wireChange({
      mode: "CHANGE_MODE_ROLLOUT",
      rolloutVariant: "treatment",
      percentBp: 2000,
      currentRun: { id: "r_roll", kind: "rollout" },
      declaration: {
        type: "string",
        defaultVariant: "control",
        variants: [
          { name: "control", valueJson: '"old"' },
          { name: "treatment", valueJson: '"new"' },
        ],
      },
    });
    const service = fakeService({
      GetChange: () => ({ change: rollout }),
      ListChangeEvents: () => ({ events: [] }),
      RampChange: () => ({ change: { ...rollout, revision: "8" } }),
      RollOutChange: () => ({ change: { ...rollout, rolloutVariant: "control", revision: "8" } }),
    });
    renderDetail(service);
    const actions = await screen.findByTestId("who-actions");
    expect(within(actions).getByRole("button", { name: /^Change to 20%/ })).toBeInTheDocument();
    await userEvent.selectOptions(within(actions).getByTestId("who-variant"), "control");
    await userEvent.click(within(actions).getByRole("button", { name: "Give 20% control" }));

    await waitFor(() => expect(service.of("RollOutChange")).toHaveLength(1));
    expect(service.of("RollOutChange")[0]!.body).toMatchObject({ changeId: "chg-1", variant: "control", percentBp: 2000 });
    expect(service.of("RampChange")).toHaveLength(0);
  });

  it("turns off with one click and a confirm, sending no revision", async () => {
    const service = fakeService({
      GetChange: () => ({ change: wireChange({ mode: "CHANGE_MODE_EXPERIMENT", currentRun: { id: "r_abcdefgh", kind: "experiment" } }) }),
      ListChangeEvents: () => ({ events: [] }),
      StopChange: () => ({ change: wireChange({ mode: "CHANGE_MODE_OFF", revision: "8" }) }),
    });
    renderDetail(service);
    await userEvent.click(await screen.findByRole("button", { name: "Turn off" }));
    const dialog = await screen.findByRole("dialog");
    expect(dialog).toHaveTextContent("A website applies it on its next page load, a hosted backend within about two minutes.");
    expect(dialog).not.toHaveTextContent("right away");
    await userEvent.click(within(dialog).getByRole("button", { name: "Turn off" }));

    await waitFor(() => expect(service.of("StopChange")).toHaveLength(1));
    expect(service.of("StopChange")[0]!.body).toEqual({ changeId: "chg-1" });
  });

  it("shows the audit trail and holds results until the readout service ships", async () => {
    const service = fakeService({
      GetChange: () => ({ change: wireChange() }),
      ListChangeEvents: () => ({
        events: [{ id: "ev-1", revision: "7", actorKind: "agent", actorId: "alice", action: "update_draft", diffJson: '{"percent_bp":{"from":500,"to":1000}}' }],
      }),
    });
    renderDetail(service);
    expect(await screen.findByTestId("results-not-deployed")).toHaveTextContent("Results appear once the readout service ships");
    expect(screen.getByTestId("console-experiment")).not.toHaveTextContent(/\bBeta\b/);
    const history = await screen.findByTestId("change-history");
    expect(history).toHaveTextContent("alice (an agent acting for them) edited the draft");
    expect(history).toHaveTextContent("Percentage: 5% → 10%");
  });

  it("links the change to its environment, its release, its site and its docs, and lists each version's value and audience", async () => {
    const service = fakeService({
      GetChange: () => ({
        change: wireChange({
          mode: "CHANGE_MODE_ROLLOUT",
          percentBp: 2500,
          rolloutVariant: "treatment",
          currentRun: { id: "r_1", kind: "rollout" },
          declaration: {
            type: "string",
            defaultVariant: "control",
            variants: [
              { name: "control", valueJson: '"Ship any app"' },
              { name: "treatment", valueJson: '"Your own software factory, configured for you"' },
            ],
          },
        }),
      }),
      ListChangeEvents: () => ({ events: [] }),
    });
    renderNow(
      <ChangeDetail
        changeId="chg-1"
        envs={ENVS}
        backHref="/forge/p/shop/experiments"
        links={{
          envHref: "/forge/p/shop/environments/prod",
          release: { version: "v1.8.3", href: "/forge/p/shop/releases/v1.8.3" },
          sites: [{ name: "shop-web", url: "https://shop.example.com" }],
          eventsHref: "/forge/p/shop/events",
        }}
      />
    );
    expect(service.of("GetChange")).toBeDefined();
    expect(await screen.findByTestId("change-who")).toHaveTextContent("25% of users get treatment");
    expect(within(screen.getByTestId("change-env")).getByRole("link", { name: "prod" })).toHaveAttribute("href", "/forge/p/shop/environments/prod");
    expect(within(screen.getByTestId("change-release")).getByRole("link", { name: "v1.8.3" })).toHaveAttribute("href", "/forge/p/shop/releases/v1.8.3");
    const site = screen.getByTestId("change-open-site-shop-web");
    expect(site).toHaveAttribute("href", "https://shop.example.com");
    expect(site).toHaveAttribute("target", "_blank");
    expect(site).toHaveTextContent("Open site");
    expect(screen.getByRole("link", { name: "All flags" })).toHaveAttribute("href", "/forge/p/shop/experiments");

    // A string's values are its copy, unquoted and in full; who gets each one now.
    const treatment = screen.getByTestId("version-treatment");
    expect(treatment).toHaveTextContent("Your own software factory, configured for you");
    expect(treatment).not.toHaveTextContent('"');
    expect(treatment).toHaveTextContent("25% of users");
    expect(screen.getByTestId("version-control")).toHaveTextContent("Everyone else");
    expect(within(screen.getByTestId("change-versions")).getByRole("link", { name: "v1.8.3" })).toBeInTheDocument();
  });

  it("shows plain text, not links, when it knows nowhere to go", async () => {
    const service = fakeService({ GetChange: () => ({ change: wireChange() }), ListChangeEvents: () => ({ events: [] }) });
    renderDetail(service);
    expect(await screen.findByTestId("change-env")).toHaveTextContent("prod");
    expect(within(screen.getByTestId("change-env")).queryByRole("link")).toBeNull();
    expect(screen.queryByTestId("change-release")).toBeNull();
    expect(screen.queryByTestId(/^change-open-site-/)).toBeNull();
  });
});

/** An on/off flag as forge declares one. */
const BOOL_FLAG = {
  type: "bool",
  defaultVariant: "off",
  variants: [
    { name: "off", valueJson: "false" },
    { name: "on", valueJson: "true" },
  ],
};

function flag(overrides: Record<string, unknown> = {}) {
  return wireChange({ declaration: BOOL_FLAG, split: [], metric: undefined, percentBp: 0, ...overrides });
}

function detail(change: Record<string, unknown>, handlers: Record<string, FakeHandler | undefined> = {}) {
  const service = fakeService({ GetChange: () => ({ change }), ListChangeEvents: () => ({ events: [] }), ...handlers });
  renderDetail(service);
  return service;
}

describe("A flag for one organization", () => {
  const byAccount = (overrides: Record<string, unknown> = {}) => flag({ unit: "CHANGE_UNIT_ACCOUNT", ...overrides });

  it("previews an organization by its id", async () => {
    const service = detail(byAccount(), { SetChangePreview: () => ({ change: byAccount({ mode: "CHANGE_MODE_PREVIEW", revision: "8" }) }) });
    await userEvent.type(await screen.findByPlaceholderText("organization id"), "org-42");
    await userEvent.type(screen.getByPlaceholderText("Organization name"), "Acme");
    await userEvent.click(screen.getByRole("button", { name: "Add" }));
    await userEvent.click(screen.getByTestId("preview-save"));

    await waitFor(() => expect(service.of("SetChangePreview")).toHaveLength(1));
    expect(service.of("SetChangePreview")[0]!.body).toEqual({
      changeId: "chg-1",
      expectedRevision: "7",
      entries: [{ unitId: "org-42", variant: "on", label: "Acme" }],
      activate: true,
    });
  });

  it("says who previews it in organizations", async () => {
    detail(byAccount({ mode: "CHANGE_MODE_PREVIEW", preview: [{ unitHash: "0000abcd", variant: "on", label: "Acme" }] }));
    expect(await screen.findByTestId("version-on")).toHaveTextContent("1 organization previews it");
  });

  const nameAccounts = async () => {
    await userEvent.click(await screen.findByRole("radio", { name: "Percentage" }));
    await userEvent.selectOptions(screen.getByLabelText("Who can be included"), "attribute");
    await userEvent.type(screen.getByLabelText("Attribute"), "account");
  };

  it("warns that an audience of organization ids is public, and points at the preview list", async () => {
    detail(byAccount());
    await nameAccounts();
    const warning = screen.getByTestId("who-account-ids-public");
    expect(warning).toHaveTextContent("publicly readable");
    expect(warning).toHaveTextContent("preview list");

    await userEvent.type(screen.getByLabelText("Attribute"), "s_plan");
    expect(screen.queryByTestId("who-account-ids-public")).not.toBeInTheDocument();
  });

  it("does not claim a private flag's audience is public", async () => {
    detail(byAccount({ declaration: { ...BOOL_FLAG, visibility: "CHANGE_VISIBILITY_PRIVATE" } }));
    await nameAccounts();
    expect(screen.queryByTestId("who-account-ids-public")).not.toBeInTheDocument();
  });
});

describe("A flag's page", () => {
  it("opens an off flag on Off, On and Percentage, asking for no success metric until versions are compared", async () => {
    detail(flag());
    const who = await screen.findByRole("radiogroup", { name: "Who gets it?" });
    expect(within(who).getAllByRole("radio").map((r) => r.textContent)).toEqual(["Off", "On", "Percentage", "Compare versions"]);
    expect(within(who).getByRole("radio", { name: "Off" })).toHaveAttribute("aria-checked", "true");
    expect(screen.queryByTestId("metric-event")).not.toBeInTheDocument();
    expect(screen.queryByTestId("change-results")).not.toBeInTheDocument();
    // Nothing is running, so there is nothing to turn off or end.
    expect(screen.queryByRole("button", { name: /Turn off|End / })).not.toBeInTheDocument();
    await userEvent.click(within(who).getByRole("radio", { name: "Compare versions" }));
    expect(screen.getByTestId("metric-event")).toBeInTheDocument();
  });

  it("asks once before turning a flag on for everyone where approval is required, offering a percentage", async () => {
    const service = detail(flag(), { RollOutChange: () => ({ change: flag({ mode: "CHANGE_MODE_EVERYONE", everyoneVariant: "on", revision: "8" }) }) });
    await userEvent.click(await screen.findByRole("radio", { name: "On" }));
    await userEvent.click(screen.getByRole("button", { name: "Turn on for everyone" }));
    let dialog = await screen.findByRole("dialog");
    expect(dialog).toHaveTextContent("Turn on for everyone in prod?");
    expect(dialog).toHaveTextContent("Everyone in prod gets new-checkout.");
    expect(service.of("RollOutChange")).toHaveLength(0);

    await userEvent.click(within(dialog).getByRole("button", { name: "Start with a percentage" }));
    expect(screen.getByRole("radio", { name: "Percentage" })).toHaveAttribute("aria-checked", "true");
    expect(service.of("RollOutChange")).toHaveLength(0);

    await userEvent.click(screen.getByRole("radio", { name: "On" }));
    await userEvent.click(screen.getByRole("button", { name: "Turn on for everyone" }));
    dialog = await screen.findByRole("dialog");
    await userEvent.click(within(dialog).getByTestId("turn-on-confirm"));
    await waitFor(() => expect(service.of("RollOutChange")).toHaveLength(1));
    expect(service.of("RollOutChange")[0]!.body).toEqual({ changeId: "chg-1", expectedRevision: "7", variant: "on", everyone: true });
  });

  it("turns on with one click where no approval is required", async () => {
    const service = detail(flag({ approvalRequired: false }), { RollOutChange: () => ({ change: flag({ approvalRequired: false, mode: "CHANGE_MODE_EVERYONE", everyoneVariant: "on", revision: "8" }) }) });
    await userEvent.click(await screen.findByRole("radio", { name: "On" }));
    await userEvent.click(screen.getByRole("button", { name: "Turn on for everyone" }));
    await waitFor(() => expect(service.of("RollOutChange")).toHaveLength(1));
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
  });

  const rollout = () =>
    flag({
      mode: "CHANGE_MODE_ROLLOUT",
      rolloutVariant: "on",
      percentBp: 1000,
      audience: { attribute: "plan", in: ["pro"] },
      currentRun: { id: "r_roll", kind: "rollout", unit: "CHANGE_UNIT_USER", audience: { attribute: "plan", in: ["pro"] } },
    });

  // B2: an audience typed on a live rollout was never sent, and the ramp's new revision wiped it.
  it("shows a running rollout's audience as fixed rather than taking an edit it would drop", async () => {
    detail(rollout());
    const fixed = await screen.findByTestId("who-targeting-fixed");
    expect(fixed).toHaveTextContent("Only where plan is one of pro.");
    expect(fixed).toHaveTextContent("To change who is included, end it and start a new one, which picks different people.");
    expect(screen.queryByLabelText("Who can be included")).not.toBeInTheDocument();
    expect(screen.queryByLabelText("Values, comma separated")).not.toBeInTheDocument();
  });

  it("keeps an unsaved audience edit when a ramp saves a new revision", async () => {
    const experiment = (revision: string, percentBp: number) =>
      wireChange({ mode: "CHANGE_MODE_EXPERIMENT", revision, percentBp, currentRun: { id: "r_exp", kind: "experiment" } });
    const service = detail(experiment("7", 1000), { RampChange: () => ({ change: experiment("8", 2500) }) });
    await userEvent.selectOptions(await screen.findByLabelText("Who can be included"), "attribute");
    await userEvent.type(screen.getByLabelText("Attribute"), "plan");
    await userEvent.type(screen.getByLabelText("Values, comma separated"), "pro");
    const percent = screen.getByTestId("who-percent");
    await userEvent.clear(percent);
    await userEvent.type(percent, "25");
    await userEvent.click(screen.getByRole("button", { name: "Change to 25%" }));

    await screen.findByText("Revision 8");
    expect(service.of("RampChange")).toHaveLength(1);
    expect(screen.getByLabelText("Attribute")).toHaveValue("plan");
    expect(screen.getByLabelText("Values, comma separated")).toHaveValue("pro");
    expect(screen.getByText("Unsaved, and not part of the running comparison. Restart it to apply them.")).toBeInTheDocument();
  });

  it("lets a later change replace a saved audience edit, however it was typed", async () => {
    const audience = { attribute: "plan", in: ["pro", "team"] };
    let writes = 0;
    const service = detail(flag(), {
      UpdateChangeDraft: () => ({ change: ++writes === 1 ? flag({ audience, revision: "8" }) : flag({ audience: { attribute: "plan", in: ["enterprise"] }, revision: "9" }) }),
    });
    await userEvent.click(await screen.findByRole("radio", { name: "Percentage" }));
    await userEvent.selectOptions(screen.getByLabelText("Who can be included"), "attribute");
    await userEvent.type(screen.getByLabelText("Attribute"), "plan");
    await userEvent.type(screen.getByLabelText("Values, comma separated"), "pro,team");
    await userEvent.click(screen.getByRole("button", { name: "Save draft" }));
    await screen.findByText("Revision 8");

    // Someone else's audience arrives with the next revision.
    await userEvent.click(screen.getByRole("checkbox", { name: /Let Reliant Autopilot turn this flag off/ }));
    await screen.findByText("Revision 9");
    expect(service.of("UpdateChangeDraft")).toHaveLength(2);
    expect(screen.getByLabelText("Values, comma separated")).toHaveValue("enterprise");
  });

  const setPercentage = async (value: string) => {
    const input = screen.getByTestId("who-percent");
    await userEvent.clear(input);
    await userEvent.type(input, value);
  };

  it("asks before a new rollout at 100% where approval is required", async () => {
    const service = detail(flag(), { RollOutChange: () => ({ change: flag({ mode: "CHANGE_MODE_ROLLOUT", rolloutVariant: "on", percentBp: 10000, revision: "8" }) }) });
    await userEvent.click(await screen.findByRole("radio", { name: "Percentage" }));
    await setPercentage("100");
    await userEvent.click(screen.getByRole("button", { name: "Turn on for 100%" }));
    const dialog = await screen.findByRole("dialog");
    expect(dialog).toHaveTextContent("Turn on for 100% in prod?");
    expect(dialog).toHaveTextContent("100% of users in prod get new-checkout.");
    // It is already a percentage: there is no other one to offer.
    expect(within(dialog).queryByRole("button", { name: "Start with a percentage" })).not.toBeInTheDocument();
    expect(service.of("RollOutChange")).toHaveLength(0);
    await userEvent.click(within(dialog).getByTestId("turn-on-confirm"));
    await waitFor(() => expect(service.of("RollOutChange")).toHaveLength(1));
    expect(service.of("RollOutChange")[0]!.body).toEqual({ changeId: "chg-1", expectedRevision: "7", variant: "on", percentBp: 10000 });
  });

  it("asks before a ramp to 100%, naming the audience that limits it", async () => {
    const service = detail(rollout(), { RampChange: () => ({ change: rollout() }) });
    await screen.findByTestId("who-percent");
    await setPercentage("100");
    await userEvent.click(screen.getByRole("button", { name: "Change to 100%" }));
    const dialog = await screen.findByRole("dialog");
    expect(dialog).toHaveTextContent("Change to 100% in prod?");
    expect(dialog).toHaveTextContent("100% of the users in prod who can be included (where plan is one of pro) get new-checkout.");
    expect(dialog).not.toHaveTextContent(/everyone/i);
    expect(service.of("RampChange")).toHaveLength(0);
    await userEvent.click(within(dialog).getByTestId("turn-on-confirm"));
    await waitFor(() => expect(service.of("RampChange")).toHaveLength(1));
    expect(service.of("RampChange")[0]!.body).toEqual({ changeId: "chg-1", expectedRevision: "7", percentBp: 10000 });
  });

  it("ramps below 100% with one click", async () => {
    const service = detail(rollout(), { RampChange: () => ({ change: rollout() }) });
    await screen.findByTestId("who-percent");
    await setPercentage("50");
    await userEvent.click(screen.getByRole("button", { name: "Change to 50%" }));
    await waitFor(() => expect(service.of("RampChange")).toHaveLength(1));
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
  });

  // B5.
  it("ends a rollout after a confirm, naming the revision, and reads Off afterwards", async () => {
    const service = detail(rollout(), { EndChangeRun: () => ({ change: flag({ mode: "CHANGE_MODE_PREVIEW", revision: "8" }) }) });
    await userEvent.click(await screen.findByRole("button", { name: "End rollout" }));
    const dialog = await screen.findByRole("dialog");
    expect(dialog).toHaveTextContent("Everyone gets the default again.");
    await userEvent.click(within(dialog).getByRole("button", { name: "End rollout" }));
    await waitFor(() => expect(service.of("EndChangeRun")).toHaveLength(1));
    expect(service.of("EndChangeRun")[0]!.body).toEqual({ changeId: "chg-1", expectedRevision: "7" });
    // Back to "preview" with nobody listed is off to the reader.
    await screen.findByText("Revision 8");
    expect(screen.getByRole("radio", { name: "Off" })).toHaveAttribute("aria-checked", "true");
    expect(screen.getByTestId("change-who")).toHaveTextContent("Everyone gets the default");
    expect(screen.getByTestId("console-experiment")).not.toHaveTextContent("Preview only");
    expect(screen.queryByRole("button", { name: "Turn off" })).not.toBeInTheDocument();
  });

  // B3.
  it("sets the Autopilot opt-in", async () => {
    const service = detail(flag(), { UpdateChangeDraft: () => ({ change: flag({ autopilotMayStop: true, revision: "8" }) }) });
    const box = await screen.findByRole("checkbox", { name: /Let Reliant Autopilot turn this flag off/ });
    expect(box).not.toBeChecked();
    await userEvent.click(box);
    await waitFor(() => expect(box).toBeChecked());
    expect(service.of("UpdateChangeDraft")[0]!.body).toEqual({ changeId: "chg-1", expectedRevision: "7", autopilotMayStop: true });
  });

  const KILL_SWITCH = { ...BOOL_FLAG, defaultVariant: "on" };

  it("never calls stopping a default-on flag turning it off", async () => {
    const events = [{ id: "ev-1", revision: "6", actorKind: "person", actorId: "alice", action: "stop" }];
    detail(flag({ declaration: KILL_SWITCH, mode: "CHANGE_MODE_EVERYONE", everyoneVariant: "off" }), { ListChangeEvents: () => ({ events }) });
    // Everyone gets false: that is what reads as Off.
    await screen.findByRole("radiogroup", { name: "Who gets it?" });
    expect(screen.getByText("Off", { exact: true })).toBeInTheDocument();
    expect(await screen.findByTestId("change-history")).toHaveTextContent("alice returned it to the default");
    expect(screen.getByRole("radio", { name: "Default (on)" })).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Turn off" })).not.toBeInTheDocument();
    // "On" would name the segment that is giving everyone off.
    expect(screen.getByRole("radio", { name: "Everyone" })).toHaveAttribute("aria-checked", "true");
    expect(screen.getByRole("button", { name: "Turn off for everyone" })).toBeInTheDocument();
    expect(screen.getByText(/returning the flag to its default does the same for them/)).toBeInTheDocument();
    expect(screen.getByRole("checkbox", { name: /Let Reliant Autopilot return this flag to its default/ })).toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: "Return to default" }));
    expect(await screen.findByRole("dialog")).toHaveTextContent("Return new-checkout to its default in prod?");
  });

  it("lists a stopped default-on flag as on by default, not off", async () => {
    renderPage(fakeService({ ListChanges: () => ({ changes: [flag({ declaration: KILL_SWITCH, mode: "CHANGE_MODE_OFF" })] }) }));
    expect(within(await screen.findByTestId("change-row-new-checkout")).getByText("Default (on)")).toBeInTheDocument();
  });

  it("names the version when the flag is not a plain on/off", async () => {
    const copy = { type: "string", defaultVariant: "a", variants: [{ name: "a", valueJson: '"a"' }, { name: "b", valueJson: '"b"' }] };
    detail(flag({ declaration: copy }));
    await userEvent.click(await screen.findByRole("radio", { name: "Everyone" }));
    await userEvent.click(screen.getByRole("button", { name: "Give everyone b" }));
    expect(await screen.findByRole("dialog")).toHaveTextContent("Everyone in prod gets the b version of new-checkout.");
  });

  // B4: a reason and a platform's cause are notes, not a from and a to.
  it("says why a flag was turned off", async () => {
    const events = [
      {
        id: "ev-2",
        revision: "9",
        actorKind: "platform",
        actorId: "promo_123",
        action: "stop_undeclared",
        diffJson: JSON.stringify({ mode: { from: "rollout", to: "off" }, cause: { reason: "release_undeclared", release_version: "v1.4.0", key_undeclared: true, undeclared_variants: [] } }),
      },
      { id: "ev-1", revision: "8", actorKind: "person", actorId: "alice", action: "stop", approvalMethod: "chat_approval", diffJson: JSON.stringify({ reason: "checkout errors went up" }) },
    ];
    detail(flag(), { ListChangeEvents: () => ({ events }) });
    const history = await screen.findByTestId("change-history");
    expect(history).toHaveTextContent("alice turned it off, approved in the Reliant app");
    expect(history).toHaveTextContent("Reason: checkout errors went up");
    expect(history).toHaveTextContent("Reliant, automatically, turned it off");
    expect(history).toHaveTextContent("Why: release v1.4.0 doesn't declare this flag");
    expect(history).not.toHaveTextContent("none → none");
  });
});

describe("Flags a release declares that nobody has created", () => {
  const declaredIn = (environmentId: string, key: string, extra: Record<string, unknown> = {}, declaration: Record<string, unknown> = BOOL_FLAG) => ({
    environmentId,
    project: "shop",
    changes: [{ key, declaration: { ...declaration, description: "Gift notes at checkout" } }],
    ...extra,
  });
  const created = (body: Record<string, unknown>) => ({
    change: flag({ id: "chg-new", key: body.key, environmentId: body.environmentId, mode: "CHANGE_MODE_OFF", revision: "1", approvalRequired: body.environmentId === "env-prod" }),
  });
  const turnedOn = () => ({ change: flag({ id: "chg-new", key: "gift-notes", mode: "CHANGE_MODE_EVERYONE", everyoneVariant: "on", revision: "2" }) });
  const page = (environments: Record<string, unknown>[], handlers: Record<string, FakeHandler | undefined> = {}) => {
    const service = fakeService({ ListChanges: () => ({ changes: [] }), ListDeclaredChanges: () => ({ environments }), CreateChange: created, RollOutChange: turnedOn, ...handlers });
    renderPage(service);
    return service;
  };

  it("lists it, off, and turns it on with one click where no approval is required", async () => {
    const service = page([{ environmentId: "env-prod" }, declaredIn("env-staging", "gift-notes")]);
    const row = await screen.findByTestId("change-row-gift-notes");
    expect(row).toHaveTextContent("Off");
    expect(row).toHaveTextContent("Gift notes at checkout");
    expect(row).toHaveTextContent("Everyone gets the default");
    expect(row).not.toHaveTextContent("Not declared yet");
    // No record yet, so there is no page to open.
    expect(within(row).queryByRole("link", { name: "gift-notes" })).not.toBeInTheDocument();
    expect(service.of("ListDeclaredChanges")[0]!.body).toEqual({ environmentIds: ["env-prod", "env-staging"] });

    await userEvent.click(within(row).getByRole("button", { name: "Turn on gift-notes in staging" }));
    await waitFor(() => expect(service.of("RollOutChange")).toHaveLength(1));
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    expect(service.of("CreateChange")[0]!.body).toEqual({ environmentId: "env-staging", key: "gift-notes", unit: "CHANGE_UNIT_USER", description: "Gift notes at checkout" });
    expect(service.of("RollOutChange")[0]!.body).toEqual({ changeId: "chg-new", expectedRevision: "1", variant: "on", everyone: true });
  });

  it("asks once where approval is required, creating nothing until the answer", async () => {
    // As the console builds its links: they already carry the environment.
    state.console = { ...state.console, href: (target: ConsolePage, extra: Record<string, unknown> = {}) => withSearch(consolePath("shop", target), { env: "all", ...extra }) };
    const service = page([declaredIn("env-prod", "gift-notes", { approvalRequired: true })]);
    await userEvent.click(await screen.findByRole("button", { name: "Turn on gift-notes in prod" }));
    let dialog = await screen.findByRole("dialog");
    expect(dialog).toHaveTextContent("Turn on for everyone in prod?");
    expect(dialog).toHaveTextContent("Everyone in prod gets gift-notes.");
    await userEvent.click(within(dialog).getByRole("button", { name: "Cancel" }));
    expect(service.of("CreateChange")).toHaveLength(0);

    await userEvent.click(screen.getByRole("button", { name: "Turn on gift-notes in prod" }));
    dialog = await screen.findByRole("dialog");
    await userEvent.click(within(dialog).getByRole("button", { name: "Start with a percentage" }));
    await waitFor(() => expect(state.navigate).toHaveBeenCalledWith({ href: "/forge/p/shop/experiments/chg-new?env=all&who=some" }));
    expect(service.of("RollOutChange")).toHaveLength(0);
  });

  it("turns it on for everyone once that is confirmed", async () => {
    const service = page([declaredIn("env-prod", "gift-notes", { approvalRequired: true })]);
    await userEvent.click(await screen.findByRole("button", { name: "Turn on gift-notes in prod" }));
    await userEvent.click(within(await screen.findByRole("dialog")).getByTestId("turn-on-confirm"));
    await waitFor(() => expect(service.of("RollOutChange")).toHaveLength(1));
    expect(service.of("RollOutChange")[0]!.body).toEqual({ changeId: "chg-new", expectedRevision: "1", variant: "on", everyone: true });
  });

  it("turns nothing on unasked when the environment came to need approval after the list was read", async () => {
    // The list says prod needs none; the flag it creates says it does.
    const service = page([declaredIn("env-prod", "gift-notes")]);
    await userEvent.click(await screen.findByRole("button", { name: "Turn on gift-notes in prod" }));
    await waitFor(() => expect(state.navigate).toHaveBeenCalledWith({ href: "/forge/p/shop/experiments/chg-new" }));
    expect(service.of("RollOutChange")).toHaveLength(0);
  });

  it("does not turn on a flag someone else has just created", async () => {
    const service = page([declaredIn("env-staging", "gift-notes")], {
      CreateChange: () => {
        throw reason("change_exists", Code.AlreadyExists);
      },
    });
    await userEvent.click(await screen.findByRole("button", { name: "Turn on gift-notes in staging" }));
    expect(await screen.findByTestId("declared-flag-error")).toHaveTextContent("Someone just created gift-notes in staging.");
    expect(service.of("RollOutChange")).toHaveLength(0);
    await waitFor(() => expect(service.of("ListDeclaredChanges").length).toBeGreaterThan(1));
  });

  it("says a flag is still off when turning it on is refused", async () => {
    page([declaredIn("env-staging", "gift-notes")], {
      RollOutChange: () => {
        throw new ConnectError("billing is paused", Code.FailedPrecondition);
      },
    });
    await userEvent.click(await screen.findByRole("button", { name: "Turn on gift-notes in staging" }));
    expect(await screen.findByTestId("declared-flag-error")).toHaveTextContent("gift-notes is still off in staging. billing is paused");
  });

  it("offers no one-click for a flag that is not on/off: Set up creates it and opens it", async () => {
    const copy = { type: "string", defaultVariant: "a", variants: [{ name: "a", valueJson: '"a"' }, { name: "b", valueJson: '"b"' }] };
    const service = page([declaredIn("env-staging", "headline", {}, copy)]);
    await userEvent.click(await screen.findByRole("button", { name: "Set up headline in staging" }));
    await waitFor(() => expect(state.navigate).toHaveBeenCalledWith({ href: "/forge/p/shop/experiments/chg-new" }));
    expect(screen.queryByRole("button", { name: /Turn on headline/ })).not.toBeInTheDocument();
    expect(service.of("RollOutChange")).toHaveLength(0);
  });

  it("lists a declared default-on flag as on by default, never off", async () => {
    page([declaredIn("env-staging", "new-checkout-off-switch", {}, { ...BOOL_FLAG, defaultVariant: "on" })]);
    const row = await screen.findByTestId("change-row-new-checkout-off-switch");
    expect(within(row).getByText("Default (on)")).toBeInTheDocument();
    expect(within(row).queryByText("Off")).not.toBeInTheDocument();
    expect(within(row).queryByRole("button", { name: /Turn on/ })).not.toBeInTheDocument();
  });

  it("lists a created flag once, from its record", async () => {
    page([{ environmentId: "env-prod", changes: [{ key: "new-checkout", declaration: BOOL_FLAG, changeId: "chg-1" }] }], { ListChanges: () => ({ changes: [wireChange()] }) });
    await screen.findByTestId("change-row-new-checkout");
    expect(screen.getAllByTestId("change-row-new-checkout")).toHaveLength(1);
    expect(screen.queryByRole("button", { name: /Turn on/ })).not.toBeInTheDocument();
  });

  it("says an older control plane can't list declared flags, never that there are none", async () => {
    renderPage(fakeService({ ListChanges: () => ({ changes: [] }), ListDeclaredChanges: undefined }));
    expect(await screen.findByTestId("declaration-gaps")).toHaveTextContent("This control plane can't list the flags your releases declare");
    expect(screen.getByText("No flags to show")).toBeInTheDocument();
    expect(screen.queryByText("No flags yet")).not.toBeInTheDocument();
  });

  it("tells an unreadable release and a hidden environment from one that declares nothing", async () => {
    // prod's release can't be read; staging is left out of the answer (no access).
    page([{ environmentId: "env-prod", unreadable: true }], { ListChanges: () => ({ changes: [wireChange({ declaration: undefined })] }) });
    const row = await screen.findByTestId("change-row-new-checkout");
    expect(within(row).getByText("Unknown")).toBeInTheDocument();
    expect(row).not.toHaveTextContent("Not declared yet");
    const gaps = screen.getByTestId("declaration-gaps");
    expect(gaps).toHaveTextContent("Couldn't read what's declared in prod, so flags may be missing here.");
    expect(gaps).toHaveTextContent("You don't have access to what's declared in staging");
  });

  it("calls a key not declared in New flag only where that is known", async () => {
    page([declaredIn("env-staging", "gift-notes")], { ListChanges: () => ({ changes: [wireChange()] }) });
    await screen.findByTestId("change-row-gift-notes");
    await userEvent.click(screen.getByRole("button", { name: /New flag/ }));
    await userEvent.type(screen.getByTestId("new-change-key"), "pricing-page");
    // prod was left out of the answer: nothing is claimed about it.
    expect(screen.queryByTestId("new-change-undeclared")).not.toBeInTheDocument();
    await userEvent.selectOptions(screen.getByTestId("new-change-env"), "env-staging");
    expect(screen.getByTestId("new-change-undeclared")).toHaveTextContent("Not declared yet");
    await userEvent.clear(screen.getByTestId("new-change-key"));
    await userEvent.type(screen.getByTestId("new-change-key"), "gift-notes");
    expect(screen.queryByTestId("new-change-undeclared")).not.toBeInTheDocument();
  });

  it("says on the flag's page that the release couldn't be read, not that it lacks the flag", async () => {
    detail(flag({ declaration: undefined }), { ListDeclaredChanges: () => ({ environments: [{ environmentId: "env-prod", unreadable: true }] }) });
    expect(await screen.findByText("Couldn't read the release")).toBeInTheDocument();
    expect(screen.queryByText("Not declared yet")).not.toBeInTheDocument();
  });

  const unknownReads: [string, FakeHandler | undefined][] = [
    ["Unimplemented", undefined],
    ["failed request", () => { throw new ConnectError("offline", Code.Unavailable); }],
    ["omitted environment", () => ({ environments: [] })],
  ];

  it.each(unknownReads)("keeps an existing flag's table declaration unknown after %s", async (_name, read) => {
    page([], { ListChanges: () => ({ changes: [wireChange({ declaration: undefined })] }), ListDeclaredChanges: read });
    const row = await screen.findByTestId("change-row-new-checkout");
    expect(within(row).getByText("Unknown")).toBeInTheDocument();
    expect(row).not.toHaveTextContent("Not declared yet");
    expect(screen.getByTestId("declaration-gaps")).toBeInTheDocument();
  });

  it.each(unknownReads)("keeps an existing flag's detail declaration unknown after %s", async (_name, read) => {
    detail(flag({ declaration: undefined }), { ListDeclaredChanges: read });
    expect(await screen.findByText("Couldn't read the release")).toBeInTheDocument();
    expect(screen.queryByText("Not declared yet")).not.toBeInTheDocument();
  });

  it("confirms absence on the detail page only after a successful read", async () => {
    detail(flag({ declaration: undefined }), { ListDeclaredChanges: () => ({ environments: [{ environmentId: "env-prod", changes: [] }] }) });
    expect(await screen.findByText("Not declared yet")).toBeInTheDocument();
    expect(screen.queryByText("Couldn't read the release")).not.toBeInTheDocument();
  });

  it("asks for at most 100 environments at a time", async () => {
    const service = fakeService({});
    const ids = Array.from({ length: 101 }, (_, i) => `env-${String(i).padStart(3, "0")}`);
    const { result } = renderHook(() => useDeclaredChanges(ids), {
      wrapper: ({ children }) => <QueryClientProvider client={new QueryClient()}>{children}</QueryClientProvider>,
    });
    await waitFor(() => expect(result.current.data).toHaveLength(101));
    expect(service.of("ListDeclaredChanges").map((c) => (c.body.environmentIds as string[]).length)).toEqual([100, 1]);
  });
});
